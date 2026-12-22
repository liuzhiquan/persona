// Package archive implements the Health raw-sample archive area: validated
// upload batches, durable-looking batch receipts, monotonic change numbers,
// sample and change paging, deletion tombstones and the full-re-read sweep
// guard.
//
// The package owns its contracts and depends only on healthapi, the public
// extension SDK and the standard library. Persistence is a port supplied by
// integration; MemoryStore is the reference transactional implementation used
// by tests and by the first standalone wiring. Nothing here reads phone
// permissions, enables the archive implicitly or touches another extension's
// records.
//
//persona:layer application
package archive
