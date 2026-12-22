// Package artifactapp owns the stateful page-data write side of published artifacts: the dual-index pending
// confirmation book, optimistic-version preflight and commit orchestration, the page-state read/write commands,
// the in-memory blob fallback and the buffered view counters.
//
// The Hub root keeps HTTP decoding, owner admission, bus membership forwarding, mesh delivery and lifecycle
// recovery. It reaches this package through narrow store interfaces and keeps the concrete *db.DB binding.
//
//persona:layer application
package artifactapp
