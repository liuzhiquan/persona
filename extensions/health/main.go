// Command health is the standalone Health extension. This first package root
// owns the manifest, the declarative home and the private feature seams; the
// intake, strength, archive and device slices register into it later.
//
//persona:layer application
package main

import "github.com/nwverse/persona/sdk/go/ext"

func main() { ext.Main(Program()) }
