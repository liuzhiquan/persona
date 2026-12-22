package supervisionstore

import (
	"context"
	"errors"
	"sync"

	"github.com/nwverse/persona/server/internal/assistant/custody"
	"github.com/nwverse/persona/server/internal/assistant/custody/custodyadapt"
	"github.com/nwverse/persona/server/internal/domainkit/outcome"
)

const (
	custodyKindAgent        = "agent"
	custodyKindConversation = "conversation"
	custodyKindSession      = "session"
	custodyKindLead         = "lead"
	custodyKindMain         = "main"
	custodyUnsetMain        = "\x00unset-main"
)

// DefaultCustodyReadConcurrency caps concurrent custody store reads across active traversals
// so a burst of slow or canceled requests cannot exhaust the database connection pool.
const DefaultCustodyReadConcurrency = 16

// CustodyReadGate bounds concurrent custody store reads with immediate context cancellation.
// The zero value is ready for use with DefaultCustodyReadConcurrency.
type CustodyReadGate struct {
	once  sync.Once
	limit int
	sem   chan struct{}
}

// NewCustodyReadGate returns a gate allowing at most limit concurrent custody reads.
// Non-positive limits default to DefaultCustodyReadConcurrency.
func NewCustodyReadGate(limit int) *CustodyReadGate {
	if limit <= 0 {
		limit = DefaultCustodyReadConcurrency
	}
	return &CustodyReadGate{limit: limit}
}

func (g *CustodyReadGate) slots() chan struct{} {
	g.once.Do(func() {
		n := g.limit
		if n <= 0 {
			n = DefaultCustodyReadConcurrency
		}
		g.sem = make(chan struct{}, n)
	})
	return g.sem
}

// Do runs read while holding one concurrency slot. An already-ended context returns immediately
// without acquiring a slot or invoking read.
func (g *CustodyReadGate) Do(ctx context.Context, read func(context.Context) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if g == nil {
		return read(ctx)
	}
	sem := g.slots()
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return read(ctx)
}

// IsContextCanceled reports whether err or ctx reflects an explicit cancellation (for example,
// a disconnected HTTP client) whose read failures should abort quietly without flooding logs.
func IsContextCanceled(ctx context.Context, err error) bool {
	return errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled))
}

