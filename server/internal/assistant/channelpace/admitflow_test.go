package channelpace_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/channelpace"
)

type pendingHost struct {
	rows       []channelpace.PendingRow
	active     map[int64]bool
	launched   []int64
	reads      int
	failReads  bool
	loaded     bool
	markedLoad int
}

func (h *pendingHost) AdmissionsLoaded() bool { return h.loaded }
func (h *pendingHost) PendingRows(context.Context) ([]channelpace.PendingRow, error) {
	h.reads++
	if h.failReads {
		return nil, errors.New("read failed")
	}
	return h.rows, nil
}
func (h *pendingHost) AdmissionActive(seq int64) bool { return h.active[seq] }
func (h *pendingHost) LaunchPending(row channelpace.PendingRow) {
	h.launched = append(h.launched, row.Seq())
}
func (h *pendingHost) MarkAdmissionsLoaded() {
	h.loaded = true
	h.markedLoad++
}

func TestLoadPendingLaunchesNewRowsInSequenceOrderOnce(t *testing.T) {
	h := &pendingHost{
		rows: []channelpace.PendingRow{
			channelpace.NewPendingRow(1, "chat", "t1", 2),
			channelpace.NewPendingRow(2, "chat", "t1", 2),
			channelpace.NewPendingRow(3, "chat", "t2", 2),
		},
		active: map[int64]bool{2: true},
	}
	if err := channelpace.LoadPending(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	if want := []int64{1, 3}; !reflect.DeepEqual(h.launched, want) {
		t.Fatalf("launched %v, want %v in database sequence order", h.launched, want)
	}
	if h.markedLoad != 1 {
		t.Fatalf("marked loaded %d times", h.markedLoad)
	}
	if err := channelpace.LoadPending(context.Background(), h); err != nil {
		t.Fatal(err)
	}
	if h.reads != 1 || len(h.launched) != 2 {
		t.Fatalf("second load reread rows (%d) or relaunched %v", h.reads, h.launched)
	}
}

func TestLoadPendingReadFailureDoesNotMarkLoaded(t *testing.T) {
	h := &pendingHost{failReads: true}
	if err := channelpace.LoadPending(context.Background(), h); err == nil {
		t.Fatal("a failed pending read was reported as success")
	}
	if h.loaded || h.markedLoad != 0 || len(h.launched) != 0 {
		t.Fatalf("failed load changed state: loaded=%v marks=%d launched=%v", h.loaded, h.markedLoad, h.launched)
	}
}
