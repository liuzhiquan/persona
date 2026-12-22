package overviewoutline

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/prompts"
)

// Add stores a node the owner added by hand ("+ Add to outline"). It is user_added and user_locked, so automatic
// summarization never changes or clears it. With GroupTitle and no ParentID it finds (or makes) the direction's
// top-level group of that title.
func Add(ctx context.Context, st Store, in assistantwire.OutlineNodeAdd, now time.Time, zone *time.Location) (assistantwire.OutlineNode, error) {
	if st == nil {
		return assistantwire.OutlineNode{}, ErrStoreUnavailable
	}
	direction := strings.TrimSpace(string(in.DirectionID))
	title, err := cleanTitle(in.Title)
	if err != nil {
		return assistantwire.OutlineNode{}, err
	}
	summary, err := cleanSummary(in.Summary)
	if err != nil {
		return assistantwire.OutlineNode{}, err
	}
	kind := orDefault(in.Kind, assistantwire.OutlineKindQuestion)
	source := orDefault(in.SourceKind, assistantwire.OutlineSourceChat)
	status := orDefault(in.Status, assistantwire.OutlineStatusConcluded)
	if !kind.Valid() || !source.Valid() || !status.Valid() {
		return assistantwire.OutlineNode{}, invalidf("unknown kind, source_kind or status")
	}
	refs := [3]string{}
	for i, f := range []struct{ name, value string }{{"source_conversation_id", string(in.SourceConversationID)},
		{"source_message_anchor", in.SourceMessageAnchor}, {"source_todo_id", string(in.SourceTodoID)}} {
		if refs[i], err = cleanRef(f.name, f.value); err != nil {
			return assistantwire.OutlineNode{}, err
		}
	}
	rows, err := st.ListOutlineNodes(ctx, &direction)
	if err != nil {
		return assistantwire.OutlineNode{}, err
	}
	at := now.UTC()
	day := dateIn(now, zone)
	parent := strings.TrimSpace(string(in.ParentID))
	if parent == "" && strings.TrimSpace(in.GroupTitle) != "" {
		group, err := cleanTitle(in.GroupTitle)
		if err != nil {
			return assistantwire.OutlineNode{}, err
		}
		for _, r := range rows {
			if r.Kind == string(assistantwire.OutlineKindGroup) && r.ParentID == "" && r.ClearedAt == nil && strings.EqualFold(r.Title, group) {
				parent = r.ID
				break
			}
		}
		if parent == "" {
			g := db.OutlineNodeRow{ID: newNodeID(), DirectionID: direction, SortOrder: nextSortOrder(rows, direction, ""),
				ActivityDate: day, Kind: string(assistantwire.OutlineKindGroup), SourceKind: string(source), Title: group,
				Status: string(assistantwire.OutlineStatusInProgress), Revision: 1, UserAdded: true, UserLocked: true, UpdatedAt: at}
			if err := st.InsertOutlineNode(ctx, g); err != nil {
				return assistantwire.OutlineNode{}, err
			}
			rows = append(rows, g)
			parent = g.ID
		}
	}
	// Every new node, a group or subgroup as much as an item, goes under a group or subgroup of its own direction:
	// a node under an item would never be drawn, since the tree read stops at items.
	if parent != "" {
		if p, ok := find(rows, parent); !ok {
			return assistantwire.OutlineNode{}, db.ErrOutlineNodeNotFound
		} else if isLeaf(p.Kind) {
			return assistantwire.OutlineNode{}, invalidf("a node goes under a group or subgroup")
		}
	}
	r := db.OutlineNodeRow{ID: newNodeID(), DirectionID: direction, ParentID: parent, SortOrder: nextSortOrder(rows, direction, parent),
		ActivityDate: day, Kind: string(kind), SourceKind: string(source), Title: title, Summary: summary, Status: string(status),
		SourceConversationID: refs[0], SourceMessageAnchor: refs[1], SourceTodoID: refs[2], Revision: 1,
		UserAdded: true, UserLocked: true, UpdatedAt: at}
	if err := st.InsertOutlineNode(ctx, r); err != nil {
		return assistantwire.OutlineNode{}, err
	}
	r.CreatedAt = at
	return toWire(r), nil
}

// orDefault is v trimmed, or def when v is empty.
func orDefault[T ~string](v, def T) T {
	if s := strings.TrimSpace(string(v)); s != "" {
		return T(s)
	}
	return def
}

func find(rows []db.OutlineNodeRow, id string) (db.OutlineNodeRow, bool) {
	for _, r := range rows {
		if r.ID == id {
			return r, true
		}
	}
	return db.OutlineNodeRow{}, false
}

