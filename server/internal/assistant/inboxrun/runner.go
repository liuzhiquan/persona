package inboxrun

import (
	"context"
	"encoding/json"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connectorwire"
)

// Host is what the component needs from the root assistant package. Only the
// inbox round entry point and one existence probe touch the root book; the
// root adapter is a handful of one-line methods.
type Host interface {
	// Store returns the durable settings KV (the manager store).
	Store() KV
	// ApplyRound applies one inbox round through the normal collection path
	// (dedup, persistence, deterministic rule tier).
	ApplyRound(ctx context.Context, round assistantwire.InboxRound) error
	// Existing includes filed items that aged out of the book but remain in history.
	Existing(ctx context.Context, ids []string) (map[string]bool, error)
	// Logf records a diagnostic line.
	Logf(format string, args ...any)
}

// IncludeHistory looks up all cache misses in one read. A storage failure
// leaves the entire poll retryable without running any filter.
func IncludeHistory(ctx context.Context, history interface {
	DoneInboxItemsByID(context.Context, []string) ([][]byte, error)
}, found map[string]bool) (map[string]bool, error) {
	var missing []string
	for id, ok := range found {
		if !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) == 0 || history == nil {
		return found, nil
	}
	rows, err := history.DoneInboxItemsByID(ctx, missing)
	if err != nil {
		return nil, err
	}
	for _, raw := range rows {
		var item struct{ ID string }
		if err := json.Unmarshal(raw, &item); err != nil {
			return nil, err
		}
		found[item.ID] = true
	}
	return found, nil
}

// applyRound publishes each move once, with the script's decision already applied.
// Repeated polls must leave the saved decision alone.
func (r *Runner) applyRound(ctx context.Context, cfg Config, name string, things []connectorwire.InboxThing) error {
	seen := make(map[string]bool, len(things))
	ids := make([]string, 0, len(things))
	unique := things[:0]
	for _, t := range things {
		id := ConnectorItemID(SourceID, t.Thread, t.Last)
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
			unique = append(unique, t)
		}
	}
	existed, err := r.host.Existing(ctx, ids)
	if err != nil {
		return err
	}
	things = unique[:0]
	for i, id := range ids {
		if !existed[id] {
			things = append(things, unique[i])
		}
	}
	if len(things) == 0 {
		return nil
	}
	scripts := map[string]Script{}
	for _, sc := range cfg.Scripts {
		scripts[sc.ID] = sc
	}
	for i, it := range CollectedFromThings(things, existed, ConnectorItemID) {
		t := &things[i]
		if t.Oncall != nil && t.Oncall.Severity == connectorwire.OncallSeverityP0 {
			t.Tier = connectorwire.TierAction
			continue
		}
		rule := MatchRule(cfg.Rules, SourceID, it.Tags)
		if rule == nil {
			continue
		}
		if sc := scripts[rule.ScriptID]; sc.Enabled {
			v := r.runScriptFor(ctx, rule, sc, it)
			if decision := VerdictThings(it, v.Action, v.Note); len(decision) != 0 {
				t.Done, t.Tier, t.Why = decision[0].Done, connectorwire.TierFYI, decision[0].Why
			} else {
				t.Tier = connectorwire.TierAction
			}
		}
	}
	return r.host.ApplyRound(ctx, assistantwire.InboxRound{Round: "inboxrun:" + name,
		Sources: []assistantwire.InboxSource{{ID: SourceID, Name: name, Things: things}}})
}

// Runner serializes polls through the first publication and audit write. Interval
// throttling survives a restart through the persisted audit ring.
type Runner struct {
	mu   sync.Mutex
	host Host
	now  func() time.Time
}

// NewRunner builds a Runner.
func NewRunner(host Host) *Runner {
	return &Runner{host: host, now: time.Now}
}

// RunDue scans the config once and runs every enabled source whose interval is
// due. It returns the number of source runs attempted.
func (r *Runner) RunDue(ctx context.Context, cfg Config) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	NormalizeConfig(&cfg)
	if !cfg.Enabled {
		return 0
	}
	now := r.now().UTC()
	lastRuns := LastRunTimes(ctx, r.host.Store())
	ran := 0
	for _, src := range cfg.Sources {
		if !src.Enabled {
			continue
		}
		if !NextDue(lastRuns[src.ID], time.Duration(src.IntervalSeconds)*time.Second, now) {
			continue
		}
		ran++
		r.runSource(ctx, cfg, src)
	}
	return ran
}

// RunSource executes one source and filters new records before ingestion.
func (r *Runner) RunSource(ctx context.Context, cfg Config, src CommandSource) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.runSource(ctx, cfg, src)
}

