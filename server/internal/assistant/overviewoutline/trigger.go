package overviewoutline

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/agentref"
	"github.com/nwverse/persona/server/internal/ai"
	"github.com/nwverse/persona/server/internal/assistant/kernel/seam"
	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistant/turnread"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/wireids"
)

// The automatic extraction (#38708): once a turn of the main conversation or of a direction's conversation has
// settled, the outline of that direction is brought up to date in the background. The turn is read through the
// owning computer, the extractor's prompt is the built-in rules with the owner's global and per-direction rules
// (PromptConfig), the model's candidates are merged by Ingest, which never changes or removes a node the owner added
// or edited, and a failure is logged and leaves the outline as it was. Nothing here runs on the turn's own path: the
// kernel calls TurnSettled after the settle delay, and the work runs on a goroutine of its own.

const (
	// triggerMinInterval is the least time between two extractions of one direction; turns that settle sooner are
	// coalesced into one run when it has passed (the latest turn wins).
	triggerMinInterval = 2 * time.Minute
	// triggerTimeout bounds one extraction: reading the turn, the model call and the merge.
	triggerTimeout = 90 * time.Second
	// triggerTurnRunes bounds what of the owner's message and of the reply goes to the model.
	triggerTurnRunes = 6000
	// triggerOutlineItems bounds the existing items the model is shown, newest first.
	triggerOutlineItems = 80
	// triggerMaxCandidates bounds what one run merges.
	triggerMaxCandidates = 20
	// triggerMaxTokens is the room of the model's answer.
	triggerMaxTokens = 2048
)

// JSONModel is the extraction's model: one JSON answer to a system prompt and a user message (*ai.Client).
type JSONModel interface {
	JSONMax(ctx context.Context, system, user string, maxTokens int, out any) error
}

// Trigger runs the automatic extraction. It is a module of the assistant's kernel (seam.Module): its one entry is a
// settled-turn hook. The zero Trigger is not usable; Register makes one.
type Trigger struct {
	base        platform.Base
	ids         func(agentref.Ref) assistantwire.SessionRef
	now         func() time.Time
	lang        func(context.Context) string
	labels      func(context.Context) map[string]string
	isMain      func(ctx context.Context, id string) bool
	isLeader    func(ctx context.Context, id string) bool
	model       func() JSONModel
	readTurn    func(ctx context.Context, machine, sid string) (ask, answer string, items []proto.Item, err error)
	minInterval time.Duration

	mu   sync.Mutex
	dirs map[string]*triggerDirection
	wg   sync.WaitGroup
}

// triggerDirection is one direction's schedule: whether a run is at work, the turn waiting for the next run, when the
// last run started, whether a timer waits for the interval to pass, and the digest of the last turn merged.
type triggerDirection struct {
	running bool
	pending *triggerTurn
	last    time.Time
	timer   bool
	digest  string
}

// triggerTurn is one settled turn of a direction's conversation.
type triggerTurn struct {
	direction string
	machine   string
	session   string
}

func newTrigger(base platform.Base, now func() time.Time, lang func(context.Context) string,
	labels func(context.Context) map[string]string, isMain, isLeader func(context.Context, string) bool,
	model func() JSONModel) *Trigger {
	t := &Trigger{base: base, now: now, lang: lang, labels: labels, isMain: isMain, isLeader: isLeader, model: model,
		minInterval: triggerMinInterval, dirs: map[string]*triggerDirection{}}
	t.readTurn = func(ctx context.Context, machine, sid string) (string, string, []proto.Item, error) {
		return turnread.Last(ctx, t.base, machine, sid)
	}
	return t
}

// Name is the extraction's name in the kernel.
func (t *Trigger) Name() seam.ModuleName { return seam.NewModuleName("overview-outline") }

// WithIDs is t reading a settled session's ids with ids, an adapter's conversion (the root's, as promisecheck's), and
// returns t. Without it TurnSettled does nothing.
func (t *Trigger) WithIDs(ids func(agentref.Ref) assistantwire.SessionRef) *Trigger {
	t.ids = ids
	return t
}

