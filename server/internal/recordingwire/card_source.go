package recordingwire

import "context"

// cardSourceKey carries the card-ledger source of a recording module push to the core host, which owns the ledger.
// The module names its source on the context before Notify so a queued push is registered before outbox replay.
type cardSourceKey struct{}

// WithCardSource returns ctx tagged with the card-ledger source of a push made by the recording module.
func WithCardSource(ctx context.Context, source string) context.Context {
	return context.WithValue(ctx, cardSourceKey{}, source)
}

// CardSource returns the card-ledger source tagged on ctx, or "" when the call named none.
func CardSource(ctx context.Context) string {
	source, _ := ctx.Value(cardSourceKey{}).(string)
	return source
}
