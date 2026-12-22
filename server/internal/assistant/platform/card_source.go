package platform

import "context"

// CardSourceSpendingCap is the shared card-ledger source for a global spending-cap owner notice (#32095),
// used by both the models component that pushes it and the assistant root's card_layers.go.
const CardSourceSpendingCap = "spending_cap"

// CardSourceTerminalCooldown is the shared card-ledger source for a terminal model cooldown owner notice (#32524).
const CardSourceTerminalCooldown = "terminal_cooldown"

// CardSourceMemoryMerge is the shared card-ledger source for the memory merge report's notice (#9440).
const CardSourceMemoryMerge = "memory_merge"

// Card source context carries the ledger source code point (internal/assistant/card_layers.go) from a component that
// pushes through Base.Push back to the assistant root, which owns the card ledger. The key lives here so the root and
// every component package tag the same value; the string itself is the source constant the root records.
type cardSourceKey struct{}

// WithCardSource returns ctx tagged with source for a push or card made at the call site.
func WithCardSource(ctx context.Context, source string) context.Context {
	return context.WithValue(ctx, cardSourceKey{}, source)
}

// CardSource returns the source tagged on ctx, or "" when the call site named none.
func CardSource(ctx context.Context) string {
	source, _ := ctx.Value(cardSourceKey{}).(string)
	return source
}

// cardLedgerKey carries the card-ledger tracking identity (source and owner) for a push that may be queued in the
// manager outbox. Only call sites that settle through the card ledger tag it, so untracked pushes never create
// pending ledger entries. The root's outbox reads it before waking replay.
type cardLedgerKey struct{}

type cardLedgerMeta struct {
	source, owner string
}

// WithCardLedger returns ctx tagged as card-ledger tracked for a push at source to owner.
func WithCardLedger(ctx context.Context, source, owner string) context.Context {
	return context.WithValue(ctx, cardLedgerKey{}, cardLedgerMeta{source: source, owner: owner})
}

// CardLedgerFromContext returns the push's card-ledger source, owner and whether the call site tracks the push in
// the card ledger.
func CardLedgerFromContext(ctx context.Context) (source, owner string, tracked bool) {
	meta, ok := ctx.Value(cardLedgerKey{}).(cardLedgerMeta)
	return meta.source, meta.owner, ok
}
