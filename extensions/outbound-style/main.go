// Command outbound-style runs the message-surface outbound extension over the hub's stdio protocol.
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
