package summarywriter

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/nwverse/persona/sdk/go/kbdoc"
	matwire "github.com/nwverse/persona/server/extensions/recording/materialalgo/wire"
	recapalgo "github.com/nwverse/persona/server/extensions/recording/recapalgo"
)

// ArmMinutes validates a manual minutes request and persists its pending
// marker without calling the model; the background minutes round picks it up.
func (s *Service) ArmMinutes(ctx context.Context, id string) error {
	did, err := domainID(id)
	if err != nil {
		return err
	}
	m, _, exists, err := s.loadMeta(ctx, did)
	if err != nil {
		return err
	}
	if !exists {
		return ErrNotFound
	}
	if m.Trimmed() {
		return ErrTranscriptExpired
	}
	if m.Kind == KindDay {
		return ErrInvalidRequest
	}
	if !m.Complete || m.Chars == 0 {
		return ErrRecordingIncomplete
	}
	return s.armMinutesAsk(ctx, did)
}

// ArmDayRecap validates a manual day-recap request and persists its due
// marker without calling the model; the background recap round writes it.
func (s *Service) ArmDayRecap(ctx context.Context, id string) error {
	did, err := domainID(id)
	if err != nil {
		return err
	}
	now := s.clock()
	_, err = s.commit(ctx, "", func(attempt int) (kbdoc.Commit, error) {
		cur, curRev, exists, rerr := s.loadMeta(ctx, did)
		if rerr != nil {
			return kbdoc.Commit{}, rerr
		}
		if !exists {
			return kbdoc.Commit{}, ErrNotFound
		}
		if cur.Trimmed() {
			return kbdoc.Commit{}, ErrTranscriptExpired
		}
		if cur.Kind != KindDay {
			return kbdoc.Commit{}, ErrInvalidRequest
		}
		if cur.Chars == 0 {
			return kbdoc.Commit{}, ErrRecordingIncomplete
		}
		cur.RecapAsks++
		cur.RecapTargets++
		cur.RecapDue = &RecapTarget{
			N: cur.RecapTargets, Reason: "asked", Base: cur.Base, Revision: cur.Revision,
			To: coverageTo(cur), At: now, Silent: false,
		}
		planRecap(cur)
		rawMeta, err := encodeMeta(cur)
		if err != nil {
			return kbdoc.Commit{}, err
		}
		return kbdoc.Commit{
			DomainID:     did,
			BaseRevision: curRev,
			Docs:         []kbdoc.DocPart{{Kind: kbdoc.DocMeta, Content: rawMeta}},
		}, nil
	})
	return err
}

// ReadMinutes loads recording id's persisted minutes.json.
func (s *Service) ReadMinutes(ctx context.Context, id string) (*MinutesDoc, error) {
	did, err := domainID(id)
	if err != nil {
		return nil, ErrNotFound
	}
	raw, err := s.loadPart(ctx, did, kbdoc.DocMinutes)
	if err != nil {
		if isNotFound(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if len(raw) == 0 {
		return nil, ErrNotFound
	}
	var doc minutesDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return &doc, nil
}

// ReadRecap loads recording id's persisted recap.json.
func (s *Service) ReadRecap(ctx context.Context, id string) (*RecapDoc, error) {
	did, err := domainID(id)
	if err != nil {
		return nil, ErrNotFound
	}
	raw, err := s.loadPart(ctx, did, kbdoc.DocRecap)
	if err != nil {
		if isNotFound(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if len(raw) == 0 {
		return nil, ErrNotFound
	}
	var doc recapDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return &doc, nil
}

// SetDayRecapTodos records confirmed recap action to-do ids and remembers each
// task in meta.recap_todos, mirroring the legacy writer's v1 behavior.
func (s *Service) SetDayRecapTodos(ctx context.Context, id string, version int, confirmed []RecapAction) (*RecapDoc, error) {
	did, err := domainID(id)
	if err != nil {
		return nil, ErrNotFound
	}
	var out recapDoc
	_, err = s.commit(ctx, "", func(attempt int) (kbdoc.Commit, error) {
		cur, curRev, exists, rerr := s.loadMeta(ctx, did)
		if rerr != nil {
			return kbdoc.Commit{}, rerr
		}
		if !exists {
			return kbdoc.Commit{}, ErrNotFound
		}
		raw, rerr := s.loadPart(ctx, did, kbdoc.DocRecap)
		if rerr != nil {
			if isNotFound(rerr) {
				return kbdoc.Commit{}, ErrNotFound
			}
			return kbdoc.Commit{}, rerr
		}
		if len(raw) == 0 {
			return kbdoc.Commit{}, ErrNotFound
		}
		var doc recapDoc
		if err := json.Unmarshal(raw, &doc); err != nil {
			return kbdoc.Commit{}, err
		}
		metaChanged := false
		for _, a := range confirmed {
			if a.TodoID == "" {
				continue
			}
			if rememberRecapTodo(cur, a) {
				metaChanged = true
			}
			if doc.Version != version {
				continue
			}
			for i := range doc.Actions {
				if doc.Actions[i].ID == a.ID && doc.Actions[i].TodoID != a.TodoID {
					doc.Actions[i].TodoID = a.TodoID
				}
			}
		}
		docChanged := applyKeepRecapTodos(&doc, cur)
		out = doc
		if !docChanged && !metaChanged {
			return kbdoc.Commit{}, errRecapTodosNoop
		}
		docs := make([]kbdoc.DocPart, 0, 2)
		if docChanged {
			docRaw, err := encodeDoc(&doc)
			if err != nil {
				return kbdoc.Commit{}, err
			}
			docs = append(docs, kbdoc.DocPart{Kind: kbdoc.DocRecap, Content: docRaw})
		}
		rawMeta, err := encodeMeta(cur)
		if err != nil {
			return kbdoc.Commit{}, err
		}
		docs = append(docs, kbdoc.DocPart{Kind: kbdoc.DocMeta, Content: rawMeta})
		return kbdoc.Commit{DomainID: did, BaseRevision: curRev, Docs: docs}, nil
	})
	if err != nil && !errors.Is(err, errRecapTodosNoop) {
		return nil, err
	}
	return &out, nil
}

var errRecapTodosNoop = errors.New("recap todos unchanged")

func rememberRecapTodo(m *Meta, a RecapAction) bool {
	task := recapalgo.TaskKey(a.Who, a.What)
	for _, t := range m.RecapTodos {
		if t.Task == task && t.At == a.At && t.Todo == a.TodoID {
			return false
		}
	}
	m.RecapTodos = append(m.RecapTodos, matwire.RecapTodo{Task: task, At: a.At, Todo: a.TodoID})
	return true
}

// applyKeepRecapTodos gives the recap's actions the saved same-task to-dos.
func applyKeepRecapTodos(doc *recapDoc, m *Meta) bool {
	actions := make([]recapalgo.Action, len(doc.Actions))
	for i, a := range doc.Actions {
		actions[i] = recapalgo.Action{
			ID: recapalgo.ActionID(a.ID), Who: a.Who, What: a.What, By: a.By,
			DueDate: a.DueDate, At: a.At, TodoID: recapalgo.TodoID(a.TodoID),
		}
	}
	todos := make([]recapalgo.Todo, 0, len(m.RecapTodos))
	for _, t := range m.RecapTodos {
		todos = append(todos, recapalgo.Todo{Task: t.Task, At: t.At, Todo: recapalgo.TodoID(t.Todo)})
	}
	changed := recapalgo.KeepRecapTodos(actions, todos)
	if changed {
		for i := range doc.Actions {
			doc.Actions[i].TodoID = string(actions[i].TodoID)
		}
	}
	return changed
}
