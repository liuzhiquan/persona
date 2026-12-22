package kb

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwverse/persona/sdk/go/kbdoc"
)

func auxDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func auxTurnsPath(e *Engine) string {
	return e.Store.Path(KindRecording, recID, speakerTurnsFile)
}

func readAuxTurns(t *testing.T, e *Engine) ([]byte, bool) {
	t.Helper()
	raw, err := os.ReadFile(auxTurnsPath(e))
	if os.IsNotExist(err) {
		return nil, false
	}
	if err != nil {
		t.Fatal(err)
	}
	return raw, true
}

func auxBaseCommit(revision int64) kbdoc.Commit {
	return kbdoc.Commit{DomainID: kbdoc.DomainID(recID), BaseRevision: revision}
}

func TestKBDocCommitWithAuxReplaceRemoveAndRevision(t *testing.T) {
	e := kbdocTestEngine(t)
	c2aSeed(t, e)
	k := e.KBDoc()
	ctx := context.Background()
	first := []byte("{\n  \"turns\": []\n}\n")

	receipt, err := k.CommitWithAux(ctx, auxBaseCommit(1), []AuxChange{{
		Kind: AuxSpeakerTurns, Mode: AuxReplace, Bytes: first,
	}})
	if err != nil {
		t.Fatal(err)
	}
	if receipt.Revision != 1 || receipt.Unchanged || receipt.Created {
		t.Fatalf("aux-only receipt = %+v, want unchanged core revision 1", receipt)
	}
	got, ok := readAuxTurns(t, e)
	if !ok || string(got) != string(first) {
		t.Fatalf("speaker turns = %q present=%v", got, ok)
	}

	second := []byte("{\n  \"turns\": [{\"speaker\": \"s1\"}]\n}\n")
	_, err = k.CommitWithAux(ctx, auxBaseCommit(1), []AuxChange{{
		Kind: AuxSpeakerTurns, Mode: AuxReplace, ExpectedDigest: auxDigest(first), Bytes: second,
	}})
	if err != nil {
		t.Fatalf("CAS replace: %v", err)
	}
	if r, _ := e.Store.Recording(recID); r.Revision != 1 {
		t.Fatalf("revision after second aux write = %d", r.Revision)
	}

	_, err = k.CommitWithAux(ctx, auxBaseCommit(1), []AuxChange{{
		Kind: AuxSpeakerTurns, Mode: AuxRemove, ExpectedDigest: auxDigest(first),
	}})
	var docErr *kbdoc.Error
	if !errors.As(err, &docErr) || docErr.Code != kbdoc.CodeConflict {
		t.Fatalf("stale remove = %v, want kbdoc conflict", err)
	}
	if _, ok := readAuxTurns(t, e); !ok {
		t.Fatal("stale remove deleted the file")
	}

	_, err = k.CommitWithAux(ctx, auxBaseCommit(1), []AuxChange{{
		Kind: AuxSpeakerTurns, Mode: AuxRemove, ExpectedDigest: auxDigest(second),
	}})
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, ok := readAuxTurns(t, e); ok {
		t.Fatal("speaker_turns.json remains after remove")
	}
	_, err = k.CommitWithAux(ctx, auxBaseCommit(1), []AuxChange{{
		Kind: AuxSpeakerTurns, Mode: AuxRemove,
	}})
	if err != nil {
		t.Fatalf("absent remove must be idempotent: %v", err)
	}

	// Empty ExpectedDigest on replace is create-only.
	if _, err := k.CommitWithAux(ctx, auxBaseCommit(1), []AuxChange{{
		Kind: AuxSpeakerTurns, Mode: AuxReplace, Bytes: first,
	}}); err != nil {
		t.Fatalf("create with absent digest: %v", err)
	}
	if _, err := k.CommitWithAux(ctx, auxBaseCommit(1), []AuxChange{{
		Kind: AuxSpeakerTurns, Mode: AuxReplace, Bytes: first,
	}}); err == nil {
		t.Fatal("empty digest replaced an existing file")
	} else if !errors.As(err, &docErr) || docErr.Code != kbdoc.CodeConflict {
		t.Fatalf("existing without digest = %v, want conflict", err)
	}
}

