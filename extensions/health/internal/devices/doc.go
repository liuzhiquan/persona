// Package devices implements the Health area for phone transport, told
// entries, workout report receipts and their strongly typed assistant tools.
//
// The package owns its contracts. It depends only on healthapi, the public
// extension SDK and the standard library. Persistence, device relay delivery,
// task creation and execution receipts are ports supplied by the trusted
// integration; nothing here writes a scheduler table, chooses a conversation
// or bypasses owner approval.
//
// A device read is addressed to one explicitly selected device. Offline,
// missing system permission and an unknown selection are reported as
// unavailable, never as an empty health history and never by trying another
// device.
//
//persona:layer application
package devices
