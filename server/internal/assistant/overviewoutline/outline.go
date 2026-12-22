package overviewoutline

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/wireids"
)

// Store is the outline's persistence; *db.DB implements it.
type Store interface {
	ListOutlineNodes(ctx context.Context, direction *string) ([]db.OutlineNodeRow, error)
	GetOutlineNode(ctx context.Context, id string) (db.OutlineNodeRow, error)
	GetOutlineNodeBySourceKey(ctx context.Context, direction, key string) (db.OutlineNodeRow, bool, error)
	InsertOutlineNode(ctx context.Context, r db.OutlineNodeRow) error
	EditOutlineNode(ctx context.Context, id string, edit func(*db.OutlineNodeRow) error) (db.OutlineNodeRow, error)
	UpdateOutlineNodeAuto(ctx context.Context, r db.OutlineNodeRow) error
	SetOutlineSubtreeCleared(ctx context.Context, id string, at *time.Time, now time.Time) (int64, error)
	ClearReadOutlineNodes(ctx context.Context, direction *string, now time.Time) (int64, error)
	GetOutlinePromptConfig(ctx context.Context, scope string) (db.OutlinePromptConfigRow, bool, error)
	PutOutlinePromptConfig(ctx context.Context, r db.OutlinePromptConfigRow) error
	DeleteOutlinePromptConfig(ctx context.Context, scope string) error
}

var (
	// ErrInvalid is a request the outline refuses (unknown vocabulary, empty title, too long, wrong level).
	ErrInvalid = errors.New("invalid outline request")
	// ErrStoreUnavailable: the manager has no database store.
	ErrStoreUnavailable = errors.New("outline storage unavailable")
)

const (
	maxTitleRunes   = 300
	maxSummaryRunes = 2000
	maxPromptRunes  = 8000
	maxAnchorBytes  = 512
)

func newNodeID() string {
	var b [10]byte
	_, _ = rand.Read(b[:])
	return "ool_" + hex.EncodeToString(b[:])
}

func invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

func isLeaf(kind string) bool {
	return kind == assistantwire.OutlineKindQuestion || kind == assistantwire.OutlineKindTaskRef
}

func validKind(kind string) bool {
	switch kind {
	case assistantwire.OutlineKindGroup, assistantwire.OutlineKindSubgroup, assistantwire.OutlineKindQuestion, assistantwire.OutlineKindTaskRef:
		return true
	}
	return false
}

func validSourceKind(kind string) bool {
	return kind == assistantwire.OutlineSourceTask || kind == assistantwire.OutlineSourceChat
}

func validStatus(status string) bool {
	switch status {
	case assistantwire.OutlineStatusConcluded, assistantwire.OutlineStatusInProgress, assistantwire.OutlineStatusBlocked,
		assistantwire.OutlineStatusInterrupt:
		return true
	}
	return false
}

// cleanTitle trims and bounds a title; an empty or overlong title is invalid.
func cleanTitle(s string) (string, error) {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return "", invalidf("title is required")
	}
	if utf8.RuneCountInString(s) > maxTitleRunes {
		return "", invalidf("title is longer than %d characters", maxTitleRunes)
	}
	return s, nil
}

func cleanSummary(s string) (string, error) {
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) > maxSummaryRunes {
		return "", invalidf("summary is longer than %d characters", maxSummaryRunes)
	}
	return s, nil
}

func cleanRef(name, s string) (string, error) {
	s = strings.TrimSpace(s)
	if len(s) > maxAnchorBytes {
		return "", invalidf("%s is longer than %d bytes", name, maxAnchorBytes)
	}
	return s, nil
}

// read reports whether the owner acknowledged the node at its current revision. A later substantive conclusion
// raises the revision and makes it unread again.
func read(r db.OutlineNodeRow) bool { return r.AckedAt != nil && r.AckedRevision >= r.Revision }

