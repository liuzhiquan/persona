package lifecycle

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nwverse/persona/server/internal/apierr"
	"github.com/nwverse/persona/server/internal/assistant/requestrole"
	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/wireids"
)

type sourceTodoStore interface {
	SettingsReader
	CreateSourceTodo(context.Context, string, string, string, db.TodoRow) (db.TodoRow, bool, error)
}

var (
	ErrSourceTodoInvalid          = errors.New("invalid source to-do")
	ErrSourceTodoStoreUnavailable = errors.New("source to-do store unavailable")
)

// SourceTodoScope uses only the role and extension identity authenticated by the hub, not a body-supplied owner.
func SourceTodoScope(r *http.Request) (string, error) {
	if requestrole.Full(r) {
		return "owner", nil
	}
	ext := strings.TrimSpace(r.Header.Get(assistantwire.ExtensionHeader))
	if r.Header.Get(assistantwire.RoleHeader) == "extension" && ext != "" {
		return "extension:" + ext, nil
	}
	return "", errors.New("only the owner or an authorized extension may create a source to-do")
}

// ValidateSourceTodo rejects empty and oversized values before any source claim or confirmation is stored.
func ValidateSourceTodo(in *assistantwire.SourceTodoRequest) error {
	in.Source, in.SourceKey, in.Title = strings.TrimSpace(in.Source), strings.TrimSpace(in.SourceKey), strings.TrimSpace(in.Title)
	if in.Source == "" || in.SourceKey == "" || in.Title == "" {
		return errors.New("source, source_key and title are required")
	}
	if len(in.Source) > 256 || len(in.SourceKey) > 1024 || len(in.Title) > 4096 || len(in.Notes) > 32768 {
		return errors.New("source to-do exceeds size limits")
	}
	for _, v := range []string{in.Source, in.SourceKey, in.Title, in.Notes} {
		if !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
			return errors.New("source to-do must contain valid text")
		}
	}
	return nil
}

// PlannedTodo applies the shared creation defaults without changing the caller's edit.
func PlannedTodo(id, title, notes string, plan db.TodoEdit, now time.Time) db.TodoRow {
	row := db.TodoRow{ID: id, Title: title, Notes: notes, CreatedAt: now, UpdatedAt: now}
	plan.Title, plan.Notes, plan.Done = nil, nil, nil
	plan.Apply(&row, now)
	return row
}

// StoreSourceTodo validates and performs the authenticated-scope source-key insert. A deleted original returns
// db.ErrTodoNotFound so every HTTP or module caller can preserve the same Gone response.
func StoreSourceTodo(ctx context.Context, store SettingsReader, scope string, in assistantwire.SourceTodoRequest) (db.TodoRow, bool, error) {
	if err := ValidateSourceTodo(&in); err != nil {
		return db.TodoRow{}, false, fmt.Errorf("%w: %v", ErrSourceTodoInvalid, err)
	}
	st, ok := store.(sourceTodoStore)
	if !ok {
		return db.TodoRow{}, false, ErrSourceTodoStoreUnavailable
	}
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		return db.TodoRow{}, false, err
	}
	row := PlannedTodo("todo_"+hex.EncodeToString(id[:]), in.Title, in.Notes, db.TodoEdit{}, time.Now().UTC())
	row = CreationDefaults(ctx, st, row, false)
	return st.CreateSourceTodo(ctx, scope, in.Source, in.SourceKey, row)
}

// SourceTodoHandler creates or returns the first to-do in the authenticated source scope.
func SourceTodoHandler(store func() SettingsReader, publish func(context.Context, db.TodoRow) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scope, err := SourceTodoScope(r)
		if err != nil {
			apierr.Write(w, http.StatusForbidden, err)
			return
		}
		var in assistantwire.SourceTodoRequest
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&in); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		row, created, err := StoreSourceTodo(r.Context(), store(), scope, in)
		switch {
		case errors.Is(err, ErrSourceTodoInvalid):
			apierr.Write(w, http.StatusBadRequest, err)
			return
		case errors.Is(err, db.ErrTodoNotFound):
			apierr.Write(w, http.StatusGone, errors.New("the source to-do was deleted"))
			return
		case errors.Is(err, ErrSourceTodoStoreUnavailable):
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		case err != nil:
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		if err := publish(r.Context(), row); err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		apierr.WriteJSON(w, assistantwire.SourceTodoReply{TodoID: wireids.TodoID(row.ID), Created: created})
	}
}
