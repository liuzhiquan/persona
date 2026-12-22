package kb

// Controlled auxiliary documents belonging to an existing recording commit.
// Unlike a general file-write port, the kinds and their canonical filenames are
// fixed here so a speaker-turn update can join the same CAS and recovery group
// as meeting.json without changing the public kbdoc.Commit wire contract.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// AuxKind identifies one host-owned auxiliary document. The closed set is
// enforced by normalizeAuxChanges; the zero value is invalid.
type AuxKind = string

// AuxSpeakerTurns is speaker_turns.json, beside meta.json in the recording directory.
const AuxSpeakerTurns AuxKind = "speaker_turns"

// AuxMode says whether an auxiliary change replaces or removes its file.
// normalizeAuxChanges enforces the two values below.
type AuxMode = string

const (
	// AuxReplace writes Bytes verbatim, including any trailing newline.
	AuxReplace AuxMode = "replace"
	// AuxRemove deletes the file. Bytes must be empty.
	AuxRemove AuxMode = "remove"
)

// auxChange is the record shape; AuxChange is its exported alias. Keeping the
// defined type unexported avoids adding an exported-record baseline entry.
type auxChange struct {
	Kind           AuxKind `json:"kind"`
	Mode           AuxMode `json:"mode"`
	ExpectedDigest string  `json:"expected_digest,omitempty"`
	Bytes          []byte  `json:"bytes,omitempty"`
}

// AuxChange is one compare-and-swap change. ExpectedDigest is the lowercase
// hexadecimal SHA-256 of the current file. Empty means the file must be absent;
// thus replacing an existing file requires its current digest. A remove whose
// expected state is absent is a successful no-op.
type AuxChange = auxChange

const auxChangeMaxBytes = 2 << 20

func auxFileName(kind AuxKind) (string, bool) {
	if kind == AuxSpeakerTurns {
		return speakerTurnsFile, true
	}
	return "", false
}

// normalizeAuxChanges validates the closed set and returns the canonical CAS
// digest spelling used by idempotency fingerprints. It rejects two changes for
// one kind because their order and intermediate CAS would be ambiguous.
func normalizeAuxChanges(changes []AuxChange) ([]AuxChange, error) {
	if len(changes) == 0 {
		return nil, nil
	}
	out := make([]AuxChange, len(changes))
	seen := make(map[AuxKind]bool, len(changes))
	for i, ch := range changes {
		field := fmt.Sprintf("aux[%d]", i)
		if _, ok := auxFileName(ch.Kind); !ok {
			return nil, kbdocInvalid(field+".kind", "is not a supported auxiliary document")
		}
		if seen[ch.Kind] {
			return nil, kbdocConflict(field+".kind", "auxiliary document appears more than once")
		}
		seen[ch.Kind] = true
		switch ch.Mode {
		case AuxReplace:
			if len(ch.Bytes) > auxChangeMaxBytes {
				return nil, kbdocInvalid(field+".bytes", "exceeds 2 MiB")
			}
		case AuxRemove:
			if len(ch.Bytes) != 0 {
				return nil, kbdocInvalid(field+".bytes", "must be empty for remove")
			}
		default:
			return nil, kbdocInvalid(field+".mode", "must be replace or remove")
		}
		if ch.ExpectedDigest != "" {
			raw, err := hex.DecodeString(ch.ExpectedDigest)
			if err != nil || len(raw) != sha256.Size {
				return nil, kbdocInvalid(field+".expected_digest", "must be a SHA-256 hex digest")
			}
			ch.ExpectedDigest = strings.ToLower(ch.ExpectedDigest)
		}
		out[i] = ch
	}
	return out, nil
}

// checkAuxDigest compares raw with ExpectedDigest. A nil file is absent and
// only an empty ExpectedDigest matches it.
func checkAuxDigest(field string, raw []byte, expected string) error {
	actual := ""
	if raw != nil {
		sum := sha256.Sum256(raw)
		actual = hex.EncodeToString(sum[:])
	}
	if actual == expected {
		return nil
	}
	if expected == "" {
		return kbdocConflict(field, "auxiliary document already exists")
	}
	return kbdocConflict(field, "auxiliary document changed since its expected digest")
}

// applyAuxChanges runs inside the commit journal. It reports whether the
// speaker projection should be announced through MeetingChanged.
func (k *KBDoc) applyAuxChanges(rid string, changes []AuxChange) (bool, error) {
	changedSpeakers := false
	for _, ch := range changes {
		name, _ := auxFileName(ch.Kind)
		switch ch.Mode {
		case AuxReplace:
			if err := k.writeDomainPart(rid, name, ch.Bytes); err != nil {
				return false, err
			}
		case AuxRemove:
			if _, err := k.deleteDomainPart(rid, name); err != nil {
				return false, err
			}
		}
		if ch.Kind == AuxSpeakerTurns {
			changedSpeakers = true
		}
	}
	return changedSpeakers, nil
}