// Edit renames, re-summarizes, moves or reorders a node of any level. Every edit locks the node, so the owner's
// structure and wording win over later automatic summaries.
func Edit(ctx context.Context, st Store, id string, in assistantwire.OutlineNodeEdit, now time.Time) (assistantwire.OutlineNode, error) {
	if st == nil {
		return assistantwire.OutlineNode{}, ErrStoreUnavailable
	}
	var title, summary string
	var err error
	if in.Title != nil {
		if title, err = cleanTitle(*in.Title); err != nil {
			return assistantwire.OutlineNode{}, err
		}
	}
	if in.Summary != nil {
		if summary, err = cleanSummary(*in.Summary); err != nil {
			return assistantwire.OutlineNode{}, err
		}
	}
	if in.Status != nil && !in.Status.Valid() {
		return assistantwire.OutlineNode{}, invalidf("unknown status")
	}
	if in.Kind != nil && !in.Kind.Valid() {
		return assistantwire.OutlineNode{}, invalidf("unknown kind")
	}
	newParent := ""
	if in.ParentID != nil {
		newParent = strings.TrimSpace(string(*in.ParentID))
	}
	if in.ParentID != nil && newParent == id {
		return assistantwire.OutlineNode{}, invalidf("a node cannot be its own parent")
	}
	var parentKind string
	if newParent != "" {
		p, err := st.GetOutlineNode(ctx, newParent)
		if err != nil {
			return assistantwire.OutlineNode{}, err
		}
		parentKind = p.Kind
	}
	out, err := st.EditOutlineNode(ctx, id, func(r *db.OutlineNodeRow) error {
		if in.Title != nil {
			r.Title = title
		}
		if in.Summary != nil {
			r.Summary = summary
		}
		if in.Status != nil {
			r.Status = string(*in.Status)
		}
		if in.Kind != nil {
			if isLeaf(r.Kind) != in.Kind.Leaf() {
				return invalidf("an item and a group cannot change into each other")
			}
			r.Kind = string(*in.Kind)
		}
		switch {
		case in.MoveToRoot:
			r.ParentID = ""
		case newParent != "":
			if isLeaf(parentKind) {
				return invalidf("the new parent must be a group or subgroup")
			}
			r.ParentID = newParent
		}
		if in.SortOrder != nil {
			r.SortOrder = *in.SortOrder
		}
		r.UserLocked = true
		r.UpdatedAt = now.UTC()
		return nil
	})
	if err != nil {
		return assistantwire.OutlineNode{}, err
	}
	return toWire(out), nil
}

// Ack marks an item read at its current revision (✓ → ✓✓); Unack takes that back.
func Ack(ctx context.Context, st Store, id string, ack bool, now time.Time) (assistantwire.OutlineNode, error) {
	if st == nil {
		return assistantwire.OutlineNode{}, ErrStoreUnavailable
	}
	out, err := st.EditOutlineNode(ctx, id, func(r *db.OutlineNodeRow) error {
		if !isLeaf(r.Kind) {
			return invalidf("only items are acknowledged")
		}
		if ack {
			at := now.UTC()
			r.AckedAt, r.AckedRevision = &at, r.Revision
		} else {
			r.AckedAt, r.AckedRevision = nil, 0
		}
		r.UpdatedAt = now.UTC()
		return nil
	})
	if err != nil {
		return assistantwire.OutlineNode{}, err
	}
	return toWire(out), nil
}

// SetCleared clears a node and its subtree (clear = true) or restores them (the undo of a clear).
func SetCleared(ctx context.Context, st Store, id string, clear bool, now time.Time) (int64, error) {
	if st == nil {
		return 0, ErrStoreUnavailable
	}
	var at *time.Time
	if clear {
		t := now.UTC()
		at = &t
	}
	return st.SetOutlineSubtreeCleared(ctx, id, at, now.UTC())
}

// ClearRead moves every read item of one direction, or of all directions, to the cleared view.
func ClearRead(ctx context.Context, st Store, direction *string, now time.Time) (int64, error) {
	if st == nil {
		return 0, ErrStoreUnavailable
	}
	return st.ClearReadOutlineNodes(ctx, direction, now.UTC())
}