// IsContextEnded reports whether ctx has ended or err is a context cancellation/deadline error.
func IsContextEnded(ctx context.Context, err error) bool {
	return (ctx != nil && ctx.Err() != nil) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// ReadCustodyRow executes a bounded, context-aware custody lookup for machine/session.
// It returns (nil, false) when ctx has ended so callers can abort immediately without fallback
// lookups or repeated cancel log lines. Non-context errors are logged once and return (nil, true)
// so callers may still consult in-memory fallbacks.
func ReadCustodyRow[Row any](
	ctx context.Context,
	gate *CustodyReadGate,
	machine, session string,
	fetch func(context.Context, string, string) (*Row, error),
	logf func(string, ...any),
) (*Row, bool) {
	if ctx != nil && ctx.Err() != nil {
		return nil, false
	}
	var row *Row
	err := gate.Do(ctx, func(callCtx context.Context) error {
		var readErr error
		row, readErr = fetch(callCtx, machine, session)
		return readErr
	})
	if err != nil {
		if ctx != nil && ctx.Err() != nil {
			if !IsContextCanceled(ctx, err) && logf != nil {
				logf("custody: read %s/%s: %v", machine, session, err)
			}
			return nil, false
		}
		if IsContextCanceled(ctx, err) {
			return nil, false
		}
		if logf != nil {
			logf("custody: read %s/%s: %v", machine, session, err)
		}
		return nil, true
	}
	return row, true
}

// WalkCustodyChain traverses up to maxDepth parent hops from startMachine/startSession, checking
// ctx.Err() before every step and after every read so canceled requests stop in 0ms.
func WalkCustodyChain[Row any](
	ctx context.Context,
	maxDepth int,
	startMachine, startSession string,
	read func(context.Context, string, string) []Row,
	parentOf func(Row) (isAgent bool, parentMachine, parentSession string),
) ([]Row, map[string]bool) {
	if maxDepth <= 0 || (ctx != nil && ctx.Err() != nil) {
		return nil, nil
	}
	var rows []Row
	conversations := map[string]bool{}
	seen := map[[2]string]bool{}
	m, sid := startMachine, startSession
	for range maxDepth {
		if ctx != nil && ctx.Err() != nil {
			return nil, nil
		}
		if seen[[2]string{m, sid}] {
			break
		}
		seen[[2]string{m, sid}] = true
		found := read(ctx, m, sid)
		if ctx != nil && ctx.Err() != nil {
			return nil, nil
		}
		if len(found) == 0 {
			break
		}
		rows = append(rows, found...)
		isAgent, pm, ps := parentOf(found[0])
		if !isAgent {
			conversations[ps] = true
			break
		}
		m, sid = pm, ps
	}
	return rows, conversations
}

// CustodyIsDescendant reports whether child is caller's own custody descendant under main
// (never matching another conversation's agent solely via main's global level-4 fallback).
func CustodyIsDescendant(facts *custodyadapt.Facts, main string, caller, child custodyadapt.Record) bool {
	if main == "" {
		main = custodyUnsetMain
	}
	chain, fail := outcome.Unpack(facts.Resolve(main, child))
	if fail != nil {
		return false
	}
	hasNonMainOwner := false
	for _, lvl := range custodyadapt.Levels(chain) {
		switch lvl.Kind {
		case custodyKindAgent:
			if caller.Kind == custodyKindAgent && caller.Machine == lvl.Machine && caller.Session == lvl.Session {
				return true
			}
		case custodyKindSession, custodyKindLead:
			hasNonMainOwner = true
			if caller.Kind == custodyKindConversation && caller.Session == lvl.Session {
				return true
			}
		case custodyKindMain:
			if !hasNonMainOwner && caller.Kind == custodyKindConversation && caller.Session == lvl.Session {
				return true
			}
		}
	}
	return false
}

// CustodySpaceOfAgent returns the space of the dispatching conversation on child's custody chain, or "".
func CustodySpaceOfAgent(facts *custodyadapt.Facts, main string, child custodyadapt.Record, spaceOf func(string) (string, bool)) string {
	if main == "" {
		main = custodyUnsetMain
	}
	chain, fail := outcome.Unpack(facts.Resolve(main, child))
	if fail != nil {
		return ""
	}
	for _, lvl := range custodyadapt.Levels(chain) {
		if lvl.Kind == custodyKindSession || lvl.Kind == custodyKindLead {
			if sp, ok := spaceOf(lvl.Session); ok && sp != "" {
				return sp
			}
		}
	}
	return ""
}

// CustodyAuthorize evaluates custody authorization for caller performing action on target under main,
// substituting a non-matching placeholder when main is unset so direct dispatchers and space leads still authorize.
func CustodyAuthorize(facts *custodyadapt.Facts, main string, caller, target custodyadapt.Record, targetSpace string, action custody.Action) custody.Access {
	if main == "" {
		main = custodyUnsetMain
	}
	return facts.Authorize(main, caller, target, targetSpace, action)
}

// CustodyCovers reports whether chain covers caller.
func CustodyCovers(chain custody.Chain, caller custodyadapt.Record) bool {
	party, fail := outcome.Unpack(custodyadapt.Party(caller))
	return fail == nil && chain.Covers(party)
}

// IncludeAgentByCustody decides whether target belongs in an agents_list result for caller/scope
// using one already-loaded custodyadapt.Facts snapshot (avoiding repeated custody walks per session).
func IncludeAgentByCustody(
	facts *custodyadapt.Facts,
	main string,
	caller, target custodyadapt.Record,
	hasCaller, callerIsLead, explicitSpace, isSubagent, isFolded, isCodexSubagent bool,
	scope, callerSpace, targetSpace string,
	spaceOf func(string) (string, bool),
) bool {
	if main == "" {
		main = custodyUnsetMain
	}
	isMine := hasCaller && CustodyIsDescendant(facts, main, caller, target)
	hasCustody := isMine
	if !hasCustody && (isSubagent || isFolded || isCodexSubagent) {
		_, fail := outcome.Unpack(facts.Resolve(main, target))
		hasCustody = fail == nil
	}
	if isCodexSubagent && !hasCustody {
		return false
	}
	switch scope {
	case "mine":
		return isMine
	case "space":
		if callerSpace != "" {
			if isMine || targetSpace == callerSpace && (hasCustody || !isSubagent && !isFolded) {
				return true
			}
			if callerIsLead && CustodyAuthorize(facts, main, caller, target, targetSpace, custody.ActionList()).Allows() {
				return true
			}
			return CustodySpaceOfAgent(facts, main, target, spaceOf) == callerSpace
		}
		return isMine || (targetSpace == "" && (hasCustody || !isSubagent && !isFolded))
	case "default_space":
		return isMine || (targetSpace == callerSpace && !isSubagent && !isFolded)
	default:
		if isMine {
			return true
		}
		if explicitSpace && targetSpace != callerSpace {
			return false
		}
		if isSubagent || isFolded {
			return hasCustody
		}
		return true
	}
}
