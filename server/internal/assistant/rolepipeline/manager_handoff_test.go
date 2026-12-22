package rolepipeline

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/proto"
)

type handoffTestHost struct {
	ManagerHost

	mu              sync.Mutex
	pipeline        *assistantwire.RolePipeline
	logs            []string
	dispatchCtxErr  error
	dispatchCalls   int
	startCtxErr     error
	startCalls      int
	linkCalls       int
	newWorktreeErr  error
	deliverySaveErr error
	applyErr        error
	applyCalls      int
	started         chan struct{}
	saved           chan struct{}
	logged          chan struct{}
}

func newHandoffTestHost(p *assistantwire.RolePipeline) *handoffTestHost {
	return &handoffTestHost{pipeline: Clone(p), started: make(chan struct{}, 1), saved: make(chan struct{}, 8), logged: make(chan struct{}, 16)}
}

func (h *handoffTestHost) Delivery(string) DeliveryHost { return &handoffTestDelivery{h} }

func (h *handoffTestHost) Dispatch(ctx context.Context, _ string, _ *assistantwire.RolePipeline) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.dispatchCalls++
	h.dispatchCtxErr = ctx.Err()
	return nil
}

func (h *handoffTestHost) StartWorker(ctx context.Context, _ string, _ assistantwire.ResolvedLaunchWire, _, _ any, _, _ string, _ proto.StartIdempotencyKey) (proto.Session, error) {
	h.mu.Lock()
	h.startCalls++
	h.startCtxErr = ctx.Err()
	h.mu.Unlock()
	select {
	case h.started <- struct{}{}:
	default:
	}
	return proto.Session{MachineID: "box", SessionID: "sess_new", Agent: "claude"}, nil
}

func (h *handoffTestHost) NewWorktree(context.Context, string, int, string, string) (string, error) {
	return "", h.newWorktreeErr
}

func (h *handoffTestHost) ApplyReceipt(context.Context, string, assistantwire.RolePipelineReceipt, int64, time.Time) (*assistantwire.RolePipeline, assistantwire.RolePipelineDecision, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.applyCalls++
	return Clone(h.pipeline), assistantwire.RolePipelineDecision{}, h.applyErr
}

func (h *handoffTestHost) Load(context.Context, string) (*assistantwire.RolePipeline, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return Clone(h.pipeline), nil
}

func (h *handoffTestHost) Logf(format string, args ...any) {
	h.mu.Lock()
	h.logs = append(h.logs, fmt.Sprintf(format, args...))
	h.mu.Unlock()
	select {
	case h.logged <- struct{}{}:
	default:
	}
}

func (h *handoffTestHost) Lang(context.Context) string { return "en" }
func (h *handoffTestHost) Title(string) string         { return "Fix the bug" }
func (h *handoffTestHost) Notes(string) string         { return "" }
func (h *handoffTestHost) Unknown(error) bool          { return false }
func (h *handoffTestHost) On(context.Context) bool     { return true }
func (h *handoffTestHost) Save(context.Context, *assistantwire.RolePipeline, int64, time.Time) (*assistantwire.RolePipeline, error) {
	return Clone(h.pipeline), nil
}

func (h *handoffTestHost) snapshot() (*assistantwire.RolePipeline, []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return Clone(h.pipeline), append([]string(nil), h.logs...)
}

type handoffTestDelivery struct{ h *handoffTestHost }

func (d *handoffTestDelivery) On(context.Context) bool { return true }

func (d *handoffTestDelivery) Load(context.Context) (*assistantwire.RolePipeline, error) {
	d.h.mu.Lock()
	defer d.h.mu.Unlock()
	return Clone(d.h.pipeline), nil
}

func (d *handoffTestDelivery) Save(_ context.Context, p *assistantwire.RolePipeline, _ int64, _ time.Time) (*assistantwire.RolePipeline, error) {
	d.h.mu.Lock()
	if d.h.deliverySaveErr != nil {
		err := d.h.deliverySaveErr
		d.h.mu.Unlock()
		return nil, err
	}
	p = Clone(p)
	p.Revision++
	d.h.pipeline = Clone(p)
	d.h.mu.Unlock()
	select {
	case d.h.saved <- struct{}{}:
	default:
	}
	return Clone(p), nil
}

func (*handoffTestDelivery) Call(context.Context, string, string, any, any) error { return nil }
func (d *handoffTestDelivery) Link(context.Context, assistantwire.RolePipelineStageSession) error {
	d.h.mu.Lock()
	defer d.h.mu.Unlock()
	d.h.linkCalls++
	return nil
}
func (*handoffTestDelivery) Release(context.Context, assistantwire.RolePipelineMachineID, assistantwire.RolePipelineSessionID) {
}

