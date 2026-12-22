package triage

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/lazyre"
	"github.com/nwverse/persona/server/internal/modapi"
	"github.com/nwverse/persona/server/internal/textfmt"
)

// The owner's directions as the triage reads them (#29256): which direction each session is filed under, and each
// direction's name. A line from a filed session is shown its direction, and offered that direction's open tasks
// besides the most recently updated ones; each task is shown the direction it belongs to. The directions a leader leads
// are offered to every batch for the owner's standing instructions (#29466).
//
// What it reads of the assistant's settings is here so it does not reach back for them: the parts of the root's
// stored JSON it reads, decoded on their own (the root's direction_sessions.go and directions.go keep their own). It
// reads the owner's filings only (the book), not the sessions a direction's leader conversation opened, and a session
// filed under a computer id another one has absorbed since is found by its session id alone.

const (
	// assistantKey is the assistant's own settings (the root's settingsKey), of which the triage reads only the leader
	// conversations (leaders) and the main conversation, which leads none.
	assistantKey = "assistant"
	// originsKey is the assistant conversations' origin book, by session id. Its keys distinguish those conversations
	// from ordinary coding-Agent sessions, whose owner-app messages use the same persona utterance channel.
	originsKey = "assistant.origins"
	// directionSessionsKey is the owner's filings of sessions under directions (the root's direction_sessions.go), by
	// the JSON array of the computer and the session; directionsKey the directions by id (settings.DirectionsKey).
	directionSessionsKey = "assistant.direction_sessions"
	directionsKey        = "assistant.directions"
	// directionOffer is the most of one direction's open tasks a batch offers besides the others: the most recently
	// updated, those already offered not again.
	directionOffer = 20
	// directionNameMax is how much of a direction's name the model is shown, in characters.
	directionNameMax = 80
)

// directionFiling is what the triage reads of one entry of the book: the direction ("" keeps the session on its own)
// and whether the owner took the filing back.
type directionFiling struct {
	Direction string     `json:"direction"`
	RemovedAt *time.Time `json:"removed_at,omitempty"`
}

// directionRecord is what the triage reads of one direction: the name the owner or the secretary gave it, its leader
// conversation's title and name, its project, and whether it ended.
type directionRecord struct {
	Name    string     `json:"name,omitempty"`
	Project string     `json:"project,omitempty"`
	EndedAt *time.Time `json:"ended_at,omitempty"`
	Told    *struct {
		Title string `json:"title"`
		Name  string `json:"name,omitempty"`
	} `json:"told,omitempty"`
}

// directionTitlePrefix is a leader conversation title's "MMDD | kind | ", which a direction's name leaves out (the
// root's titlePrefix).
var directionTitlePrefix = lazyre.New(`^\s*\d{4}\s*\|[^|]*\|\s*`)

// name is how the triage names d: the name it was given, else its leader's, else its leader conversation's title
// without its date and kind, else its project.
func (d directionRecord) name() string {
	var told, title string
	if d.Told != nil {
		told, title = d.Told.Name, strings.TrimSpace(directionTitlePrefix.ReplaceAllString(d.Told.Title, ""))
	}
	for _, n := range []string{d.Name, told, title, d.Project} {
		if n = textfmt.OneLine(n); n != "" {
			return textfmt.Clip(n, directionNameMax)
		}
	}
	return ""
}

// directionBook is which direction each filed session is under, and the directions' names: only directions that have
// not ended and have a name. led are those of them a standing instruction may name (#29466): a leader's, whose id is its
// leader conversation's (assistant.leaders), ordered by name.
// active and leaders keep the name-independent facts: active is every direction that has not ended, and leaders are
// the current leader conversations among them.
type directionBook struct {
	filed     map[[2]string]string // computer, session → direction id
	bySession map[string]string    // session → direction id, when every filing of that session id agrees
	names     map[string]string    // direction id → name
	projects  map[string]string    // direction id → project
	active    map[string]bool      // direction id → not ended, whether or not it has a display name
	leaders   map[string]bool      // direction id → a current, active leader conversation
	led       []string
}

