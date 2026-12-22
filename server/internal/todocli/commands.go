package todocli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/clitext"
	"github.com/nwverse/persona/server/internal/hubclient"
	"github.com/nwverse/persona/server/internal/i18n"
)

const (
	todosPath     = "/api/v1/todos"
	assistantPath = "/api/v1/assistant"
	maxBytes      = 32 << 20
)

type todo struct {
	ID      string                `json:"id"`
	Manager string                `json:"manager"`
	Domain  ext.OwnerLedgerDomain `json:"-"`
	Title   string                `json:"title"`
	Notes   string                `json:"notes"`
	Project string                `json:"project,omitempty"`
	// Direction and DirectionID are kept in the JSON output for compatibility.
	Direction   string `json:"effective_direction_name,omitempty"`
	DirectionID string `json:"effective_direction_id,omitempty"`
	DoneAt      string `json:"done_at,omitempty"`
	CancelledAt string `json:"cancelled_at,omitempty"`
	View        struct {
		Section assistantwire.TodoListSection `json:"section"`
	} `json:"view"`
}

type decision struct {
	ID       string `json:"id,omitempty"`
	Question string `json:"question"`
	Choice   string `json:"choice"`
	Reason   string `json:"reason,omitempty"`
}

type detail struct {
	Todo todo `json:"todo"`
	assistantwire.TodoItemDetail
	Decisions []decision `json:"decisions,omitempty"`
	BoundDir  string     `json:"bound_dir,omitempty"`
}

func (t todo) line() string {
	return strings.TrimSpace(strings.Join([]string{t.ID, string(t.View.Section), t.Title, t.Direction}, "  "))
}

func (o options) matches(t todo) bool {
	if !o.all && (t.DoneAt != "" || t.CancelledAt != "" || t.View.Section == assistantwire.TodoListSectionDone || t.View.Section == "cancelled") {
		return false
	}
	if !strings.Contains(strings.ToLower(t.Direction), strings.ToLower(o.direction)) && !strings.EqualFold(t.DirectionID, o.direction) {
		return false
	}
	return len(o.args) == 0 || strings.Contains(strings.ToLower(strings.Join([]string{t.ID, t.Title, t.Notes, t.Direction, t.Project}, "\n")), strings.ToLower(o.args[0]))
}

func resolve(rows []todo, id string) (todo, error) {
	var exact, matches []todo
	for _, t := range rows {
		if t.ID == id {
			exact = append(exact, t)
		}
		if strings.HasPrefix(t.ID, id) || strings.HasPrefix(strings.TrimPrefix(t.ID, "todo_"), id) {
			matches = append(matches, t)
		}
	}
	if len(exact) > 0 {
		matches = exact
	}
	switch len(matches) {
	case 0:
		return todo{}, errors.New(i18n.T(i18n.Terminal(), "todo-cli.missing"))
	case 1:
		return matches[0], nil
	default:
		return todo{}, errors.New(i18n.T(i18n.Terminal(), "todo-cli.ambiguous"))
	}
}

