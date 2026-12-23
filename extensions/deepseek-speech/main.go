// Command deepseek-speech runs the extension over the hub's stdio protocol and HTTP socket.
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
