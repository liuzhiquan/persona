package kbtools

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/nwverse/persona/server/internal/assistant/knowledge"
	"github.com/nwverse/persona/server/internal/kb"
)

// ScopedReadToolNames are the only knowledge-base tools exposed to a scoped group guest.
var ScopedReadToolNames = []string{"kb_search", "kb_list", "kb_get"}

// IsScopedReadTool reports whether name is one of the read-only KB tools allowed under a guest scope.
func IsScopedReadTool(name string) bool {
	return name == "kb_search" || name == "kb_list" || name == "kb_get"
}

// AllowsKind reports whether kind is in the group-guest type allowlist (projects, topics, docs).
func AllowsKind(kind string) bool {
	return kind == kb.KindProject || kind == kb.KindTopic || kind == kb.KindDoc
}

// Scope restricts read-only kb_search, kb_list and kb_get calls to a server-resolved subset of
// projects, topics and non-sensitive docs. The zero Scope is fail-closed and allows nothing.
type Scope struct {
	projects map[string]struct{}
	topics   map[string]struct{}
	tags     map[string]struct{}
}

// NewScope builds a normalized Scope from owner-selected project slugs, topic slugs and tags.
// Empty values and path-traversal tokens are discarded so the scope stays fail-closed.
func NewScope(projects, topics, tags []string) Scope {
	return Scope{
		projects: scopeSet(projects),
		topics:   scopeSet(topics),
		tags:     scopeSet(tags),
	}
}

func scopeSet(items []string) map[string]struct{} {
	if len(items) == 0 {
		return nil
	}
	var out map[string]struct{}
	for _, raw := range items {
		s := strings.TrimSpace(raw)
		if s == "" || strings.Contains(s, "..") || strings.ContainsAny(s, "/\\\x00") {
			continue
		}
		if out == nil {
			out = make(map[string]struct{}, len(items))
		}
		out[s] = struct{}{}
	}
	return out
}

type scopeKey struct{}

// WithScope attaches s to ctx. Even an empty/inactive Scope marks ctx as scoped so calls fail closed.
func WithScope(ctx context.Context, s Scope) context.Context {
	cp := s
	return context.WithValue(ctx, scopeKey{}, &cp)
}

// ScopeOf returns the Scope attached to ctx and whether ctx is running under a scoped KB policy.
func ScopeOf(ctx context.Context) (Scope, bool) {
	if s, ok := ctx.Value(scopeKey{}).(*Scope); ok && s != nil {
		return *s, true
	}
	return Scope{}, false
}

// Active reports whether s permits at least one project, topic or tag.
func (s Scope) Active() bool {
	return len(s.projects) > 0 || len(s.topics) > 0 || len(s.tags) > 0
}

func (s Scope) hasProject(slug string) bool {
	_, ok := s.projects[slug]
	return ok
}

func (s Scope) hasTopic(slug string) bool {
	_, ok := s.topics[slug]
	return ok
}

func (s Scope) hasAnyProject(slugs []string) bool {
	for _, slug := range slugs {
		if _, ok := s.projects[slug]; ok {
			return true
		}
	}
	return false
}

func (s Scope) hasAnyTag(tags []string) bool {
	for _, tag := range tags {
		if _, ok := s.tags[tag]; ok {
			return true
		}
	}
	return false
}

// Allows reports whether entity kind/id is readable under s.
// Chats, meetings, events, recordings, people, moments and sensitive entities always return false.
func (s Scope) Allows(e *kb.Engine, kind, id string) bool {
	if !s.Active() || e == nil || e.Store == nil || id == "" {
		return false
	}
	if strings.Contains(id, "..") || strings.ContainsAny(id, "/\\\x00") {
		return false
	}
	switch kind {
	case kb.KindProject:
		p, ok := e.Store.Project(id)
		if !ok || p == nil || !p.Live() {
			return false
		}
		if sens, cat, exists := e.EntitySensitivity(kb.KindProject, p.Slug); exists && knowledge.DocSensitive(sens, cat) {
			return false
		}
		return s.hasProject(p.Slug) || s.hasAnyTag(p.Tags)
	case kb.KindTopic:
		t, ok := e.Store.Topic(id)
		if !ok || t == nil {
			return false
		}
		if sens, cat, exists := e.EntitySensitivity(kb.KindTopic, t.Slug); exists && knowledge.DocSensitive(sens, cat) {
			return false
		}
		// Never expand by t.Projects: multi-project topics could leak across project boundaries.
		return s.hasTopic(t.Slug) || s.hasAnyTag(t.Tags)
	case kb.KindDoc:
		it, ok := e.Store.Item(kb.KindDoc, id)
		if !ok || it == nil || strings.TrimSpace(it.Title) == "" {
			return false
		}
		if sens, cat, exists := e.EntitySensitivity(kb.KindDoc, it.ID); exists && knowledge.DocSensitive(sens, cat) {
			return false
		}
		return s.hasAnyProject(it.Projects) || s.hasAnyTag(it.Tags)
	default:
		return false
	}
}

// SkipPath returns a strict allowlist skip predicate for kb_search: only projects/<slug>/{meta.json,summary.md,log.md},
// topics/<slug>/{meta.json,summary.md}, and docs/<id>.json that pass s.Allows are searched.
// Absolute paths (extra_dirs), moments, README.md, agent-notes.md, memory.jsonl, bare docs/*.md,
// and all excluded entity kinds are always skipped.
func (s Scope) SkipPath(e *kb.Engine) func(rel string) bool {
	return func(rel string) bool {
		if !s.Active() || rel == "" {
			return true
		}
		if strings.HasPrefix(rel, "/") || filepath.IsAbs(rel) || strings.Contains(rel, "..") || strings.ContainsAny(rel, "\\\x00") {
			return true
		}
		parts := strings.Split(rel, "/")
		switch len(parts) {
		case 2:
			if parts[0] != kb.KindDoc {
				return true
			}
			id, ok := strings.CutSuffix(parts[1], ".json")
			if !ok || id == "" {
				return true
			}
			return !s.Allows(e, kb.KindDoc, id)
		case 3:
			switch parts[0] {
			case kb.KindProject:
				if parts[2] != "meta.json" && parts[2] != "summary.md" && parts[2] != "log.md" {
					return true
				}
				return !s.Allows(e, kb.KindProject, parts[1])
			case kb.KindTopic:
				if parts[2] != "meta.json" && parts[2] != "summary.md" {
					return true
				}
				return !s.Allows(e, kb.KindTopic, parts[1])
			default:
				return true
			}
		default:
			return true
		}
	}
}

func hasUnsafePathRef(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~") || strings.HasPrefix(s, "\\") ||
		strings.Contains(s, "..") || strings.ContainsAny(s, "\\\x00") {
		return true
	}
	if len(s) >= 2 && ((s[0] >= 'a' && s[0] <= 'z') || (s[0] >= 'A' && s[0] <= 'Z')) && s[1] == ':' {
		return true
	}
	return false
}