// Register adds the settled-turn hook through k.
func (t *Trigger) Register(k seam.Kernel) { k.TurnSettled(t.TurnSettled) }

// TurnSettled schedules the extraction for the direction whose conversation agent's turn just settled: the main
// conversation (direction "") or a direction's leader conversation. Every other conversation (a task's Agent, a
// background conversation) is not the outline's and is left alone.
func (t *Trigger) TurnSettled(ctx context.Context, agent agentref.Ref) {
	if t.ids == nil {
		return // no adapter to read the session's ids with (WithIDs)
	}
	ref := t.ids(agent)
	direction, ok := t.directionOf(ctx, ref.SessionID)
	if !ok {
		return
	}
	t.schedule(context.WithoutCancel(ctx), triggerTurn{direction: direction, machine: ref.MachineID, session: ref.SessionID})
}

// directionOf is the outline direction of conversation sid.
func (t *Trigger) directionOf(ctx context.Context, sid string) (string, bool) {
	switch {
	case sid == "":
		return "", false
	case t.isMain != nil && t.isMain(ctx, sid):
		return "", true
	case t.isLeader != nil && t.isLeader(ctx, sid):
		return sid, true
	}
	return "", false
}

// schedule starts a run for turn now, or keeps it as the direction's next run: while a run is at work, or until the
// interval since the last run has passed (then a timer starts it). A newer turn replaces a waiting one.
func (t *Trigger) schedule(ctx context.Context, turn triggerTurn) {
	t.mu.Lock()
	defer t.mu.Unlock()
	d := t.dirs[turn.direction]
	if d == nil {
		d = &triggerDirection{}
		t.dirs[turn.direction] = d
	}
	if d.running {
		d.pending = &turn
		return
	}
	if wait := time.Until(d.last.Add(t.minInterval)); !d.last.IsZero() && wait > 0 {
		d.pending = &turn
		if !d.timer {
			d.timer = true
			t.wg.Add(1)
			time.AfterFunc(wait, func() {
				defer t.wg.Done()
				t.mu.Lock()
				d.timer = false
				next := d.pending
				d.pending = nil
				t.mu.Unlock()
				if next != nil {
					t.schedule(ctx, *next)
				}
			})
		}
		return
	}
	d.running, d.last = true, time.Now() // the interval is wall time, whatever clock the outline's dates read
	t.wg.Add(1)
	go func() {
		defer t.wg.Done()
		t.run(ctx, turn, d)
		t.mu.Lock()
		d.running = false
		next := d.pending
		d.pending = nil
		t.mu.Unlock()
		if next != nil {
			t.schedule(ctx, *next)
		}
	}()
}

// Wait waits until no run and no timer of the extraction is left (tests).
func (t *Trigger) Wait() { t.wg.Wait() }

// run extracts one turn into its direction's outline. Every failure is logged and leaves the outline as it was.
func (t *Trigger) run(ctx context.Context, turn triggerTurn, d *triggerDirection) {
	ctx, cancel := context.WithTimeout(ctx, triggerTimeout)
	defer cancel()
	res, skipped, err := t.extract(ctx, turn, d)
	switch {
	case err != nil && ai.IsNotConfigured(err):
		// No model for the use, or the owner switched it off: the outline only takes manual and explicit input.
	case err != nil:
		t.base.Logf("overview outline: extract %s: %v", logDirection(turn.direction), err)
	case !skipped && res.Created+res.Updated+res.Reopened > 0:
		t.base.Logf("overview outline: %s: %d new, %d updated, %d reopened, %d kept for the owner",
			logDirection(turn.direction), res.Created, res.Updated, res.Reopened, res.Protected)
	}
}

func logDirection(direction string) string {
	if direction == "" {
		return "main conversation"
	}
	return "direction " + direction
}

