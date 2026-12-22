package artifactapp

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/artifactrules"
	"github.com/nwverse/persona/server/internal/rpc"
	"github.com/nwverse/persona/server/internal/wireids"
)

const confirmTTL = 30 * time.Minute

// Operation is one public-read page-data change waiting for the owner's interactive confirmation. Its fields stay
// private to the single-writer pending index; the Hub reads only the identity and card text it needs for admission
// and delivery.
type Operation struct {
	pendingID     string
	issuer        string
	ownerSubject  string
	sourceKind    assistantwire.ArtifactSourceKind
	sourceManager string
	sourceMachine string
	sourceSession string
	artifactID    string
	artifactTitle string
	op            assistantwire.ArtifactStateOp
	scope         string
	key           string
	value         json.RawMessage
	ifMatch       *int64
	createdAt     time.Time
	expiresAt     time.Time
	interactionID string
	questionText  string
	confirmLabel  string
	declineLabel  string
}

func (o *Operation) PendingID() string     { return o.pendingID }
func (o *Operation) OwnerSubject() string  { return o.ownerSubject }
func (o *Operation) SourceManager() string { return o.sourceManager }
func (o *Operation) InteractionID() string { return o.interactionID }
func (o *Operation) QuestionText() string  { return o.questionText }
func (o *Operation) ConfirmLabel() string  { return o.confirmLabel }
func (o *Operation) DeclineLabel() string  { return o.declineLabel }
func (o *Operation) ExpiresAt() time.Time  { return o.expiresAt }

// Event is the settled notification projected for the manager and mesh peers.
func (o *Operation) Event() assistantwire.ArtifactStateSettledEvent {
	return assistantwire.ArtifactStateSettledEvent{
		PendingID:      assistantwire.ArtifactStatePendingID(o.pendingID),
		InteractionID:  wireids.InteractionID(o.interactionID),
		ConversationID: wireids.ConversationID(o.sourceSession),
		ArtifactID:     assistantwire.ArtifactID(o.artifactID),
		Scope:          assistantwire.ArtifactStateScope(o.scope),
		Op:             o.op,
		Key:            o.key,
	}
}

// Pending owns the only write access to the pending-operation map and its interaction index. Both maps always
// agree: an operation with an interaction ID has exactly one reverse entry, and pruning or removal deletes both.
type Pending struct {
	mu            sync.Mutex
	ops           map[string]*Operation
	byInteraction map[string]string
}

func newPendingID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "st_" + hex.EncodeToString(b)
}

