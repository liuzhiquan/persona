package relayrows

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
)

// conversationFields are the JSON names of the sections keyed by conversation.
var conversationFields = []string{"queue", "hops", "spawned", "spoke", "handed", "fanout", "setup_notified"}

// canonical is raw with sorted keys, so stored jsonb and a fresh marshal compare.
func canonical(raw []byte) []byte {
	if len(raw) == 0 {
		return []byte(empty)
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return raw
	}
	out, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return out
}

type sections = map[string]json.RawMessage

// split takes the per-conversation sections out of doc.
func split(doc []byte) ([]byte, map[string]json.RawMessage, error) {
	var top sections
	if err := json.Unmarshal(doc, &top); err != nil {
		return nil, nil, fmt.Errorf("split relay state: %w", err)
	}
	byConv := map[string]sections{}
	for _, field := range conversationFields {
		var m sections
		if raw, ok := top[field]; ok {
			if err := json.Unmarshal(raw, &m); err != nil {
				return nil, nil, fmt.Errorf("split relay %s: %w", field, err)
			}
			delete(top, field)
		}
		for conv, v := range m {
			if byConv[conv] == nil {
				byConv[conv] = sections{}
			}
			byConv[conv][field] = v
		}
	}
	rows := make(map[string]json.RawMessage, len(byConv))
	for conv, s := range byConv {
		raw, err := json.Marshal(s)
		if err != nil {
			return nil, nil, err
		}
		rows[conv] = raw
	}
	head, err := json.Marshal(top)
	return head, rows, err
}

// join puts the rows back into head. A section still in head was written by a
// build that keeps one document, after the row: it wins, and its queue follows
// the row's queue. legacy reports that head held such a section.
func join(head []byte, rows map[string]json.RawMessage) (doc []byte, legacy bool, err error) {
	top := sections{}
	if len(head) > 0 && string(head) != "null" {
		if err := json.Unmarshal(head, &top); err != nil {
			return nil, false, fmt.Errorf("join relay state: %w", err)
		}
	}
	merged := map[string]sections{}
	for _, field := range conversationFields {
		if raw, ok := top[field]; ok {
			var m sections
			if err := json.Unmarshal(raw, &m); err != nil {
				return nil, false, fmt.Errorf("join relay %s: %w", field, err)
			}
			merged[field], legacy = m, legacy || len(m) > 0
		}
	}
	for conv, raw := range rows {
		var s sections
		if err := json.Unmarshal(raw, &s); err != nil {
			return nil, false, fmt.Errorf("join relay row: %w", err)
		}
		for field, v := range s {
			if !slices.Contains(conversationFields, field) {
				continue
			}
			if merged[field] == nil {
				merged[field] = sections{}
			}
			newer, ok := merged[field][conv]
			switch {
			case !ok:
				merged[field][conv] = v
			case field == "queue":
				if merged[field][conv], err = joinQueue(v, newer); err != nil {
					return nil, false, err
				}
			}
		}
	}
	for field, m := range merged {
		if top[field], err = json.Marshal(m); err != nil {
			return nil, false, err
		}
	}
	doc, err = json.Marshal(top)
	return doc, legacy, err
}

func joinQueue(older, newer json.RawMessage) (json.RawMessage, error) {
	var a, b []json.RawMessage
	if err := json.Unmarshal(older, &a); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(newer, &b); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, m := range b {
		seen[messageKey(m)] = true
	}
	out := slices.DeleteFunc(a, func(m json.RawMessage) bool { return seen[messageKey(m)] })
	return json.Marshal(append(out, b...))
}

func messageKey(raw json.RawMessage) string {
	var m struct {
		OnceID string `json:"once_id"`
	}
	if json.Unmarshal(raw, &m) == nil && m.OnceID != "" {
		return m.OnceID
	}
	return string(canonical(raw))
}

// conversationMaps are the per-conversation maps of the struct state points to.
func conversationMaps(state any) map[string]reflect.Value {
	v := reflect.ValueOf(state).Elem()
	out := map[string]reflect.Value{}
	for i := range v.NumField() {
		name, _, _ := strings.Cut(v.Type().Field(i).Tag.Get("json"), ",")
		if slices.Contains(conversationFields, name) && v.Field(i).Kind() == reflect.Map {
			out[name] = v.Field(i)
		}
	}
	return out
}

// section is one conversation's row as state holds it.
func section(state any, conv string) (json.RawMessage, error) {
	out := map[string]any{}
	for name, m := range conversationMaps(state) {
		if e := m.MapIndex(reflect.ValueOf(conv).Convert(m.Type().Key())); e.IsValid() {
			out[name] = e.Interface()
		}
	}
	return json.Marshal(out)
}

// applySection replaces dst's per-conversation entries for conv with those encoded in raw.
func applySection(dst any, conv string, raw json.RawMessage) error {
	s := sections{}
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &s); err != nil {
			return err
		}
	}
	for name, to := range conversationMaps(dst) {
		key := reflect.ValueOf(conv).Convert(to.Type().Key())
		v, ok := s[name]
		if !ok {
			if !to.IsNil() {
				to.SetMapIndex(key, reflect.Value{})
			}
			continue
		}
		clone := reflect.New(to.Type().Elem())
		if err := json.Unmarshal(v, clone.Interface()); err != nil {
			return err
		}
		if to.IsNil() {
			to.Set(reflect.MakeMap(to.Type()))
		}
		to.SetMapIndex(key, clone.Elem())
	}
	return nil
}

// copyConversation makes dst hold a deep copy of src's entries for conv.
func copyConversation(dst, src any, conv string) error {
	from := conversationMaps(src)
	for name, to := range conversationMaps(dst) {
		m := from[name]
		key := reflect.ValueOf(conv).Convert(to.Type().Key())
		e := m.MapIndex(key)
		if !e.IsValid() {
			if !to.IsNil() {
				to.SetMapIndex(key, reflect.Value{})
			}
			continue
		}
		raw, err := json.Marshal(e.Interface())
		if err != nil {
			return err
		}
		clone := reflect.New(to.Type().Elem())
		if err := json.Unmarshal(raw, clone.Interface()); err != nil {
			return err
		}
		if to.IsNil() {
			to.Set(reflect.MakeMap(to.Type()))
		}
		to.SetMapIndex(key, clone.Elem())
	}
	return nil
}