func TestKBDocCommitWithAuxValidation(t *testing.T) {
	e := kbdocTestEngine(t)
	c2aSeed(t, e)
	k := e.KBDoc()
	ctx := context.Background()
	tests := []struct {
		name string
		ch   []AuxChange
		code kbdoc.ErrorCode
	}{
		{"unknown kind", []AuxChange{{Kind: "meeting", Mode: AuxReplace}}, kbdoc.CodeInvalidParams},
		{"unknown mode", []AuxChange{{Kind: AuxSpeakerTurns, Mode: "write"}}, kbdoc.CodeInvalidParams},
		{"remove bytes", []AuxChange{{Kind: AuxSpeakerTurns, Mode: AuxRemove, Bytes: []byte("x")}}, kbdoc.CodeInvalidParams},
		{"bad digest", []AuxChange{{Kind: AuxSpeakerTurns, Mode: AuxReplace, ExpectedDigest: "abc"}}, kbdoc.CodeInvalidParams},
		{"too large", []AuxChange{{Kind: AuxSpeakerTurns, Mode: AuxReplace, Bytes: make([]byte, 2<<20+1)}}, kbdoc.CodeInvalidParams},
		{"duplicate kind", []AuxChange{
			{Kind: AuxSpeakerTurns, Mode: AuxRemove},
			{Kind: AuxSpeakerTurns, Mode: AuxRemove},
		}, kbdoc.CodeConflict},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := k.CommitWithAux(ctx, auxBaseCommit(1), tc.ch)
			var docErr *kbdoc.Error
			if !errors.As(err, &docErr) || docErr.Code != tc.code {
				t.Fatalf("err = %v, want code %s", err, tc.code)
			}
		})
	}
}

func TestKBDocCommitWithAuxIdempotencyDigestIncludesBytes(t *testing.T) {
	e := kbdocTestEngine(t)
	c2aSeed(t, e)
	k := e.KBDoc()
	ctx := context.Background()
	first := []byte("first\n")
	commit := auxBaseCommit(1)
	commit.IdempotencyKey = "aux-key"
	receipt, err := k.CommitWithAux(ctx, commit, []AuxChange{{
		Kind: AuxSpeakerTurns, Mode: AuxReplace, Bytes: first,
	}})
	if err != nil {
		t.Fatal(err)
	}
	replay, err := k.CommitWithAux(ctx, commit, []AuxChange{{
		Kind: AuxSpeakerTurns, Mode: AuxReplace, Bytes: first,
	}})
	if err != nil {
		t.Fatalf("identical replay: %v", err)
	}
	if replay.Revision != receipt.Revision || !replay.CommittedAt.Equal(receipt.CommittedAt) {
		t.Fatalf("replay = %+v, original = %+v", replay, receipt)
	}
	if _, err := k.CommitWithAux(ctx, commit, []AuxChange{{
		Kind: AuxSpeakerTurns, Mode: AuxReplace, Bytes: []byte("different\n"),
	}}); err == nil {
		t.Fatal("same idempotency key with different aux bytes succeeded")
	} else {
		var docErr *kbdoc.Error
		if !errors.As(err, &docErr) || docErr.Code != kbdoc.CodeConflict {
			t.Fatalf("digest mismatch = %v, want conflict", err)
		}
	}

	// The old entry's digest must remain stable for ordinary commits: no aux
	// means exactly the old kbdoc.Commit fingerprint.
	want, err := kbdocCommitDigest(commit)
	if err != nil {
		t.Fatal(err)
	}
	got, err := kbdocCommitInputDigest(commit, nil)
	if err != nil || got != want {
		t.Fatalf("empty aux digest changed: got %s want %s err=%v", got, want, err)
	}
}

