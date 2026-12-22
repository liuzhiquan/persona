// Package strength implements the Health strength slice: exercises and their
// catalog links, sets, workouts, plans, drafts with atomic settlement receipts,
// localized reports and authorized catalog diagrams.
//
// The package owns its business types and depends only on healthapi, the public
// extension SDK and the standard library. Persistence, catalog/media access and
// projection of an existing assistant card are ports supplied by integration.
// There is deliberately no conversation or session writer here: settlement
// commits training records and a receipt, and a card projector may only update
// the card it is given.
//
//persona:layer application
package strength