// extract reads the turn, asks the model and merges its answer. skipped: there was nothing to do (no store, no turn,
// or the turn the last run merged).
func (t *Trigger) extract(ctx context.Context, turn triggerTurn, d *triggerDirection) (assistantwire.OutlineIngestResult, bool, error) {
	var res assistantwire.OutlineIngestResult
	st, _ := t.base.Store().(Store)
	if st == nil {
		return res, true, nil
	}
	var model JSONModel
	if t.model != nil {
		model = t.model()
	}
	if model == nil {
		return res, true, nil
	}
	ask, answer, items, err := t.readTurn(ctx, turn.machine, turn.session)
	if err != nil {
		return res, false, err
	}
	ask, answer = clip(strings.TrimSpace(ask), triggerTurnRunes), clip(strings.TrimSpace(answer), triggerTurnRunes)
	if ask == "" && answer == "" {
		return res, true, nil
	}
	digest := turnDigest(turn, ask, answer)
	t.mu.Lock()
	same := d.digest == digest
	t.mu.Unlock()
	if same {
		return res, true, nil // the same turn settled twice: merged already
	}
	rows, err := st.ListOutlineNodes(ctx, &turn.direction)
	if err != nil {
		return res, false, err
	}
	label := ""
	if turn.direction != "" && t.labels != nil {
		if label = t.labels(ctx)[turn.direction]; label == "" {
			label = turn.direction
		}
	}
	lang := ""
	if t.lang != nil {
		lang = t.lang(ctx)
	}
	cfg, err := PromptConfig(ctx, st, scopeOf(turn.direction), lang, label)
	if err != nil {
		return res, false, err
	}
	user, err := extractInput(rows, turn, ask, answer, askAnchor(items))
	if err != nil {
		return res, false, err
	}
	var out struct {
		Candidates []assistantwire.OutlineCandidate `json:"candidates"`
	}
	if err := model.JSONMax(ctx, cfg.EffectivePrompt, user, triggerMaxTokens, &out); err != nil {
		return res, false, err
	}
	candidates := sanitize(out.Candidates, rows, turn)
	if len(candidates) > 0 {
		if res, err = Ingest(ctx, st, assistantwire.OutlineIngest{DirectionID: wireids.ConversationID(turn.direction), Candidates: candidates},
			t.now(), t.base.Location(ctx)); err != nil {
			return res, false, err
		}
	}
	t.mu.Lock()
	d.digest = digest
	t.mu.Unlock()
	return res, false, nil
}

// scopeOf is the prompt scope of a direction: the global scope for the main conversation.
func scopeOf(direction string) string {
	if direction == "" {
		return assistantwire.OutlinePromptScopeGlobal
	}
	return direction
}