// of is the direction the session is filed under, "" for none.
func (b directionBook) of(machine, session string) string {
	if d, ok := b.filed[[2]string{machine, session}]; ok {
		return d
	}
	return b.bySession[session]
}

// settingReader reads one of the manager's settings (db.DB.Setting).
type settingReader interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
}

// assistantOwn is the part of the assistant settings that names its main and leader conversations.
type assistantOwn struct {
	Leaders []string `json:"leaders"`
	Main    string   `json:"main"`
}

// isAssistantConversation reports whether id is an assistant conversation, using the origin book and, for the main and
// leader conversations, the assistant settings themselves. The persona channel also carries owner-app messages to
// ordinary coding Agents, which have neither record. An unreadable source proves no membership on its own.
func isAssistantConversation(ctx context.Context, st settingReader, id string) bool {
	if st == nil || id == "" {
		return false
	}
	var origins map[string]json.RawMessage
	if _, err := st.Setting(ctx, originsKey, &origins); err == nil {
		if _, ok := origins[id]; ok {
			return true
		}
	}
	var own assistantOwn
	if _, err := st.Setting(ctx, assistantKey, &own); err == nil {
		return id == own.Main || slices.Contains(own.Leaders, id)
	}
	return false
}

// readDirections reads the book and the directions from st.
func readDirections(ctx context.Context, st settingReader) (directionBook, error) {
	book := directionBook{filed: map[[2]string]string{}, bySession: map[string]string{}, names: map[string]string{},
		projects: map[string]string{}, active: map[string]bool{}, leaders: map[string]bool{}}
	var dirs map[string]directionRecord
	if _, err := st.Setting(ctx, directionsKey, &dirs); err != nil {
		return book, err
	}
	for id, d := range dirs {
		if d.EndedAt != nil {
			continue
		}
		book.active[id] = true
		if n := d.name(); n != "" {
			book.names[id], book.projects[id] = n, d.Project
		}
	}
	var own assistantOwn
	if _, err := st.Setting(ctx, assistantKey, &own); err != nil {
		return book, err
	}
	for _, id := range own.Leaders {
		if id == own.Main || !book.active[id] {
			continue
		}
		book.leaders[id] = true
		if book.names[id] != "" && !slices.Contains(book.led, id) {
			book.led = append(book.led, id)
		}
	}
	slices.SortFunc(book.led, func(a, b string) int { return cmp.Or(cmp.Compare(book.names[a], book.names[b]), cmp.Compare(a, b)) })
	var filings map[string]directionFiling
	if _, err := st.Setting(ctx, directionSessionsKey, &filings); err != nil {
		return book, err
	}
	conflict := map[string]bool{}
	for key, f := range filings {
		var at [2]string
		if f.RemovedAt != nil || !book.active[f.Direction] || json.Unmarshal([]byte(key), &at) != nil {
			continue
		}
		book.filed[at] = f.Direction
		if had, ok := book.bySession[at[1]]; ok && had != f.Direction {
			conflict[at[1]] = true
		}
		book.bySession[at[1]] = f.Direction
	}
	for s := range conflict {
		delete(book.bySession, s)
	}
	return book, nil
}

// LineOriginDirection resolves the deterministic Persona conversation origin
// and direction ID for an owner utterance from settings (assistant.directions,
// assistant.leaders, and assistant.direction_sessions).
// The origin membership check also reads assistant.origins.
// Only a session recorded as an assistant conversation can be the origin: the persona channel also carries messages
// sent to ordinary coding Agents.
func LineOriginDirection(ctx context.Context, st settingReader, line db.OwnerUtteranceRow) (origin, directionID string) {
	persona := line.Channel == string(modapi.OwnerUtteranceChannelPersona)
	if persona && isAssistantConversation(ctx, st, line.SessionID) {
		origin = line.SessionID
	}
	if st == nil || line.SessionID == "" {
		return origin, ""
	}
	book, err := readDirections(ctx, st)
	if err != nil {
		return origin, ""
	}
	if persona && book.leaders[line.SessionID] {
		return origin, line.SessionID
	}
	return origin, book.of(line.MachineID, line.SessionID)
}