func TestKBDocCommitWithAuxRollbackRestoresTurnsAndMeeting(t *testing.T) {
	e := kbdocTestEngine(t)
	c2aSeed(t, e)
	k := e.KBDoc()
	ctx := context.Background()
	oldTurns := []byte("old turns\n")
	if err := os.WriteFile(auxTurnsPath(e), oldTurns, 0o600); err != nil {
		t.Fatal(err)
	}
	oldMeeting := []byte(`{"speakers":{"state":"ready"}}`)
	if err := os.WriteFile(e.Store.Path(KindRecording, recID, meetingFile), oldMeeting, 0o600); err != nil {
		t.Fatal(err)
	}

	e.Store.recordingWrite = func(path string, data []byte) error {
		if strings.HasSuffix(path, kbdocIdempotencyFile) {
			return errors.New("injected idempotency failure")
		}
		return writeRecordingFile(path, data)
	}
	_, err := k.CommitWithAux(ctx, kbdoc.Commit{
		DomainID:       kbdoc.DomainID(recID),
		BaseRevision:   1,
		IdempotencyKey: "aux-rollback",
		Docs:           []kbdoc.DocPart{{Kind: kbdoc.DocMeeting, Revision: 0, Content: []byte(`{"speakers":{"state":"processing"}}`)}},
	}, []AuxChange{{
		Kind: AuxSpeakerTurns, Mode: AuxReplace, ExpectedDigest: auxDigest(oldTurns), Bytes: []byte("new turns\n"),
	}})
	if err == nil {
		t.Fatal("expected injected idempotency failure")
	}
	e.Store.recordingWrite = nil
	if got, ok := readAuxTurns(t, e); !ok || string(got) != string(oldTurns) {
		t.Fatalf("turns after rollback = %q present=%v", got, ok)
	}
	if got, err := os.ReadFile(e.Store.Path(KindRecording, recID, meetingFile)); err != nil || string(got) != string(oldMeeting) {
		t.Fatalf("meeting after rollback = %q err=%v", got, err)
	}
	if c2aJournalExists(t, e) {
		t.Fatal("journal left after rollback")
	}

	// Recovery uses the same before-images for a crash left on disk.
	journal := kbdocCommitUndo{Version: 1, ID: recID, Files: map[string][]byte{
		speakerTurnsFile: oldTurns,
		meetingFile:      oldMeeting,
	}}
	raw, _ := json.Marshal(journal)
	if err := os.WriteFile(e.Store.Path(KindRecording, recID, kbdocCommitJournalFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.recoverKBDocGroup(recID); err != nil {
		t.Fatal(err)
	}
	if got, _ := readAuxTurns(t, e); string(got) != string(oldTurns) {
		t.Fatalf("turns after recovery = %q", got)
	}
	if _, err := os.Stat(e.Store.Path(KindRecording, recID, kbdocCommitJournalFile)); !os.IsNotExist(err) {
		t.Fatalf("journal remains after recovery: %v", err)
	}
}

func TestKBDocCommitWithAuxRemoveRecovery(t *testing.T) {
	e := kbdocTestEngine(t)
	c2aSeed(t, e)
	turns := []byte("turns to restore\n")
	if err := os.WriteFile(auxTurnsPath(e), turns, 0o600); err != nil {
		t.Fatal(err)
	}
	journal := kbdocCommitUndo{Version: 1, ID: recID, Files: map[string][]byte{speakerTurnsFile: turns}}
	raw, _ := json.Marshal(journal)
	if err := os.WriteFile(e.Store.Path(KindRecording, recID, kbdocCommitJournalFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	// Simulate the remove having reached disk before the crash.
	if err := os.Remove(auxTurnsPath(e)); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.recoverKBDocGroup(recID); err != nil {
		t.Fatal(err)
	}
	if got, ok := readAuxTurns(t, e); !ok || string(got) != string(turns) {
		t.Fatalf("recovered turns = %q present=%v", got, ok)
	}

	// A nil before-image restores an absent file after a crashed replace.
	journal.Files[speakerTurnsFile] = nil
	raw, _ = json.Marshal(journal)
	if err := os.WriteFile(e.Store.Path(KindRecording, recID, kbdocCommitJournalFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(auxTurnsPath(e), []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := e.Store.recoverKBDocGroup(recID); err != nil {
		t.Fatal(err)
	}
	if _, ok := readAuxTurns(t, e); ok {
		t.Fatal("recovery did not remove a newly created speaker_turns.json")
	}
}

func TestKBDocCommitWithAuxRejectsPathLikeKind(t *testing.T) {
	e := kbdocTestEngine(t)
	c2aSeed(t, e)
	_, err := e.KBDoc().CommitWithAux(context.Background(), auxBaseCommit(1), []AuxChange{{
		Kind: AuxKind("../../" + speakerTurnsFile), Mode: AuxReplace, Bytes: []byte("x"),
	}})
	if err == nil {
		t.Fatal("path-like aux kind accepted")
	}
	if _, statErr := os.Stat(filepath.Join(e.Store.Dir, "..", "escape")); statErr == nil {
		t.Fatal("unexpected escaped file")
	}
}