func TestFinishReviewCommitUsesUncanceledContextForDispatch(t *testing.T) {
	p := testPipeline(t, 2)
	p.State = assistantwire.RolePipelineStateRework
	host := newHandoffTestHost(p)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	commit := &ReviewCommit{Plan: ReviewPlan{Sync: TaskReviewSync{Dispatch: true}}}
	if err := FinishReviewCommit(ctx, host, "t1", commit, Clone(p)); err != nil {
		t.Fatal(err)
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	if host.dispatchCalls != 1 || host.dispatchCtxErr != nil {
		t.Fatalf("dispatch calls=%d ctxErr=%v", host.dispatchCalls, host.dispatchCtxErr)
	}
}

func TestStartWorkerAsyncUsesUncanceledContextAndLogsWorkspaceFailure(t *testing.T) {
	now := time.Now()
	newPlan := func(p *assistantwire.RolePipeline, worktree bool) *DispatchPlan {
		op := &assistantwire.RoleStageDelivery{PriorState: p.State, Key: proto.NewStartIdempotencyKey(now),
			Target: assistantwire.RolePipelineStageSession{StageIndex: 0, MachineID: "box", Cwd: "/code"}}
		p.Delivery = op
		return &DispatchPlan{StageIndex: 0, Prev: assistantwire.RolePipelineStageSession{}, Target: op.Target,
			Launch:   StageLaunch{Runtime: "claude", Worktree: worktree},
			Resolved: assistantwire.ResolvedLaunchWire{Machine: "box", Workdir: "/code", Runtime: "claude"}}
	}

	t.Run("canceled caller context still starts the claimed worker", func(t *testing.T) {
		p := testPipeline(t, 2)
		p.State = assistantwire.RolePipelineRunning
		plan := newPlan(p, false)
		host := newHandoffTestHost(p)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		StartWorkerAsync(ctx, host, "t1", p, plan)
		select {
		case <-host.started:
		case <-time.After(2 * time.Second):
			t.Fatal("worker was not started")
		}
		select {
		case <-host.saved:
		case <-time.After(2 * time.Second):
			t.Fatal("handoff was not finished")
		}
		host.mu.Lock()
		defer host.mu.Unlock()
		if host.startCalls != 1 || host.startCtxErr != nil {
			t.Fatalf("start calls=%d ctxErr=%v", host.startCalls, host.startCtxErr)
		}
	})

	t.Run("workspace preparation failure is logged and recorded", func(t *testing.T) {
		p := testPipeline(t, 2)
		p.State = assistantwire.RolePipelineRunning
		plan := newPlan(p, true)
		host := newHandoffTestHost(p)
		host.newWorktreeErr = errors.New("not a git repository")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		StartWorkerAsync(ctx, host, "t1", p, plan)
		select {
		case <-host.saved:
		case <-time.After(2 * time.Second):
			t.Fatal("workspace failure was not recorded")
		}
		timeout := time.NewTimer(2 * time.Second)
		defer timeout.Stop()
		var doc *assistantwire.RolePipeline
		var logs []string
		for {
			doc, logs = host.snapshot()
			if strings.Contains(strings.Join(logs, "\n"), "prepare handoff workspace") {
				break
			}
			select {
			case <-host.logged:
			case <-timeout.C:
				t.Fatalf("workspace failure was not logged: %v", logs)
			}
		}
		if doc.Delivery != nil || len(doc.Attempts) == 0 || doc.Attempts[len(doc.Attempts)-1].Kind != assistantwire.RoleReceiptBlocked ||
			!strings.Contains(doc.Attempts[len(doc.Attempts)-1].Summary, "not a git repository") {
			t.Fatalf("recorded workspace failure = %+v", doc)
		}
		host.mu.Lock()
		defer host.mu.Unlock()
		if host.startCalls != 0 {
			t.Fatalf("worker started despite workspace failure: %d", host.startCalls)
		}
	})

	t.Run("non-conflict finish failure falls back to load and block stage", func(t *testing.T) {
		p := testPipeline(t, 2)
		p.State = assistantwire.RolePipelineRunning
		plan := newPlan(p, true)
		host := newHandoffTestHost(p)
		host.newWorktreeErr = errors.New("not a git repository")
		host.deliverySaveErr = errors.New("store down")
		host.applyErr = errors.New("blocked save failed")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		StartWorkerAsync(ctx, host, "t1", p, plan)
		timeout := time.NewTimer(2 * time.Second)
		defer timeout.Stop()
		var logs []string
		for {
			_, logs = host.snapshot()
			if strings.Contains(strings.Join(logs, "\n"), "blocked receipt") {
				break
			}
			select {
			case <-host.logged:
			case <-timeout.C:
				t.Fatalf("fallback was not logged: %v", logs)
			}
		}
		host.mu.Lock()
		defer host.mu.Unlock()
		if host.applyCalls == 0 {
			t.Fatalf("BlockStage was not attempted: logs=%v", logs)
		}
		joined := strings.Join(logs, "\n")
		if !strings.Contains(joined, "record handoff workspace failure") || !strings.Contains(joined, "blocked receipt") {
			t.Fatalf("fallback logs missing: %v", logs)
		}
	})
}