func (o options) execute(ctx context.Context, c *hubclient.Client, out io.Writer) error {
	var target todo
	if o.command == "ls" || o.id != "" {
		listTodos, err := o.ownerLedger(ctx, c)
		if err != nil {
			return err
		}
		if o.command == "ls" {
			rows := []todo{}
			var lines []string
			for _, t := range listTodos {
				if o.matches(t) {
					rows = append(rows, t)
					lines = append(lines, t.line())
				}
			}
			return o.print(out, rows, lines...)
		}
		target, err = resolve(listTodos, o.id)
		if err != nil {
			return err
		}
	} else if o.command != "new" {
		entries, dir, err := readBindings()
		if err != nil {
			return err
		}
		_, b, err := entries.nearest(dir)
		if err != nil {
			return err
		}
		// Bindings written before the domain split carry only the ID and manager.
		// Resolve the ID through the complete ledger before choosing a write
		// route; on an N-1 hub the ledger itself is marked legacy.
		listTodos, err := o.ownerLedger(ctx, c)
		if err != nil {
			return err
		}
		target, err = resolve(listTodos, b.ID)
		if err != nil {
			return err
		}
		target.Manager = cmp.Or(target.Manager, b.Manager)
	}
	manager := cmp.Or(target.Manager, "assistant")
	q := url.Values{"manager": {manager}}
	if o.command != "new" && !hubclient.ValidID(target.ID) {
		return hubclient.ErrResponse
	}

	var d detail
	if o.command == "show" || o.command == "note" && !o.replace {
		raw, domain, err := fetchDetail(ctx, c, target.Domain, target.ID, q)
		if err != nil {
			return err
		}
		target.Domain = domain
		if d, err = decodeDetail(raw); err != nil {
			return err
		}
		if d.Todo.ID != target.ID {
			return hubclient.ErrResponse
		}
	}

	switch o.command {
	case "show":
		d.Todo.Manager = manager
		return o.show(ctx, c, out, target, q, d)
	case "bind":
		d.Todo = target
	case "new":
		body, err := json.Marshal(map[string]string{"title": o.args[0], "notes": o.note})
		if err != nil {
			return err
		}
		primary := tasksPath
		raw, domain, err := postWithLegacyFallback(ctx, c, ext.OwnerLedgerDomainTask, primary, todosPath, q, body)
		if err != nil {
			return err
		}
		target.Domain = domain
		if d.Todo, err = decodeTodoRow(raw); err != nil {
			return err
		}
		if !hubclient.ValidID(d.Todo.ID) {
			return hubclient.ErrResponse
		}
	case "note":
		text := o.args[0]
		if !o.replace {
			text = noteStamp(ctx, c, q, time.Now()) + text
			if old := strings.TrimRight(d.Todo.Notes, "\r\n"); old != "" {
				text = old + "\n\n" + text
			}
		}
		body, err := json.Marshal(map[string]string{"notes": text})
		if err != nil {
			return err
		}
		raw, domain, err := patchItem(ctx, c, target.Domain, target.ID, q, body)
		if err != nil {
			return err
		}
		target.Domain = domain
		if d.Todo, err = decodeTodoRow(raw); err != nil {
			return err
		}
	case "done":
		body, err := json.Marshal(map[string]bool{"done": !o.reopen})
		if err != nil {
			return err
		}
		raw, domain, err := patchItem(ctx, c, target.Domain, target.ID, q, body)
		if err != nil {
			return err
		}
		target.Domain = domain
		if d.Todo, err = decodeTodoRow(raw); err != nil {
			return err
		}
	case "decide":
		body, err := json.Marshal(decision{Question: o.args[0], Choice: o.args[1], Reason: o.reason})
		if err != nil {
			return err
		}
		primary := tasksPath + "/" + url.PathEscape(target.ID) + "/decisions"
		legacy := todosPath + "/" + url.PathEscape(target.ID) + "/decisions"
		raw, _, err := postWithLegacyFallback(ctx, c, target.Domain, primary, legacy, q, body)
		if err != nil {
			return err
		}
		var reply struct {
			Decision decision `json:"decision"`
		}
		if json.Unmarshal(raw, &reply) != nil || reply.Decision.ID == "" {
			return hubclient.ErrResponse
		}
		return o.print(out, reply, target.ID+"  "+reply.Decision.Question+" → "+reply.Decision.Choice)
	}
	if o.command != "new" && (d.Todo.ID == "" || target.ID != "" && d.Todo.ID != target.ID) {
		return hubclient.ErrResponse
	}
	d.Todo.Manager = manager
	lines := []string{d.Todo.line()}
	if o.bind || o.command == "bind" {
		if strings.Contains(d.Todo.ID, o.token) || strings.Contains(manager, o.token) || strings.Contains(d.Todo.Title, o.token) {
			return hubclient.ErrResponse
		}
		dir, err := bind(d.Todo)
		if err != nil && o.command == "new" {
			return errors.New(i18n.T(i18n.Terminal(), "todo-cli.created", i18n.Args{"id": clitext.Inert(d.Todo.ID)}))
		}
		if err != nil {
			return err
		}
		d.BoundDir = dir
		lines = append(lines, dir)
	}
	return o.print(out, d, lines...)
}