// Ingest merges one direction's extractor output. New candidates are filed under their group and subgroup, found by
// stable key or else by current title under the same parent, so a group the owner renamed still receives its items
// whether the candidate names it by its old or its new title; a changed conclusion raises the revision, which
// makes a read item unread again and brings a cleared one back. A node the owner added or edited is never touched:
// the skip is decided here and enforced again by the store's guarded update.
func Ingest(ctx context.Context, st Store, in assistantwire.OutlineIngest, now time.Time, zone *time.Location) (assistantwire.OutlineIngestResult, error) {
	var res assistantwire.OutlineIngestResult
	if st == nil {
		return res, ErrStoreUnavailable
	}
	direction := strings.TrimSpace(string(in.DirectionID))
	if len(in.Candidates) > 200 {
		return res, invalidf("at most 200 candidates per ingest")
	}
	rows, err := st.ListOutlineNodes(ctx, &direction)
	if err != nil {
		return res, err
	}
	at := now.UTC()
	today := dateIn(now, zone)
	byKey := map[string]db.OutlineNodeRow{}
	for _, r := range rows {
		if r.SourceKey != "" {
			byKey[r.SourceKey] = r
		}
	}
	ensureGroup := func(key, parent string, kind assistantwire.OutlineNodeKind, title string, source assistantwire.OutlineSourceKind) (string, error) {
		if g, ok := byKey[key]; ok {
			return g.ID, nil
		}
		// The key is derived from the title the extractor returns, and the extractor only sees current titles: after the
		// owner renames a group or subgroup, the next candidate names it by its new title. Such a candidate files under
		// the existing node of that title and parent rather than a duplicate.
		if g, ok := liveGroupByTitle(rows, kind, parent, title); ok {
			byKey[key] = g
			return g.ID, nil
		}
		g := db.OutlineNodeRow{ID: newNodeID(), DirectionID: direction, ParentID: parent, SortOrder: nextSortOrder(rows, direction, parent),
			ActivityDate: today, Kind: string(kind), SourceKind: string(source), Title: title, Status: string(assistantwire.OutlineStatusInProgress),
			SourceKey: key, Revision: 1, UpdatedAt: at}
		if err := st.InsertOutlineNode(ctx, g); err != nil {
			return "", err
		}
		rows = append(rows, g)
		byKey[key] = g
		return g.ID, nil
	}
	for i, c := range in.Candidates {
		key := strings.TrimSpace(c.SourceKey)
		if key == "" || utf8.RuneCountInString(key) > 200 {
			return res, invalidf("candidates[%d]: source_key is required (at most 200 characters)", i)
		}
		title, err := cleanTitle(c.Title)
		if err != nil {
			return res, invalidf("candidates[%d]: %v", i, err)
		}
		summary, err := cleanSummary(c.Summary)
		if err != nil {
			return res, invalidf("candidates[%d]: %v", i, err)
		}
		kind := orDefault(c.Kind, assistantwire.OutlineKindQuestion)
		source := orDefault(c.SourceKind, assistantwire.OutlineSourceChat)
		if kind == assistantwire.OutlineKindTaskRef && strings.TrimSpace(string(c.SourceKind)) == "" {
			source = assistantwire.OutlineSourceTask
		}
		if !kind.Leaf() || !source.Valid() || !c.Status.Valid() {
			return res, invalidf("candidates[%d]: unknown kind, source_kind or status", i)
		}
		day := today
		if s := strings.TrimSpace(c.ActivityDate); s != "" {
			d, err := time.Parse(time.DateOnly, s)
			if err != nil {
				return res, invalidf("candidates[%d]: activity_date must be YYYY-MM-DD", i)
			}
			day = d
		}
		itemKey := "item:" + key
		cur, found := byKey[itemKey]
		if !found {
			parent := ""
			if g, err := cleanTitle(c.Group); err == nil {
				if parent, err = ensureGroup("group:"+strings.ToLower(g), "", assistantwire.OutlineKindGroup, g, source); err != nil {
					return res, err
				}
				if sub, err := cleanTitle(c.Subgroup); err == nil {
					if parent, err = ensureGroup("subgroup:"+strings.ToLower(g)+"/"+strings.ToLower(sub), parent, assistantwire.OutlineKindSubgroup, sub, source); err != nil {
						return res, err
					}
				}
			}
			r := db.OutlineNodeRow{ID: newNodeID(), DirectionID: direction, ParentID: parent, SortOrder: nextSortOrder(rows, direction, parent),
				ActivityDate: day, Kind: string(kind), SourceKind: string(source), Title: title, Summary: summary, Status: string(c.Status),
				SourceConversationID: strings.TrimSpace(string(c.SourceConversationID)), SourceMessageAnchor: strings.TrimSpace(c.SourceMessageAnchor),
				SourceTodoID: strings.TrimSpace(string(c.SourceTodoID)), SourceKey: itemKey, Revision: 1, UpdatedAt: at}
			if err := st.InsertOutlineNode(ctx, r); err != nil {
				return res, err
			}
			rows = append(rows, r)
			byKey[itemKey] = r
			res.Created++
			continue
		}
		if cur.UserAdded || cur.UserLocked {
			res.Protected++
			continue
		}
		if cur.Title == title && cur.Summary == summary && cur.Status == string(c.Status) {
			res.Unchanged++
			continue
		}
		next := cur
		next.Title, next.Summary, next.Status, next.UpdatedAt = title, summary, string(c.Status), at
		next.SourceConversationID = strings.TrimSpace(string(c.SourceConversationID))
		next.SourceMessageAnchor = strings.TrimSpace(c.SourceMessageAnchor)
		next.SourceTodoID = strings.TrimSpace(string(c.SourceTodoID))
		// The title is the conclusion itself (the prompt leads with it), so a new title alone is a new conclusion too.
		substantive := cur.Title != title || cur.Status != string(c.Status) || cur.Summary != summary
		if substantive {
			next.Revision = cur.Revision + 1
			next.ActivityDate = day
			next.ClearedAt = nil
		}
		if err := st.UpdateOutlineNodeAuto(ctx, next); errors.Is(err, db.ErrOutlineNodeProtected) {
			res.Protected++
			continue
		} else if err != nil {
			return res, err
		}
		byKey[itemKey] = next
		if substantive && (read(cur) || cur.ClearedAt != nil) {
			res.Reopened++
		} else {
			res.Updated++
		}
	}
	return res, nil
}