// inView is the five tabs' leaf rule.
func inView(view string, r db.OutlineNodeRow) bool {
	cleared := r.ClearedAt != nil
	switch view {
	case assistantwire.OutlineViewCleared:
		return cleared
	case assistantwire.OutlineViewUnread:
		return !cleared && r.Status == assistantwire.OutlineStatusConcluded && !read(r)
	case assistantwire.OutlineViewRead:
		return !cleared && read(r)
	case assistantwire.OutlineViewActiveBlocked:
		return !cleared && r.Status != assistantwire.OutlineStatusConcluded
	default:
		return !cleared
	}
}

// NormalizeView maps an unknown or empty view to all.
func NormalizeView(v string) string {
	switch v {
	case assistantwire.OutlineViewUnread, assistantwire.OutlineViewRead, assistantwire.OutlineViewActiveBlocked, assistantwire.OutlineViewCleared:
		return v
	}
	return assistantwire.OutlineViewAll
}

// NormalizeGroupBy defaults to by-direction for the Overview and to the daily feed for one direction.
func NormalizeGroupBy(v string, oneDirection bool) string {
	switch v {
	case assistantwire.OutlineGroupByDirection, assistantwire.OutlineGroupByDay:
		return v
	}
	if oneDirection {
		return assistantwire.OutlineGroupByDay
	}
	return assistantwire.OutlineGroupByDirection
}

func toWire(r db.OutlineNodeRow) assistantwire.OutlineNode {
	n := assistantwire.OutlineNode{
		ID: assistantwire.OutlineNodeID(r.ID), DirectionID: wireids.ConversationID(r.DirectionID), ParentID: assistantwire.OutlineNodeID(r.ParentID), SortOrder: r.SortOrder,
		ActivityDate: r.ActivityDate.Format(time.DateOnly), Kind: r.Kind, SourceKind: r.SourceKind, Title: r.Title,
		Summary: r.Summary, Status: r.Status, SourceConversationID: wireids.ConversationID(r.SourceConversationID),
		SourceMessageAnchor: r.SourceMessageAnchor, SourceTodoID: wireids.TodoID(r.SourceTodoID), Revision: r.Revision,
		ClearedAt: r.ClearedAt, UserAdded: r.UserAdded, UserLocked: r.UserLocked, UpdatedAt: r.UpdatedAt,
	}
	if isLeaf(r.Kind) {
		n.Read = read(r)
		n.AckedAt = r.AckedAt
	}
	return n
}

// dayBucket places a date relative to today in the caller's zone.
func dayBucket(date time.Time, today time.Time) string {
	d := date.Format(time.DateOnly)
	switch d {
	case today.Format(time.DateOnly):
		return assistantwire.OutlineDayToday
	case today.AddDate(0, 0, -1).Format(time.DateOnly):
		return assistantwire.OutlineDayYesterday
	}
	return assistantwire.OutlineDayEarlier
}

// query is one read of the outline.
type query struct {
	Direction *string
	GroupBy   string
	View      string
	Now       time.Time
	Zone      *time.Location
	Label     func(direction string) string
}

