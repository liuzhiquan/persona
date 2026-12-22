// Package memorybridge connects authorized assistant conversation spaces to the
// optional memory-source methods. It owns space-bound request coordinates,
// fail-closed provenance checks, deterministic idempotency and the small receipt
// journal; provider selection, transport bounds and response parsing stay in
// extmgr. It knows no extension identifier and no discussion UI.
//
//persona:layer application
package memorybridge
