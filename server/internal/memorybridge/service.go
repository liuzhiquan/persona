package memorybridge

import (
	"context"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"
)

// Memory is the provider-neutral subset of the extension manager used here.
// *extmgr.Manager implements it; tests supply a fake.
type Memory interface {
	MemoryTensionBrief(ctx context.Context, provider string, params wire.MemoryTensionBriefParams) (wire.MemoryTensionBriefResult, error)
	MemoryLedgerFeedback(ctx context.Context, provider string, params wire.MemoryLedgerFeedbackParams) (wire.MemoryLedgerFeedbackResult, error)
}

// MemorySource resolves the current manager lazily because the assistant binds
// extensions after its routes and components are constructed.
type MemorySource func() Memory

// ReceiptStore is the durable assistant setting store. Values are JSON maps,
// so this package needs no database migration and no db-package surface.
type ReceiptStore interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, value any) error
}

// SpaceHidden reports whether the track's rules deny this memory reader. It is
// the existing extension-trust gate, not a new membership table.
type SpaceHidden func(ctx context.Context, space string) bool

// SourceAuthorizer verifies every opaque source handle of one analogy for the
// origin space. It returns true only when all references are readable by the
// caller. Unknown handle schemes must return false (fail closed).
type SourceAuthorizer func(ctx context.Context, space string, refs []string) bool

type options struct {
	hidden    SpaceHidden
	authorize SourceAuthorizer
	now       func() time.Time
}

// Option configures visibility, source verification or the clock.
type Option func(*options)

// WithSpaceHidden installs the authoritative track-visibility check. Without
// it every space is treated as hidden.
func WithSpaceHidden(fn SpaceHidden) Option {
	return func(o *options) { o.hidden = fn }
}

// WithSourceAuthorizer installs source-handle verification. Without it every
// analogy carrying source references is dropped.
func WithSourceAuthorizer(fn SourceAuthorizer) Option {
	return func(o *options) { o.authorize = fn }
}

// WithClock replaces the wall clock in deterministic tests.
func WithClock(now func() time.Time) Option {
	return func(o *options) { o.now = now }
}

// Service holds the bridge's process-local lock stripes; durable dedupe state
// lives in ReceiptStore so a restart replays the same conclusion keys.
type Service struct {
	memory    MemorySource
	receipts  ReceiptStore
	hidden    SpaceHidden
	authorize SourceAuthorizer
	logf      func(format string, args ...any)
	now       func() time.Time

	gatesMu sync.Mutex
	gates   map[string]*sessionGate
}

// New builds a bridge. A nil receipt store makes feedback fail closed before
// dispatch; reads remain available.
func New(memory MemorySource, receipts ReceiptStore, logf func(format string, args ...any), opts ...Option) *Service {
	cfg := options{}
	for _, opt := range opts {
		if opt != nil {
			opt(&cfg)
		}
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	now := cfg.now
	if now == nil {
		now = time.Now
	}
	return &Service{
		memory:    memory,
		receipts:  receipts,
		hidden:    cfg.hidden,
		authorize: cfg.authorize,
		logf:      logf,
		now:       now,
		gates:     map[string]*sessionGate{},
	}
}

func (s *Service) provider() Memory {
	if s == nil || s.memory == nil {
		return nil
	}
	return s.memory()
}

func (s *Service) spaceAllowed(ctx context.Context, space string) bool {
	if blockedSpace(space) {
		return false
	}
	if s.hidden == nil {
		return false
	}
	return !s.hidden(ctx, space)
}

func (s *Service) sourcesAllowed(ctx context.Context, space string, refs []string) bool {
	if len(refs) == 0 || len(refs) > 3 || s.authorize == nil {
		return false
	}
	for _, ref := range refs {
		if ref == "" || len(ref) > 128 {
			return false
		}
	}
	return s.authorize(ctx, space, refs)
}