func cloneIfMatch(v *int64) *int64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func (p *Pending) stage(op *Operation, maxPending int, now time.Time) (*Operation, error) {
	if maxPending <= 0 {
		maxPending = 20
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked(now)
	if p.ops == nil {
		p.ops = map[string]*Operation{}
	}
	if p.byInteraction == nil {
		p.byInteraction = map[string]string{}
	}
	ownerCount := 0
	for _, cur := range p.ops {
		if cur.issuer == op.issuer && cur.ownerSubject == op.ownerSubject {
			ownerCount++
		}
	}
	if ownerCount >= maxPending {
		return nil, &rpc.Error{Code: "quota_exceeded", Message: "too many pending page data confirmations"}
	}
	p.ops[op.pendingID] = op
	return op, nil
}

func (p *Pending) StageSet(now time.Time, maxPending int, issuer, ownerSubject, storedManager string,
	art db.PublishedArtifact, caller assistantwire.ArtifactStateCaller, key string, value json.RawMessage, ifMatch *int64,
) (*Operation, error) {
	op := &Operation{
		pendingID:     newPendingID(),
		issuer:        issuer,
		ownerSubject:  ownerSubject,
		sourceKind:    artifactrules.DefaultSourceKind(caller.SourceKind),
		sourceManager: storedManager,
		sourceMachine: strings.TrimSpace(string(caller.MachineID)),
		sourceSession: strings.TrimSpace(string(caller.ConversationID)),
		artifactID:    art.ArtifactID,
		artifactTitle: art.Title,
		op:            assistantwire.ArtifactStateOpSet,
		scope:         db.ArtifactStatePublicRead,
		key:           key,
		value:         append(json.RawMessage(nil), value...),
		ifMatch:       cloneIfMatch(ifMatch),
		createdAt:     now,
		expiresAt:     now.Add(confirmTTL),
	}
	return p.stage(op, maxPending, now)
}

func (p *Pending) StageDelete(now time.Time, maxPending int, issuer, ownerSubject, storedManager string,
	art db.PublishedArtifact, caller assistantwire.ArtifactStateCaller, key string, ifMatch *int64,
) (*Operation, error) {
	op := &Operation{
		pendingID:     newPendingID(),
		issuer:        issuer,
		ownerSubject:  ownerSubject,
		sourceKind:    artifactrules.DefaultSourceKind(caller.SourceKind),
		sourceManager: storedManager,
		sourceMachine: strings.TrimSpace(string(caller.MachineID)),
		sourceSession: strings.TrimSpace(string(caller.ConversationID)),
		artifactID:    art.ArtifactID,
		artifactTitle: art.Title,
		op:            assistantwire.ArtifactStateOpDelete,
		scope:         db.ArtifactStatePublicRead,
		key:           key,
		ifMatch:       cloneIfMatch(ifMatch),
		createdAt:     now,
		expiresAt:     now.Add(confirmTTL),
	}
	return p.stage(op, maxPending, now)
}

// StageGuestAppend stages the widening switch that lets visitors add entries.
func (p *Pending) StageGuestAppend(now time.Time, maxPending int, issuer, ownerSubject, storedManager string,
	art db.PublishedArtifact, caller assistantwire.ArtifactStateCaller,
) (*Operation, error) {
	op := &Operation{
		pendingID:     newPendingID(),
		issuer:        issuer,
		ownerSubject:  ownerSubject,
		sourceKind:    artifactrules.DefaultSourceKind(caller.SourceKind),
		sourceManager: storedManager,
		sourceMachine: strings.TrimSpace(string(caller.MachineID)),
		sourceSession: strings.TrimSpace(string(caller.ConversationID)),
		artifactID:    art.ArtifactID,
		artifactTitle: art.Title,
		op:            assistantwire.ArtifactStateOpEnableGuestAppend,
		scope:         db.ArtifactStateGuestAppend,
		createdAt:     now,
		expiresAt:     now.Add(confirmTTL),
	}
	return p.stage(op, maxPending, now)
}

func (p *Pending) pruneLocked(now time.Time) {
	for id, op := range p.ops {
		if !op.expiresAt.After(now) {
			delete(p.ops, id)
			if op.interactionID != "" && p.byInteraction[op.interactionID] == id {
				delete(p.byInteraction, op.interactionID)
			}
		}
	}
}

// Bind attaches the interaction card and enforces both uniqueness directions.
func (p *Pending) Bind(now time.Time, issuer, storedManager, pendingID, interactionID, question, confirm, decline string) error {
	if pendingID == "" || interactionID == "" || confirm == "" || decline == "" {
		return &rpc.Error{Code: "invalid_request", Message: "pending_id, interaction_id, confirm_label and decline_label are required"}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked(now)
	op, ok := p.ops[pendingID]
	if !ok || op.issuer != issuer || op.sourceManager != storedManager {
		return &rpc.Error{Code: "not_found", Message: "pending page data change not found"}
	}
	if op.interactionID != "" {
		return &rpc.Error{Code: "invalid_state", Message: "confirmation card already bound"}
	}
	if _, taken := p.byInteraction[interactionID]; taken {
		return &rpc.Error{Code: "invalid_state", Message: "interaction id already bound"}
	}
	op.interactionID = interactionID
	op.questionText = question
	op.confirmLabel = confirm
	op.declineLabel = decline
	p.byInteraction[interactionID] = op.pendingID
	return nil
}

// Cancel removes one manager's pending operation and returns its bound interaction so the root can clear the card.
func (p *Pending) Cancel(pendingID, storedManager string) string {
	if pendingID == "" {
		return ""
	}
	var clearInteractionID string
	p.mu.Lock()
	if op, ok := p.ops[pendingID]; ok && op.sourceManager == storedManager {
		clearInteractionID = op.interactionID
		delete(p.ops, op.pendingID)
		if op.interactionID != "" && p.byInteraction[op.interactionID] == op.pendingID {
			delete(p.byInteraction, op.interactionID)
		}
	}
	p.mu.Unlock()
	return clearInteractionID
}

func (p *Pending) CancelByInteraction(storedManager, interactionID string) {
	if storedManager == "" || interactionID == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if pendingID, ok := p.byInteraction[interactionID]; ok {
		if op, exists := p.ops[pendingID]; exists && op.sourceManager == storedManager {
			delete(p.ops, pendingID)
			delete(p.byInteraction, interactionID)
		}
	}
}

func (p *Pending) HasInteraction(now time.Time, issuer, storedManager, interactionID string) bool {
	if issuer == "" || storedManager == "" || interactionID == "" {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked(now)
	pendingID, ok := p.byInteraction[interactionID]
	if !ok {
		return false
	}
	op, ok := p.ops[pendingID]
	return ok && op.issuer == issuer && op.sourceManager == storedManager
}

// Peek returns a snapshot of the operation bound to an interaction without consuming it.
func (p *Pending) Peek(now time.Time, issuer, interactionID string) (*Operation, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked(now)
	pendingID, ok := p.byInteraction[interactionID]
	if !ok {
		return nil, false
	}
	op, ok := p.ops[pendingID]
	if !ok || op.issuer != issuer {
		return nil, false
	}
	cp := *op
	return &cp, true
}

// Take consumes the operation only when it is still bound to the expected interaction and pending ID.
func (p *Pending) Take(now time.Time, issuer, interactionID, pendingID string) (*Operation, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pruneLocked(now)
	id, ok := p.byInteraction[interactionID]
	if !ok || id != pendingID {
		return nil, false
	}
	op, ok := p.ops[id]
	if !ok || op.issuer != issuer {
		return nil, false
	}
	delete(p.ops, id)
	delete(p.byInteraction, interactionID)
	return op, true
}
