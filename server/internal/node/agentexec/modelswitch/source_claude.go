package modelswitch

import (
	"encoding/json"
	"errors"

	"github.com/nwverse/persona/server/internal/modelhttp"
)

type claudeSettingsBundle struct {
	Merged map[string]json.RawMessage `json:"merged"`
	Own    map[string]json.RawMessage `json:"own"`
	Mine   map[string]json.RawMessage `json:"mine"`
}

func decodeEnvRaw(doc map[string]json.RawMessage, dst map[string]json.RawMessage) {
	raw, ok := doc["env"]
	if !ok || len(raw) == 0 {
		return
	}
	var vars map[string]json.RawMessage
	if err := json.Unmarshal(raw, &vars); err != nil {
		return
	}
	for k, v := range vars {
		dst[k] = v
	}
}

// BuildClaudeSourceSettings merges Persona's generated Claude settings with the
// effective launcher environment layers, injecting X-Persona-* attribution
// headers into ANTHROPIC_CUSTOM_HEADERS only when ANTHROPIC_BASE_URL is allowed
// by modelhttp.SourceAllowed. It returns applied == false when the destination
// is not allowlisted.
func BuildClaudeSourceSettings(
	bundleJSON []byte,
	guest bool,
	layers []map[string]string,
	shell map[string]string,
	adminCount int,
	source modelhttp.Source,
) (raw []byte, applied bool, err error) {
	var bundle claudeSettingsBundle
	if err := json.Unmarshal(bundleJSON, &bundle); err != nil {
		return nil, false, errors.New("cannot decode generated model-source settings")
	}
	merged := make(map[string]json.RawMessage, len(bundle.Merged)+1)
	for k, v := range bundle.Merged {
		merged[k] = v
	}
	env := map[string]json.RawMessage{}
	if guest {
		decodeEnvRaw(bundle.Mine, env)
	} else {
		decodeEnvRaw(bundle.Own, env)
		decodeEnvRaw(bundle.Mine, env)
	}
	ours := map[string]string{}
	for key, value := range env {
		var text string
		if json.Unmarshal(value, &text) == nil {
			ours[key] = text
		}
	}
	ordered := make([]map[string]string, 0, len(layers)+1)
	ordered = append(ordered, layers[:adminCount]...)
	ordered = append(ordered, ours)
	ordered = append(ordered, layers[adminCount:]...)
	get := func(key string) string {
		for _, layer := range ordered {
			if value, ok := layer[key]; ok {
				return value
			}
		}
		return shell[key]
	}
	base, headers := get("ANTHROPIC_BASE_URL"), get("ANTHROPIC_CUSTOM_HEADERS")
	if !modelhttp.SourceAllowed(base) {
		return nil, false, nil
	}
	headersJSON, err := json.Marshal(source.MergeClaudeForURL(headers, base))
	if err != nil {
		return nil, false, errors.New("cannot encode generated model-source settings")
	}
	baseJSON, err := json.Marshal(base)
	if err != nil {
		return nil, false, errors.New("cannot encode generated model-source settings")
	}
	env["ANTHROPIC_CUSTOM_HEADERS"] = headersJSON
	env["ANTHROPIC_BASE_URL"] = baseJSON
	envJSON, err := json.Marshal(env)
	if err != nil {
		return nil, false, errors.New("cannot encode generated model-source settings")
	}
	merged["env"] = envJSON
	raw, err = json.Marshal(merged)
	if err != nil {
		return nil, false, errors.New("cannot encode generated model-source settings")
	}
	return raw, true, nil
}
