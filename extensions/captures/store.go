package main

import (
	"context"
	"errors"
	"time"
)

// ErrCaptureNotFound means the requested row is absent from this scope.
var ErrCaptureNotFound = errors.New("capture not found")

// Filter selects records within one trusted scope. Statuses is empty for any status; UpdatedSince is inclusive and
// zero means no lower bound; Limit is the newest-first page size.
type Filter struct {
	Statuses     []Status
	UpdatedSince time.Time
	Limit        int
}

// RecordStore is the private persistence seam for the capture inbox. It is deliberately smaller than the host's
// capture database and contains no SQL, HTTP or server type.
//
// The future manager record-store adapter (contract D) implements this interface. Every method receives the trusted
// Scope, and the adapter must map both Owner and Installation into its key partition. Insert is the critical
// transaction: the operation-ID index and the capture record commit atomically, with the operation key required to
// be absent; on a conflict the adapter reads and returns the winner with created=false. A lost commit reply is
// therefore safe to retry with the same OperationID. Implementations must persist that commit before returning
// success; a process-local map is only a test fixture and never a production store.
type RecordStore interface {
	// Insert atomically creates one capture for a new operation ID or returns the existing capture for that ID.
	Insert(ctx context.Context, scope Scope, capture Capture) (stored Capture, created bool, err error)
	// List returns matching captures newest first, bounded by Filter.Limit.
	List(ctx context.Context, scope Scope, filter Filter) ([]Capture, error)
	// Pending returns new captures with fewer than maxSortAttempts attempts, oldest first.
	Pending(ctx context.Context, scope Scope, limit int) ([]Capture, error)
	// SaveClassification records a successful result only while the row is new or sorted. changed=false means the
	// row's owner-visible state moved on and the result must not overwrite it.
	SaveClassification(ctx context.Context, scope Scope, id CaptureID, result Classification, at time.Time) (changed bool, err error)
	// FailClassification records one failed attempt. The store marks a row failed at maxSortAttempts and otherwise
	// leaves it new so a later worker can retry.
	FailClassification(ctx context.Context, scope Scope, id CaptureID, at time.Time) error
}
