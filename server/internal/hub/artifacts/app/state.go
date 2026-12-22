package artifactapp

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/artifactrules"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/textfmt"
)

// BusStore is the page-state persistence used by manager commands and owner confirmation commits.
type BusStore interface {
	GetArtifactState(ctx context.Context, issuer, ownerSubject, artifactID, scope, key string) (db.ArtifactStateItem, bool, error)
	ListArtifactState(ctx context.Context, issuer, ownerSubject, artifactID, scope string, opts db.ArtifactStateListOptions) (db.ArtifactStateListPage, error)
	SetArtifactState(ctx context.Context, issuer, ownerSubject, artifactID string, in db.ArtifactStateWrite) (db.ArtifactStateItem, error)
	DeleteArtifactState(ctx context.Context, issuer, ownerSubject, artifactID string, in db.ArtifactStateDelete) (bool, error)
	SetArtifactGuestAppend(ctx context.Context, issuer, ownerSubject, artifactID string, enabled bool, now time.Time) (db.PublishedArtifact, error)
}

// App is the artifact stateful command service. The Hub composes it with the concrete DB and the one pending index.
type App struct {
	store   BusStore
	pending *Pending
}

func New(store BusStore, pending *Pending) *App {
	return &App{store: store, pending: pending}
}

func invalidRequest(message string) error {
	return &rpc.Error{Code: "invalid_request", Message: message}
}

func stateError(err error) error { return artifactrules.StateBusError(err) }

func (a *App) ListState(ctx context.Context, issuer, ownerSubject string, art db.PublishedArtifact, p assistantwire.ArtifactStateListParams) (assistantwire.ArtifactStateListResult, error) {
	if !db.ValidArtifactStateScope(string(p.Scope)) {
		return assistantwire.ArtifactStateListResult{}, stateError(db.ErrArtifactStateInvalidScope)
	}
	if p.Limit < 0 {
		return assistantwire.ArtifactStateListResult{}, invalidRequest("limit must be non-negative")
	}
	limit := artifactrules.ClampAgentListLimit(p.Limit)
	if !db.ValidArtifactStatePrefix(p.Prefix) || (p.Cursor != "" && !db.ValidArtifactStateKey(p.Cursor)) {
		return assistantwire.ArtifactStateListResult{}, stateError(db.ErrArtifactStateInvalidKey)
	}
	page, err := a.store.ListArtifactState(ctx, issuer, ownerSubject, art.ArtifactID, string(p.Scope), db.ArtifactStateListOptions{
		Prefix:        p.Prefix,
		Limit:         limit,
		Cursor:        p.Cursor,
		IncludeValues: p.IncludeValues,
		MaxValueBytes: artifactrules.StateAgentMaxReadBytes,
	})
	if err != nil {
		return assistantwire.ArtifactStateListResult{}, stateError(err)
	}
	items := make([]assistantwire.ArtifactStateItem, 0, len(page.Items))
	for _, it := range page.Items {
		items = append(items, artifactrules.WireStateItem(it, p.IncludeValues))
	}
	return assistantwire.ArtifactStateListResult{
		ArtifactID: assistantwire.ArtifactID(art.ArtifactID),
		Scope:      p.Scope,
		Items:      items,
		NextCursor: page.NextCursor,
	}, nil
}

func (a *App) GetState(ctx context.Context, issuer, ownerSubject string, art db.PublishedArtifact, p assistantwire.ArtifactStateGetParams) (assistantwire.ArtifactStateGetResult, error) {
	if !db.ValidArtifactStateScope(string(p.Scope)) {
		return assistantwire.ArtifactStateGetResult{}, stateError(db.ErrArtifactStateInvalidScope)
	}
	if !db.ValidArtifactStateKey(p.Key) {
		return assistantwire.ArtifactStateGetResult{}, stateError(db.ErrArtifactStateInvalidKey)
	}
	it, ok, err := a.store.GetArtifactState(ctx, issuer, ownerSubject, art.ArtifactID, string(p.Scope), p.Key)
	if err != nil {
		return assistantwire.ArtifactStateGetResult{}, stateError(err)
	}
	if !ok {
		return assistantwire.ArtifactStateGetResult{
			ArtifactID: assistantwire.ArtifactID(art.ArtifactID),
			Scope:      p.Scope,
			Found:      false,
		}, nil
	}
	wireItem := artifactrules.WireStateItem(it, true)
	return assistantwire.ArtifactStateGetResult{
		ArtifactID: assistantwire.ArtifactID(art.ArtifactID),
		Scope:      p.Scope,
		Found:      true,
		Item:       &wireItem,
	}, nil
}

