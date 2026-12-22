package main

import (
	_ "embed"
	"encoding/json"
)

//go:embed persona-extension.json
var authorManifest []byte

// manifest is the runtime form: source-only marketplace metadata is carried by
// the signed catalog entry instead of the installed manifest.
var manifest = packagedManifest(authorManifest)

var about = func() (m struct {
	ID      string
	Version string
}) {
	if err := json.Unmarshal(manifest, &m); err != nil {
		panic("invalid embedded persona-extension.json")
	}
	return m
}()

func packagedManifest(raw []byte) []byte {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		panic("invalid embedded persona-extension.json")
	}
	delete(fields, "tags")
	delete(fields, "replaces")
	delete(fields, "icon")
	out, err := json.Marshal(fields)
	if err != nil {
		panic("cannot marshal packaged manifest")
	}
	return out
}
