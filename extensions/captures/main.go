// Command captures runs the standalone quick-capture inbox over the extension protocol.
//
// This staging change deliberately has no production record-store implementation. The manager's installation-scoped
// record store (contract D) is not available yet, so the running package reports saving as unavailable instead of
// acknowledging a write into process memory. Tests exercise the complete flow against the private RecordStore seam.
//
//persona:layer application
package main

import (
	"context"
	"log"
)

func main() {
	if err := Run(context.Background(), ""); err != nil {
		log.Fatal(err)
	}
}