func itemPath(domain ext.OwnerLedgerDomain, id string) string {
	escaped := url.PathEscape(id)
	if domain == ext.OwnerLedgerDomainPersonal {
		return personalItemsPath + "/" + escaped
	}
	if domain == ext.OwnerLedgerDomainTask {
		return tasksPath + "/" + escaped
	}
	return todosPath + "/" + escaped
}

func rawRequest(ctx context.Context, c *hubclient.Client, method, path string, q url.Values, body []byte) (json.RawMessage, error) {
	var raw json.RawMessage
	var err error
	if method == http.MethodGet {
		_, err = c.JSON(ctx, method, path, q, maxBytes, &raw)
	} else {
		err = c.WriteJSON(ctx, method, path, q, body, maxBytes, &raw)
	}
	return raw, err
}

// requestWithLegacyFallback sends one strict-domain request and retries the
// legacy twin at most once, and only when the error proves the primary route
// never reached a business handler. In particular, a business 404/403, timeout
// or ambiguous failure never replays a write. Legacy-resolved rows go straight
// to /todos. fallbackToLegacy is false for personal item reads/writes: that
// module answers a missing item with the same plain 404 body as an unmatched
// mux route, so a fallback there could turn a business miss into a second
// write against the legacy resource.
func requestWithLegacyFallback(
	domain ext.OwnerLedgerDomain,
	primary, legacy string,
	fallbackToLegacy bool,
	send func(path string) (json.RawMessage, error),
) (json.RawMessage, ext.OwnerLedgerDomain, error) {
	if domain == "" || domain == ext.OwnerLedgerDomainLegacy {
		raw, err := send(legacy)
		return raw, ext.OwnerLedgerDomainLegacy, err
	}
	raw, err := send(primary)
	if err == nil {
		return raw, domain, nil
	}
	if !fallbackToLegacy || !routePreHandlerAbsent(err) {
		return nil, domain, err
	}
	raw, err = send(legacy)
	return raw, ext.OwnerLedgerDomainLegacy, err
}

func fetchDetail(ctx context.Context, c *hubclient.Client, domain ext.OwnerLedgerDomain, id string, q url.Values) (json.RawMessage, ext.OwnerLedgerDomain, error) {
	legacy := todosPath + "/" + url.PathEscape(id)
	return requestWithLegacyFallback(domain, itemPath(domain, id), legacy,
		domain != ext.OwnerLedgerDomainPersonal,
		func(path string) (json.RawMessage, error) {
			return rawRequest(ctx, c, http.MethodGet, path, q, nil)
		})
}

func patchItem(ctx context.Context, c *hubclient.Client, domain ext.OwnerLedgerDomain, id string, q url.Values, body []byte) (json.RawMessage, ext.OwnerLedgerDomain, error) {
	legacy := todosPath + "/" + url.PathEscape(id)
	return requestWithLegacyFallback(domain, itemPath(domain, id), legacy,
		domain != ext.OwnerLedgerDomainPersonal,
		func(path string) (json.RawMessage, error) {
			return rawRequest(ctx, c, http.MethodPatch, path, q, body)
		})
}

func postWithLegacyFallback(ctx context.Context, c *hubclient.Client, domain ext.OwnerLedgerDomain, primary, legacy string, q url.Values, body []byte) (json.RawMessage, ext.OwnerLedgerDomain, error) {
	return requestWithLegacyFallback(domain, primary, legacy, true,
		func(path string) (json.RawMessage, error) {
			return rawRequest(ctx, c, http.MethodPost, path, q, body)
		})
}

func decodeTodoRow(raw json.RawMessage) (todo, error) {
	var envelope struct {
		Task *json.RawMessage `json:"task"`
		Item *json.RawMessage `json:"item"`
		Todo *json.RawMessage `json:"todo"`
	}
	if json.Unmarshal(raw, &envelope) != nil {
		return todo{}, hubclient.ErrResponse
	}
	var row *json.RawMessage
	switch {
	case envelope.Task != nil:
		row = envelope.Task
	case envelope.Item != nil:
		row = envelope.Item
	case envelope.Todo != nil:
		row = envelope.Todo
	}
	if row == nil {
		return todo{}, hubclient.ErrResponse
	}
	var t todo
	if json.Unmarshal(*row, &t) != nil {
		return todo{}, hubclient.ErrResponse
	}
	return t, nil
}