func (a *App) preflightIfMatch(ctx context.Context, issuer, ownerSubject, artifactID, scope, key string, ifMatch *int64) error {
	cur, exists, err := a.store.GetArtifactState(ctx, issuer, ownerSubject, artifactID, scope, key)
	if err != nil {
		return stateError(err)
	}
	if (*ifMatch == 0 && !exists) || (*ifMatch > 0 && exists && cur.Revision == *ifMatch) {
		return nil
	}
	if !exists {
		return stateError(&db.ArtifactStateConflictError{})
	}
	c := cur
	return stateError(&db.ArtifactStateConflictError{Current: &c})
}

func (a *App) SetState(ctx context.Context, now time.Time, maxPending int, issuer, ownerSubject, storedManager string,
	art db.PublishedArtifact, p assistantwire.ArtifactStateSetParams, limits db.ArtifactStateLimits,
) (assistantwire.ArtifactStateSetResult, error) {
	if !db.ValidArtifactStateScope(string(p.Scope)) {
		return assistantwire.ArtifactStateSetResult{}, stateError(db.ErrArtifactStateInvalidScope)
	}
	if p.Scope == assistantwire.ArtifactStateScopeGuestAppend {
		return assistantwire.ArtifactStateSetResult{}, artifactrules.GuestAppendWriteError()
	}
	if !db.ValidArtifactStateKey(p.Key) {
		return assistantwire.ArtifactStateSetResult{}, stateError(db.ErrArtifactStateInvalidKey)
	}
	if p.IfMatch != nil && *p.IfMatch < 0 {
		return assistantwire.ArtifactStateSetResult{}, invalidRequest("if_match must be non-negative")
	}
	normVal, err := db.NormalizeArtifactStateValue(json.RawMessage(p.Value))
	if err != nil {
		return assistantwire.ArtifactStateSetResult{}, stateError(err)
	}
	if limits.MaxValueBytes > 0 && len(normVal) > limits.MaxValueBytes {
		return assistantwire.ArtifactStateSetResult{}, stateError(db.ErrArtifactStateValueTooLarge)
	}

	// Writes to "mine" apply immediately and record the assistant as their writer.
	if p.Scope == assistantwire.ArtifactStateScopeMine {
		item, err := a.store.SetArtifactState(ctx, issuer, ownerSubject, art.ArtifactID, db.ArtifactStateWrite{
			Scope:   db.ArtifactStateMine,
			Key:     p.Key,
			Value:   normVal,
			IfMatch: p.IfMatch,
			By:      db.ArtifactStateByAssistant,
			Limits:  limits,
			Now:     now,
		})
		if err != nil {
			return assistantwire.ArtifactStateSetResult{}, stateError(err)
		}
		wireItem := artifactrules.WireStateItem(item, true)
		return assistantwire.ArtifactStateSetResult{
			Status:     assistantwire.ArtifactStateStatusApplied,
			ArtifactID: assistantwire.ArtifactID(art.ArtifactID),
			Scope:      p.Scope,
			Item:       &wireItem,
		}, nil
	}

	// Writes to "public-read" never mutate state until the owner confirms them interactively.
	if art.OwnerStateLocked {
		return assistantwire.ArtifactStateSetResult{}, stateError(db.ErrArtifactStateLocked)
	}
	if p.IfMatch != nil {
		if err := a.preflightIfMatch(ctx, issuer, ownerSubject, art.ArtifactID, db.ArtifactStatePublicRead, p.Key, p.IfMatch); err != nil {
			return assistantwire.ArtifactStateSetResult{}, err
		}
	}
	op, err := a.pending.StageSet(now, maxPending, issuer, ownerSubject, storedManager, art, p.ArtifactStateCaller, p.Key, normVal, p.IfMatch)
	if err != nil {
		return assistantwire.ArtifactStateSetResult{}, err
	}
	return assistantwire.ArtifactStateSetResult{
		Status:        assistantwire.ArtifactStateStatusPendingConfirmation,
		ArtifactID:    assistantwire.ArtifactID(art.ArtifactID),
		Scope:         p.Scope,
		PendingID:     assistantwire.ArtifactStatePendingID(op.pendingID),
		ArtifactTitle: art.Title,
		Key:           p.Key,
		ValueBytes:    len(normVal),
		ValuePreview:  textfmt.CutBytes(string(normVal), artifactrules.StateCardPreviewBytes),
		ExpiresAt:     op.expiresAt,
	}, nil
}