func turnDigest(turn triggerTurn, ask, answer string) string {
	h := sha256.New()
	for _, s := range []string{turn.direction, turn.session, ask, answer} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// askAnchor is the item the owner's message of the turn is, the ?at= anchor the outline links to; else the reply's.
func askAnchor(items []proto.Item) string {
	for _, it := range items {
		if it.Role == "user" && it.ID != "" {
			return it.ID
		}
	}
	return turnread.ReplyItem(items).ID
}

func clip(s string, runes int) string {
	if utf8.RuneCountInString(s) <= runes {
		return s
	}
	r := []rune(s)
	return string(r[:runes]) + "…"
}

// extractItem is one existing item as the model is shown it: an unlocked item with the key to reuse, or a locked one
// it must leave alone.
type extractItem struct {
	SourceKey string `json:"source_key,omitempty"`
	Group     string `json:"group,omitempty"`
	Subgroup  string `json:"subgroup,omitempty"`
	Title     string `json:"title"`
	Status    string `json:"status"`
	Locked    bool   `json:"locked,omitempty"`
}

// extractInput is the model's user message: the outline as it stands (newest items first) and the settled turn, as
// one JSON document.
func extractInput(rows []db.OutlineNodeRow, turn triggerTurn, ask, answer, anchor string) (string, error) {
	byID := make(map[string]db.OutlineNodeRow, len(rows))
	for _, r := range rows {
		byID[r.ID] = r
	}
	var leaves []db.OutlineNodeRow
	for _, r := range rows {
		if isLeaf(r.Kind) && r.ClearedAt == nil {
			leaves = append(leaves, r)
		}
	}
	slices.SortStableFunc(leaves, func(a, b db.OutlineNodeRow) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	if len(leaves) > triggerOutlineItems {
		leaves = leaves[:triggerOutlineItems]
	}
	items := make([]extractItem, 0, len(leaves))
	for _, r := range leaves {
		it := extractItem{Title: r.Title, Status: r.Status, Locked: r.UserAdded || r.UserLocked}
		if !it.Locked {
			it.SourceKey = strings.TrimPrefix(r.SourceKey, "item:")
		}
		if p, ok := byID[r.ParentID]; ok {
			if g, ok := byID[p.ParentID]; ok && p.Kind == string(assistantwire.OutlineKindSubgroup) {
				it.Group, it.Subgroup = g.Title, p.Title
			} else {
				it.Group = p.Title
			}
		}
		items = append(items, it)
	}
	doc := struct {
		Outline []extractItem `json:"outline"`
		Turn    struct {
			ConversationID string `json:"conversation_id"`
			MessageAnchor  string `json:"source_message_anchor,omitempty"`
			Owner          string `json:"owner_message,omitempty"`
			Reply          string `json:"assistant_reply,omitempty"`
		} `json:"new_turn"`
	}{Outline: items}
	doc.Turn.ConversationID, doc.Turn.MessageAnchor, doc.Turn.Owner, doc.Turn.Reply = turn.session, anchor, ask, answer
	b, err := json.Marshal(doc)
	if err != nil {
		return "", errors.New("overview outline: encode the extractor's input")
	}
	return string(b), nil
}

// sanitize keeps the model's candidates Ingest may merge: a key, a title and known vocabulary, at most
// triggerMaxCandidates, and never one aimed at an item the owner added or edited (Ingest and the store refuse those
// too). A candidate without a source conversation links the turn's.
func sanitize(in []assistantwire.OutlineCandidate, rows []db.OutlineNodeRow, turn triggerTurn) []assistantwire.OutlineCandidate {
	locked := map[string]bool{}
	for _, r := range rows {
		if r.SourceKey != "" && (r.UserAdded || r.UserLocked) {
			locked[r.SourceKey] = true
		}
	}
	seen := map[string]bool{}
	var out []assistantwire.OutlineCandidate
	for _, c := range in {
		c.SourceKey = strings.TrimSpace(c.SourceKey)
		kind := orDefault(c.Kind, assistantwire.OutlineKindQuestion)
		source := orDefault(c.SourceKind, assistantwire.OutlineSourceChat)
		if c.SourceKey == "" || utf8.RuneCountInString(c.SourceKey) > 200 || seen[c.SourceKey] || locked["item:"+c.SourceKey] ||
			!kind.Leaf() || !source.Valid() || !c.Status.Valid() {
			continue
		}
		if _, err := cleanTitle(c.Title); err != nil {
			continue
		}
		if _, err := cleanSummary(c.Summary); err != nil {
			c.Summary = clip(strings.TrimSpace(c.Summary), maxSummaryRunes-1)
		}
		if _, err := cleanTitle(c.Group); err != nil {
			c.Group = ""
		}
		if _, err := cleanTitle(c.Subgroup); err != nil || c.Group == "" {
			c.Subgroup = ""
		}
		if _, err := time.Parse(time.DateOnly, strings.TrimSpace(c.ActivityDate)); err != nil {
			c.ActivityDate = "" // today
		}
		if len(c.SourceMessageAnchor) > maxAnchorBytes {
			c.SourceMessageAnchor = ""
		}
		if len(c.SourceConversationID) > maxAnchorBytes || len(c.SourceTodoID) > maxAnchorBytes {
			c.SourceConversationID, c.SourceTodoID = "", ""
		}
		if c.SourceConversationID == "" && source == assistantwire.OutlineSourceChat {
			c.SourceConversationID = wireids.ConversationID(turn.session)
		}
		seen[c.SourceKey] = true
		out = append(out, c)
		if len(out) == triggerMaxCandidates {
			break
		}
	}
	return out
}