func decodeDetail(raw json.RawMessage) (detail, error) {
	var d detail
	if json.Unmarshal(raw, &d) != nil {
		return detail{}, hubclient.ErrResponse
	}
	t, err := decodeTodoRow(raw)
	if err != nil {
		return detail{}, err
	}
	d.Todo = t
	return d, nil
}

// noteStamp starts a note appended from the terminal: now in the user's time zone, which the Persona server keeps in the
// assistant's settings (the phone and the web report it, and the server reads times in it), so every device shows the
// same time whichever computer ran the command. While the server does not know the user's zone or cannot be asked, the
// stamp is in UTC and says so, never in this computer's own zone, which nobody else can tell.
func noteStamp(ctx context.Context, c *hubclient.Client, q url.Values, now time.Time) string {
	var settings struct {
		Timezone string `json:"timezone"`
	}
	if _, err := c.JSON(ctx, http.MethodGet, assistantPath, q, maxBytes, &settings); err == nil && settings.Timezone != "" {
		if loc, err := time.LoadLocation(settings.Timezone); err == nil {
			return now.In(loc).Format("[2006-01-02 15:04] ")
		}
	}
	return now.UTC().Format("[2006-01-02 15:04 UTC] ")
}

func (o options) show(ctx context.Context, c *hubclient.Client, out io.Writer, target todo, q url.Values, d detail) error {
	id := url.PathEscape(target.ID)
	primary := tasksPath + "/" + id + "/decisions"
	legacy := todosPath + "/" + id + "/decisions"
	raw, domain, err := requestWithLegacyFallback(target.Domain, primary, legacy, true,
		func(path string) (json.RawMessage, error) {
			return rawRequest(ctx, c, http.MethodGet, path, q, nil)
		})
	if err != nil {
		return err
	}
	var log struct{ Decisions []decision }
	if json.Unmarshal(raw, &log) != nil {
		return hubclient.ErrResponse
	}
	d.Decisions = log.Decisions
	// The detail preview can omit newer background rounds. Legacy details carry
	// rounds_total; task details do not, so for tasks an incomplete-looking
	// preview is completed from the canonical rounds endpoint. Personal items
	// have no conversation rounds.
	if o.rounds > 0 && domain != ext.OwnerLedgerDomainPersonal {
		// Legacy details can already contain the newest preview rounds while
		// rounds_total says older pages were omitted. Task details carry no
		// total, so an incomplete-looking preview is completed from rounds.
		legacyIncomplete := domain == ext.OwnerLedgerDomainLegacy && d.RoundsTotal != nil && *d.RoundsTotal > len(d.Rounds)
		taskIncomplete := domain == ext.OwnerLedgerDomainTask && len(d.Rounds) < o.rounds
		if taskIncomplete || legacyIncomplete {
			d.Rounds = nil
			for len(d.Rounds) < o.rounds {
				q.Set("limit", strconv.Itoa(min(100, o.rounds-len(d.Rounds))))
				page, usedLegacy, err := roundsPageForDomain(ctx, c, d.Todo.ID, q, domain)
				if err != nil {
					return err
				}
				if usedLegacy {
					domain = ext.OwnerLedgerDomainLegacy
				}
				d.Rounds = append(page.Rounds, d.Rounds...)
				if !page.More {
					break
				}
				if len(page.Rounds) == 0 || page.Rounds[0].ID == q.Get("before") {
					return hubclient.ErrResponse
				}
				q.Set("before", page.Rounds[0].ID)
			}
		}
	}
	d.Rounds = d.Rounds[max(0, len(d.Rounds)-o.rounds):]
	lines := append([]string{d.Todo.line()}, strings.Split(d.Todo.Notes, "\n")...)
	for _, v := range d.Decisions {
		lines = append(lines, v.Question+" → "+v.Choice)
		if v.Reason != "" {
			lines = append(lines, v.Reason)
		}
	}
	for _, r := range d.Rounds {
		lines = append(lines, r.At.Format(time.RFC3339)+"  "+r.Kind)
		if r.Header != nil {
			lines = append(lines, r.Header.Text)
		}
		for _, entry := range r.Entries {
			lines = append(lines, entry.Text)
		}
	}
	return o.print(out, d, lines...)
}