func (r *Runner) runSource(ctx context.Context, cfg Config, src CommandSource) {
	started := r.now().UTC()
	timeout := time.Duration(src.TimeoutSeconds) * time.Second
	res := RunExecutable(ctx, src.Command, src.Args, nil, timeout)
	detail := res.Stderr
	ok := res.ExitCode == 0 && !res.TimedOut
	if res.TimedOut {
		detail = "command timed out after " + timeout.String()
	}
	// Every audit detail is bounded to 512 bytes, including a successful run
	// whose stderr carried a large diagnostic blob.
	detail = clip(detail, 512)
	_ = AppendAudit(ctx, r.host.Store(), AuditEntry{
		Kind: "source_run", RefID: src.ID, RefName: src.Name, OK: ok,
		ExitCode: res.ExitCode, TimedOut: res.TimedOut, Truncated: res.Truncated,
		DurationMS: res.Duration.Milliseconds(), Detail: detail,
	})
	if !ok {
		r.host.Logf("inboxrun: source %q failed: %s", src.ID, detail)
		return
	}
	records, err := ParseOutput(src.Format, res.Stdout)
	if err != nil {
		_ = AppendAudit(ctx, r.host.Store(), AuditEntry{
			Kind: "source_run", RefID: src.ID, RefName: src.Name, OK: false,
			DurationMS: res.Duration.Milliseconds(), Detail: clip("parse: "+err.Error(), 512),
		})
		r.host.Logf("inboxrun: source %q output parse failed: %v", src.ID, err)
		return
	}
	if len(records) == 0 {
		return
	}
	things := ToThings(src, records, started)
	if err := r.applyRound(ctx, cfg, src.Name, things); err != nil {
		_ = AppendAudit(ctx, r.host.Store(), AuditEntry{
			Kind: "source_run", RefID: src.ID, RefName: src.Name, OK: false,
			DurationMS: res.Duration.Milliseconds(), Detail: clip("ingest: "+err.Error(), 512),
		})
		r.host.Logf("inboxrun: source %q ingest failed: %v", src.ID, err)
		return
	}
}

// MatchRule returns the first enabled-shaped rule matching the source and one of
// the item's tags. Rules are evaluated in registration order; the caller keeps
// the list deterministic.
func MatchRule(rules []Rule, sourceID string, tags []Tag) *Rule {
	for i := range rules {
		rl := &rules[i]
		if rl.Source != sourceID {
			continue
		}
		for _, t := range tags {
			if t.Key == rl.Tag && t.Value == rl.Value {
				return rl
			}
		}
	}
	return nil
}

func (r *Runner) runScriptFor(ctx context.Context, rule *Rule, sc Script, it CollectedItem) Verdict {
	payload := ItemPayload{
		ID: it.ID, Source: SourceID, Kind: "command", Title: it.Title,
		Preview: it.Preview, Body: it.Body, Tags: it.Tags,
	}
	raw, _ := json.Marshal(payload)
	timeout := time.Duration(sc.TimeoutSeconds) * time.Second
	res := RunExecutable(ctx, sc.Path, sc.Args, raw, timeout)
	verdict := Verdict{Action: VerdictEscalate}
	ok := res.ExitCode == 0 && !res.TimedOut
	note := ""
	if ok {
		v, err := ParseVerdict(res.Stdout)
		if err != nil {
			ok = false
			note = "invalid script verdict: " + err.Error()
		} else {
			verdict = v
			note = v.Note
		}
	} else if res.TimedOut {
		note = "script timed out"
	} else {
		note = clip(firstNonEmpty(res.Stderr, "script exited "+itoa(res.ExitCode)), 512)
	}
	if !ok {
		// Fail closed: the item stays on the normal user/AI path.
		verdict.Action = VerdictEscalate
	}
	_ = AppendAudit(ctx, r.host.Store(), AuditEntry{
		Kind: "script_run", RefID: sc.ID, RefName: sc.Name, ItemID: it.ID, RuleID: rule.ID,
		OK: ok, ExitCode: res.ExitCode, Verdict: verdict.Action,
		TimedOut: res.TimedOut, Truncated: res.Truncated, DurationMS: res.Duration.Milliseconds(),
		Detail: clip(note, 512),
	})
	return verdict
}

// Loop ticks until ctx ends. The interval is short so a newly enabled source is
// picked up promptly; due timing still comes from each source's own interval.
const LoopTick = 15 * time.Second

// Loop runs RunDue on a ticker. Config is read through the host each tick so
// setting changes take effect without a restart.
func (r *Runner) Loop(ctx context.Context, load func(context.Context) (Config, error)) {
	t := time.NewTicker(LoopTick)
	defer t.Stop()
	r.tick(ctx, load)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			r.tick(ctx, load)
		}
	}
}

// LoopWithStore runs Loop, loading the registration from kv on every tick. It
// keeps the root wiring to a single call.
func (r *Runner) LoopWithStore(ctx context.Context, kv KV) {
	r.Loop(ctx, func(c context.Context) (Config, error) { return LoadConfig(c, kv) })
}

func (r *Runner) tick(ctx context.Context, load func(context.Context) (Config, error)) {
	cfg, err := load(ctx)
	if err != nil {
		r.host.Logf("inboxrun: config load failed: %v", err)
		return
	}
	r.RunDue(ctx, cfg)
}