// liveGroupByTitle finds a direction's uncleared group or subgroup of kind under parent whose title matches title,
// ignoring case and runs of white space.
func liveGroupByTitle(rows []db.OutlineNodeRow, kind assistantwire.OutlineNodeKind, parent, title string) (db.OutlineNodeRow, bool) {
	want := strings.Join(strings.Fields(title), " ")
	for _, r := range rows {
		if r.Kind == string(kind) && r.ParentID == parent && r.ClearedAt == nil && strings.EqualFold(strings.Join(strings.Fields(r.Title), " "), want) {
			return r, true
		}
	}
	return db.OutlineNodeRow{}, false
}

// PromptConfig answers a scope's effective prompt configuration: its own row, else the global row (for a direction),
// else the built-in default. EffectivePrompt is the full rendered prompt the extractor uses: a direction with rules
// of its own keeps the global rules too, followed by its own, which win where they conflict.
func PromptConfig(ctx context.Context, st Store, scope, language, directionLabel string) (assistantwire.OutlinePromptConfig, error) {
	if st == nil {
		return assistantwire.OutlinePromptConfig{}, ErrStoreUnavailable
	}
	scope = normalizeScope(scope)
	out := assistantwire.OutlinePromptConfig{Scope: scope, RequireExplicitSubject: true}
	own, found, err := st.GetOutlinePromptConfig(ctx, scope)
	if err != nil {
		return out, err
	}
	var global db.OutlinePromptConfigRow
	globalFound := false
	if scope != assistantwire.OutlinePromptScopeGlobal {
		if global, globalFound, err = st.GetOutlinePromptConfig(ctx, assistantwire.OutlinePromptScopeGlobal); err != nil {
			return out, err
		}
	}
	shared := ""
	switch {
	case found:
		out.UpdatedAt = own.UpdatedAt
		out.CustomInstructions, out.RequireExplicitSubject = own.CustomInstructions, own.RequireExplicitSubject
		if globalFound {
			shared = global.CustomInstructions
		}
	case globalFound:
		out.Inherited, out.InheritedFrom = true, assistantwire.OutlinePromptScopeGlobal
		out.CustomInstructions, out.RequireExplicitSubject = global.CustomInstructions, global.RequireExplicitSubject
	default:
		out.Inherited, out.InheritedFrom = true, "default"
	}
	direction := ""
	if scope != assistantwire.OutlinePromptScopeGlobal {
		direction = directionLabel
	}
	out.EffectivePrompt = prompts.RenderOverviewOutlineExtract(prompts.OverviewOutlineExtract{Language: language, Direction: direction,
		GlobalInstructions: shared, CustomInstructions: out.CustomInstructions, RequireExplicitSubject: out.RequireExplicitSubject})
	return out, nil
}

// PutPromptConfig saves a scope's own configuration.
func PutPromptConfig(ctx context.Context, st Store, in assistantwire.OutlinePromptConfig, now time.Time) error {
	if st == nil {
		return ErrStoreUnavailable
	}
	text := strings.TrimSpace(in.CustomInstructions)
	if utf8.RuneCountInString(text) > maxPromptRunes {
		return invalidf("custom_instructions is longer than %d characters", maxPromptRunes)
	}
	return st.PutOutlinePromptConfig(ctx, db.OutlinePromptConfigRow{Scope: normalizeScope(in.Scope), CustomInstructions: text,
		RequireExplicitSubject: in.RequireExplicitSubject, UpdatedAt: now.UTC()})
}

// ResetPromptConfig drops a scope's own configuration so it inherits again.
func ResetPromptConfig(ctx context.Context, st Store, scope string) error {
	if st == nil {
		return ErrStoreUnavailable
	}
	return st.DeleteOutlinePromptConfig(ctx, normalizeScope(scope))
}

func normalizeScope(scope string) string {
	if scope = strings.TrimSpace(scope); scope == "" {
		return assistantwire.OutlinePromptScopeGlobal
	}
	return scope
}