// build turns stored rows into the answer: sections (directions or day buckets), each a tree in sort order. A leaf
// shows when it matches the view; a group or subgroup shows when it holds a shown leaf, and in the all and cleared
// views also when it is empty and itself in that view, so a new empty group the owner made stays visible.
func build(rows []db.OutlineNodeRow, q query) assistantwire.OutlineAnswer {
	zone := q.Zone
	if zone == nil {
		zone = time.UTC
	}
	today := q.Now.In(zone)
	view := NormalizeView(q.View)
	groupBy := NormalizeGroupBy(q.GroupBy, q.Direction != nil)
	ans := assistantwire.OutlineAnswer{GroupBy: groupBy, View: view, Today: today.Format(time.DateOnly), Sections: []assistantwire.OutlineSection{}}
	if q.Direction != nil {
		ans.DirectionID = wireids.ConversationID(*q.Direction)
	}
	byID := make(map[string]db.OutlineNodeRow, len(rows))
	children := map[string][]string{}
	var roots []string
	for _, r := range rows {
		byID[r.ID] = r
	}
	for _, r := range rows {
		if _, ok := byID[r.ParentID]; r.ParentID != "" && ok {
			children[r.ParentID] = append(children[r.ParentID], r.ID)
		} else {
			roots = append(roots, r.ID)
		}
	}
	for _, r := range rows {
		if !isLeaf(r.Kind) {
			continue
		}
		ans.Counts.Cleared += btoi(inView(assistantwire.OutlineViewCleared, r))
		ans.Counts.All += btoi(inView(assistantwire.OutlineViewAll, r))
		ans.Counts.Unread += btoi(inView(assistantwire.OutlineViewUnread, r))
		ans.Counts.Read += btoi(inView(assistantwire.OutlineViewRead, r))
		ans.Counts.ActiveBlocked += btoi(inView(assistantwire.OutlineViewActiveBlocked, r))
	}
	// keyOf names the section a leaf falls in.
	keyOf := func(r db.OutlineNodeRow) string {
		if groupBy == assistantwire.OutlineGroupByDay {
			return dayBucket(r.ActivityDate, today)
		}
		return r.DirectionID
	}
	// tree builds the subtree of id restricted to leaves of one section; ok is false when nothing in it shows.
	var tree func(id, key string) (assistantwire.OutlineNode, bool)
	tree = func(id, key string) (assistantwire.OutlineNode, bool) {
		r := byID[id]
		n := toWire(r)
		if isLeaf(r.Kind) {
			return n, inView(view, r) && keyOf(r) == key
		}
		for _, c := range children[id] {
			if cn, ok := tree(c, key); ok {
				n.Children = append(n.Children, cn)
			}
		}
		if len(n.Children) > 0 {
			return n, true
		}
		empty := len(children[id]) == 0
		keep := empty && (view == assistantwire.OutlineViewAll || view == assistantwire.OutlineViewCleared) && inView(view, r)
		// An empty group belongs to its direction's section, or to the day it was made in.
		groupKey := r.DirectionID
		if groupBy == assistantwire.OutlineGroupByDay {
			groupKey = dayBucket(r.ActivityDate, today)
		}
		return n, keep && groupKey == key
	}
	var keys []string
	if groupBy == assistantwire.OutlineGroupByDay {
		keys = []string{assistantwire.OutlineDayToday, assistantwire.OutlineDayYesterday, assistantwire.OutlineDayEarlier}
	} else {
		seen := map[string]bool{}
		for _, r := range rows {
			if !seen[r.DirectionID] {
				seen[r.DirectionID] = true
				keys = append(keys, r.DirectionID)
			}
		}
		if q.Direction != nil && !seen[*q.Direction] {
			keys = append(keys, *q.Direction)
		}
		slices.Sort(keys)
	}
	for _, key := range keys {
		sec := assistantwire.OutlineSection{Key: key, Nodes: []assistantwire.OutlineNode{}}
		if groupBy == assistantwire.OutlineGroupByDirection && q.Label != nil {
			sec.Label = q.Label(key)
		}
		for _, id := range roots {
			if n, ok := tree(id, key); ok {
				sec.Nodes = append(sec.Nodes, n)
			}
		}
		// The one-direction daily feed always shows its three day blocks; the Overview shows directions with items.
		if len(sec.Nodes) > 0 || groupBy == assistantwire.OutlineGroupByDay || q.Direction != nil {
			ans.Sections = append(ans.Sections, sec)
		}
	}
	return ans
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// nextSortOrder places a new node after its last sibling.
func nextSortOrder(rows []db.OutlineNodeRow, direction, parent string) int64 {
	var max int64 = -1
	for _, r := range rows {
		if r.DirectionID == direction && r.ParentID == parent && r.SortOrder > max {
			max = r.SortOrder
		}
	}
	return max + 1
}

// dateIn is today's calendar date in zone, as a UTC midnight the store keeps as a date.
func dateIn(now time.Time, zone *time.Location) time.Time {
	if zone == nil {
		zone = time.UTC
	}
	y, m, d := now.In(zone).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}
