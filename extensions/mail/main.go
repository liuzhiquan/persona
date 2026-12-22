// Command mail runs the Mail connector over the hub's stdio protocol.
//
//persona:layer application
package main

import (
	"github.com/nwverse/persona/sdk/go/ext"

	"github.com/nwverse/persona-extensions/extensions/mail/internal/program"
)

func main() { ext.Main(program.New(manifest)) }
