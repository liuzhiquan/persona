package relayrows

import (
	"testing"
)

func TestSplitThenJoinKeepsEveryConversation(t *testing.T) {
	doc := []byte(`{"consumed_conclusions":{"once":"2026-01-02T00:00:00Z"},"queue":{"a":[{"once_id":"1","text":"one"}],"b":[{"text":"two"}]},"spoke":{"a":"2026-01-02T00:00:00Z"}}`)
	head, rows, err := split(doc)
	if err != nil {
		t.Fatal(err)
	}
	if string(head) != `{"consumed_conclusions":{"once":"2026-01-02T00:00:00Z"}}` || len(rows) != 2 {
		t.Fatalf("head %s rows %v", head, rows)
	}
	joined, legacy, err := join(head, rows)
	if err != nil || legacy {
		t.Fatalf("legacy=%v err=%v", legacy, err)
	}
	if string(canonical(joined)) != string(canonical(doc)) {
		t.Fatalf("joined %s", joined)
	}
}

func TestJoinPutsAnOlderWritersQueueAfterTheRowsOnce(t *testing.T) {
	head := []byte(`{"queue":{"a":[{"once_id":"1","text":"edited"},{"once_id":"2","text":"newer"}]},"spoke":{"a":"2026-01-03T00:00:00Z"}}`)
	rows := sections{"a": []byte(`{"queue":[{"once_id":"0","text":"oldest"},{"once_id":"1","text":"first"}],"spoke":"2026-01-02T00:00:00Z"}`)}
	joined, legacy, err := join(head, rows)
	if err != nil || !legacy {
		t.Fatalf("legacy=%v err=%v", legacy, err)
	}
	want := `{"queue":{"a":[{"once_id":"0","text":"oldest"},{"once_id":"1","text":"edited"},{"once_id":"2","text":"newer"}]},"spoke":{"a":"2026-01-03T00:00:00Z"}}`
	if string(canonical(joined)) != want {
		t.Fatalf("joined %s", joined)
	}
}