func (a *App) DeleteState(ctx context.Context, now time.Time, maxPending int, issuer, ownerSubject, storedManager string,
	art db.PublishedArtifact, p assistantwire.ArtifactStateDeleteParams,
) (assistantwire.ArtifactStateDeleteResult, error) {
	if !db.ValidArtifactStateScope(string(p.Scope)) {
		return assistantwire.ArtifactStateDeleteResult{}, stateError(db.ErrArtifactStateInvalidScope)
	}
	if !db.ValidArtifactStateKey(p.Key) {
		return assistantwire.ArtifactStateDeleteResult{}, stateError(db.ErrArtifactStateInvalidKey)
	}
	if p.IfMatch != nil && *p.IfMatch < 0 {
		return assistantwire.ArtifactStateDeleteResult{}, invalidRequest("if_match must be non-negative")
	}

	// Deletes in "mine" and of guest entries apply immediately: removing an entry only narrows what is public.
	if p.Scope == assistantwire.ArtifactStateScopeMine || p.Scope == assistantwire.ArtifactStateScopeGuestAppend {
		deleted, err := a.store.DeleteArtifactState(ctx, issuer, ownerSubject, art.ArtifactID, db.ArtifactStateDelete{
			Scope:   string(p.Scope),
			Key:     p.Key,
			IfMatch: p.IfMatch,
			By:      db.ArtifactStateByAssistant,
			Now:     now,
		})
		if err != nil {
			return assistantwire.ArtifactStateDeleteResult{}, stateError(err)
		}
		return assistantwire.ArtifactStateDeleteResult{
			Status:     assistantwire.ArtifactStateStatusApplied,
			ArtifactID: assistantwire.ArtifactID(art.ArtifactID),
			Scope:      p.Scope,
			Deleted:    deleted,
		}, nil
	}

	if art.OwnerStateLocked {
		return assistantwire.ArtifactStateDeleteResult{}, stateError(db.ErrArtifactStateLocked)
	}
	if p.IfMatch != nil {
		if err := a.preflightIfMatch(ctx, issuer, ownerSubject, art.ArtifactID, db.ArtifactStatePublicRead, p.Key, p.IfMatch); err != nil {
			return assistantwire.ArtifactStateDeleteResult{}, err
		}
	}
	op, err := a.pending.StageDelete(now, maxPending, issuer, ownerSubject, storedManager, art, p.ArtifactStateCaller, p.Key, p.IfMatch)
	if err != nil {
		return assistantwire.ArtifactStateDeleteResult{}, err
	}
	return assistantwire.ArtifactStateDeleteResult{
		Status:        assistantwire.ArtifactStateStatusPendingConfirmation,
		ArtifactID:    assistantwire.ArtifactID(art.ArtifactID),
		Scope:         p.Scope,
		PendingID:     assistantwire.ArtifactStatePendingID(op.pendingID),
		ArtifactTitle: art.Title,
		Key:           p.Key,
		ExpiresAt:     op.expiresAt,
	}, nil
}

// Apply commits a consumed owner-confirmed operation. The returned event carries the same failure code the manager
// receives, and the original DB error is returned for the Hub's HTTP status mapping.
func (a *App) Apply(ctx context.Context, now time.Time, issuer, ownerSubject string, limits db.ArtifactStateLimits, op *Operation) (assistantwire.ArtifactStateSettledEvent, error) {
	ev := op.Event()
	var applyErr error
	switch op.op {
	case assistantwire.ArtifactStateOpSet:
		item, err := a.store.SetArtifactState(ctx, issuer, ownerSubject, op.artifactID, db.ArtifactStateWrite{
			Scope:   op.scope,
			Key:     op.key,
			Value:   op.value,
			IfMatch: op.ifMatch,
			By:      db.ArtifactStateByAssistant,
			Limits:  limits,
			Now:     now,
		})
		applyErr = err
		if err == nil {
			wireItem := artifactrules.WireStateItem(item, true)
			ev.Item = &wireItem
		}
	case assistantwire.ArtifactStateOpDelete:
		deleted, err := a.store.DeleteArtifactState(ctx, issuer, ownerSubject, op.artifactID, db.ArtifactStateDelete{
			Scope:   op.scope,
			Key:     op.key,
			IfMatch: op.ifMatch,
			By:      db.ArtifactStateByAssistant,
			Now:     now,
		})
		applyErr = err
		if err == nil {
			ev.Deleted = deleted
		}
	case assistantwire.ArtifactStateOpEnableGuestAppend:
		_, applyErr = a.store.SetArtifactGuestAppend(ctx, issuer, ownerSubject, op.artifactID, true, now)
	default:
		applyErr = errors.New("unknown state op")
	}
	if applyErr != nil {
		rpcErr := stateError(applyErr)
		ev.Status = assistantwire.ArtifactStateSettledFailed
		var re *rpc.Error
		if errors.As(rpcErr, &re) {
			ev.ErrorCode = re.Code
			ev.ErrorMessage = re.Message
		} else {
			ev.ErrorCode = "unavailable"
			ev.ErrorMessage = "web publishing is temporarily unavailable"
		}
		return ev, applyErr
	}
	ev.Status = assistantwire.ArtifactStateSettledApplied
	return ev, nil
}
