package taskapp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/triagepace"
	w "github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/db"
)

const (
	ExternalInboxSweepLeaseTTL = 2 * time.Minute
	externalInboxBatchSize     = 12
	tierAction                 = string(connectorwire.TierAction)
	tierNoise                  = string(connectorwire.TierNoise)
	tierFYI                    = string(connectorwire.TierFYI)
)

// ExternalDispatchStore is the durable outbox used by one routing sweep.
type ExternalDispatchStore interface {
	ReadyExternalInboxEvents(context.Context, time.Time, int) ([]w.ExternalInboxWork, error)
	RenewExternalInboxSweepLease(context.Context, *db.ManagerBackgroundLease, time.Duration) error
	SaveExternalInboxProgress(context.Context, string, time.Time, *w.ExternalInboxPlan, bool) error
	RecentExternalInboxOwners(context.Context, w.ExternalRef, string) ([]w.ExternalInboxDelivery, error)
}

// ExternalDispatchHost binds routing decisions to live Inbox state and recipients.
type ExternalDispatchHost interface {
	Visibility(context.Context) (*w.InboxVisibilityConfig, error)
	LoadTodos(context.Context) error
	Gate(context.Context, w.ExternalInboxWork, *w.InboxVisibilityConfig) (string, error)
	Select(context.Context, w.ExternalInboxWork) (ExternalSelection, error)
	Watches(context.Context, time.Time, w.ExternalInboxWork, []w.ExternalWatch) error
	Triage(context.Context, w.ExternalTriageInput) ([]w.ExternalVerdict, error)
	Classify(context.Context, w.ExternalInboxWork, string) error
	Active(context.Context, w.ExternalInboxDelivery) bool
	TodoExists(w.ExternalTargetID) bool
	SendOwner(context.Context, w.ExternalInboxWork, *w.ExternalInboxDelivery, w.ExternalDeliveryRoute, func() error) error
	RecordFYI(context.Context, w.ExternalInboxWork, w.ExternalInboxDelivery) error
	OfferTodo(context.Context, w.ExternalInboxWork) error
}

type externalDispatcher struct {
	ExternalDispatchHost
	pace *triagepace.Book
}

// DispatchExternalInbox processes a leased batch. The owner is resolved again after triage and before delivery.
func DispatchExternalInbox(ctx context.Context, host ExternalDispatchHost, store ExternalDispatchStore, pace *triagepace.Book, lease *db.ManagerBackgroundLease, now time.Time) error {
	return (&externalDispatcher{host, pace}).routeReadyExternalInbox(ctx, store, lease, now)
}

type externalInboxReady struct {
	work      w.ExternalInboxWork
	selection ExternalSelection
	plan      w.ExternalInboxPlan
}

const (
	TerminalWatchOnly = "terminal_watch_only"
	ImmediateAction   = "immediate_action"
)

// Expedite an urgent move only after the binding, visibility and pre-filter
// checks have selected its recipients. A disabled route stays disabled.
func (s *ExternalSelection) expedite(at time.Time) {
	if s.readyAt.After(at) {
		s.readyAt = at
	}
	for i := range s.candidates {
		if s.candidates[i].at.After(at) {
			s.candidates[i].at = at
		}
	}
}

func (s *externalDispatcher) routeReadyExternalInbox(ctx context.Context, store ExternalDispatchStore, lease *db.ManagerBackgroundLease, now time.Time) error {
	work, err := store.ReadyExternalInboxEvents(ctx, now, 64)
	if err != nil || len(work) == 0 {
		return err
	}
	cfg, err := s.Visibility(ctx)
	if err != nil {
		return err
	}
	if err := s.LoadTodos(ctx); err != nil {
		return err
	}
	groups := map[string][]externalInboxReady{}
	var groupOrder []string
	var failures []error
	for i, ev := range work {
		if i > 0 && lease != nil {
			if err := store.RenewExternalInboxSweepLease(ctx, lease, ExternalInboxSweepLeaseTTL); err != nil {
				if errors.Is(err, db.ErrConversationLeaseLost) {
					return errors.Join(failures...)
				}
				failures = append(failures, err)
				return errors.Join(failures...)
			}
		}
		ready := externalInboxReady{work: ev}
		tier, err := s.Gate(ctx, ev, cfg)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if tier == tierNoise {
			failures = append(failures, store.SaveExternalInboxProgress(ctx, ev.Key, now, nil, true))
			continue
		}
		watchOnly := ev.WatchOnly || tier == TerminalWatchOnly
		selWork := ev
		if watchOnly {
			selWork.WatchOnly = true
		}
		selection, err := s.Select(ctx, selWork)
		if retry, err := s.pace.Route(ev.Key, "selection", err, now); err != nil { // a success ends its stage's run
			failures = append(failures, err, store.SaveExternalInboxProgress(ctx, ev.Key, retry, ev.Plan, false))
			continue
		}
		if tier == ImmediateAction {
			tier = tierAction
			selection.expedite(ev.ReceivedAt)
		}
		ready.selection = selection
		if len(selection.Watches()) > 0 && (watchOnly || tier == tierAction || ev.EntityState.IsTerminal()) {
			if retry, err := s.pace.Route(ev.Key, "watch", s.Watches(ctx, now, ev, selection.Watches()), now); err != nil {
				failures = append(failures, err, store.SaveExternalInboxProgress(ctx, ev.Key, retry, ev.Plan, false))
				continue
			}
		}
		if watchOnly {
			failures = append(failures, store.SaveExternalInboxProgress(ctx, ev.Key, now, nil, true))
			continue
		}
		if ResumeExternalPlan(ev.Plan) {
			ready.plan = *ev.Plan
			if tier == tierFYI {
				ready.plan = PassiveExternalPlan(ready.plan)
			}
			failures = append(failures, s.deliverExternalPlan(ctx, store, now, ready))
			continue
		}
		if selection.ReadyAt().After(now) {
			failures = append(failures, store.SaveExternalInboxProgress(ctx, ev.Key, selection.ReadyAt(), nil, false))
			continue
		}
		if plan, ok := DeterministicExternalPlan(ev, selection, tier, tierFYI); ok {
			ready.plan = plan
			failures = append(failures, s.admitExternalPlan(ctx, store, now, ready))
			continue
		}
		// A digest groups events with the same candidates at the selected scope.
		// Realtime ambiguity is resolved independently as soon as it arrives.
		key := ev.Key
		if selection.ReadyAt().After(ev.ReceivedAt) {
			raw, _ := json.Marshal(struct {
				Scope      w.ExternalRef
				At         time.Time
				Candidates []w.ExternalCandidateBrief
			}{selection.Scope(), selection.ReadyAt(), externalBriefs(selection)})
			key = string(raw)
		}
		if len(groups[key]) == 0 {
			groupOrder = append(groupOrder, key)
		}
		groups[key] = append(groups[key], ready)
	}
	for _, key := range groupOrder {
		for group := range slices.Chunk(groups[key], externalInboxBatchSize) {
			if lease != nil {
				if err := store.RenewExternalInboxSweepLease(ctx, lease, ExternalInboxSweepLeaseTTL); err != nil {
					if errors.Is(err, db.ErrConversationLeaseLost) {
						return errors.Join(failures...)
					}
					failures = append(failures, err)
					return errors.Join(failures...)
				}
			}
			failures = append(failures, s.triageExternalInboxBatch(ctx, store, now, group))
		}
	}
	return errors.Join(failures...)
}

func externalBriefs(selection ExternalSelection) []w.ExternalCandidateBrief {
	cands := selection.Candidates()
	briefs := make([]w.ExternalCandidateBrief, 0, len(cands))
	for _, c := range cands {
		briefs = append(briefs, w.ExternalCandidateBrief{ExternalInboxTarget: c.Target(), Title: c.Title(), Scope: c.Scope(), Status: c.Status()})
	}
	return briefs
}

func ExternalUpdateText(work w.ExternalInboxEvent) string {
	if work.Summary == "" || work.Summary == work.Title {
		return work.Title
	}
	return work.Title + "\n" + work.Summary
}

func (s *externalDispatcher) triageExternalInboxBatch(ctx context.Context, store ExternalDispatchStore, now time.Time, group []externalInboxReady) error {
	input := w.ExternalTriageInput{Candidates: externalBriefs(group[0].selection)}
	for _, ev := range group {
		input.Summaries = append(input.Summaries, ExternalUpdateText(ev.work.ExternalInboxEvent))
	}
	tctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	verdicts, err := s.Triage(tctx, input)
	cancel()
	if err == nil && len(verdicts) != len(group) {
		err = ErrExternalVerdict
	}
	if err != nil {
		failures := []error{err}
		for _, ev := range group {
			failures = append(failures, store.SaveExternalInboxProgress(ctx, ev.work.Key, s.pace.RouteRetry(ev.work.Key, "triage", err, now), nil, false))
		}
		return errors.Join(failures...)
	}
	cfg, err := s.Visibility(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for i, ev := range group {
		_, _ = s.pace.Route(ev.work.Key, "triage", nil, now) // answered: a later triage failure starts again from the least wait
		tier, err := s.Gate(ctx, ev.work, cfg)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if tier == tierNoise {
			failures = append(failures, store.SaveExternalInboxProgress(ctx, ev.work.Key, now, nil, true))
			continue
		}
		if tier == TerminalWatchOnly {
			selWork := ev.work
			selWork.WatchOnly = true
			sel, err := s.Select(ctx, selWork)
			if retry, err := s.pace.Route(ev.work.Key, "terminal selection", err, now); err != nil {
				failures = append(failures, err, store.SaveExternalInboxProgress(ctx, ev.work.Key, retry, ev.work.Plan, false))
				continue
			}
			if len(sel.Watches()) > 0 {
				if retry, err := s.pace.Route(ev.work.Key, "terminal watch", s.Watches(ctx, now, ev.work, sel.Watches()), now); err != nil {
					failures = append(failures, err, store.SaveExternalInboxProgress(ctx, ev.work.Key, retry, ev.work.Plan, false))
					continue
				}
			}
			failures = append(failures, store.SaveExternalInboxProgress(ctx, ev.work.Key, now, nil, true))
			continue
		}
		v := verdicts[i]
		plan, err := ExternalPlanFromVerdict(ev.work, ev.selection, v.Disposition, v.Owner, v.FYI)
		if retry, err := s.pace.Route(ev.work.Key, "plan", err, now); err != nil {
			failures = append(failures, err, store.SaveExternalInboxProgress(ctx, ev.work.Key, retry, nil, false))
			continue
		}
		// Policy and visibility can change while the model is answering.
		ev.selection, err = s.Select(ctx, ev.work)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if tier == ImmediateAction {
			ev.selection.expedite(ev.work.ReceivedAt)
		}
		switch {
		case tier == tierFYI:
			plan = PassiveExternalPlan(plan)
		case v.Disposition == "ignore":
			tier = tierNoise
		case plan.Owner != nil && ev.selection.DeliveryRoute(*plan.Owner) == w.ExternalDeliverySupervisorFirst:
			// Delivery resolves the actual supervisor before starting the review.
			tier = ""
		case v.Disposition == "new", plan.Owner != nil:
			tier = tierAction
		default:
			tier = tierFYI
		}
		if tier != "" {
			if err := s.Classify(ctx, ev.work, tier); err != nil {
				failures = append(failures, err)
				continue
			}
		}
		if (tier == tierAction || plan.Owner != nil || ev.work.EntityState.IsTerminal()) && len(ev.selection.Watches()) > 0 {
			if retry, err := s.pace.Route(ev.work.Key, "action watch", s.Watches(ctx, now, ev.work, ev.selection.Watches()), now); err != nil {
				failures = append(failures, err, store.SaveExternalInboxProgress(ctx, ev.work.Key, retry, nil, false))
				continue
			}
		}
		ev.plan = plan
		failures = append(failures, s.admitExternalPlan(ctx, store, now, ev))
	}
	return errors.Join(failures...)
}

func (s *externalDispatcher) admitExternalPlan(ctx context.Context, store ExternalDispatchStore, now time.Time, ev externalInboxReady) error {
	ev.plan.Admitted = true
	if ev.plan.Owner != nil && ev.work.ManualTask == "" {
		if retry, err := s.pace.Route(ev.work.Key, "owner", s.coalesceExternalOwner(ctx, store, &ev), now); err != nil {
			return errors.Join(err, store.SaveExternalInboxProgress(ctx, ev.work.Key, retry, nil, false))
		}
	}
	if err := store.SaveExternalInboxProgress(ctx, ev.work.Key, now, &ev.plan, false); err != nil {
		return err
	}
	return s.deliverExternalPlan(ctx, store, now, ev)
}

// coalesceExternalOwner chooses the existing owner before reserving any new
// execution. A changed binding cannot send to a now unauthorized owner or
// start another task while the existing one still owns the object.
func (s *externalDispatcher) coalesceExternalOwner(ctx context.Context, store ExternalDispatchStore, ev *externalInboxReady) error {
	owners, err := store.RecentExternalInboxOwners(ctx, ev.work.Ref, ev.work.Key)
	if err != nil {
		return err
	}
	for _, prior := range owners {
		if !s.Active(ctx, prior) {
			continue
		}
		cands := ev.selection.Candidates()
		i := slices.IndexFunc(cands, func(candidate ExternalCandidate) bool {
			return candidate.Target() == prior.Scope && candidate.Owner()
		})
		if i < 0 {
			ev.plan.Ask = true
			ev.plan.Owner = nil
			return nil
		}
		coalesced := cands[i].Recipient()
		coalesced.Target = prior.Target
		if prior.AutoTodo && !prior.Delivered {
			coalesced.AutoTodo = !s.TodoExists(prior.Target.ID)
		}
		ev.plan.FYI = slices.DeleteFunc(ev.plan.FYI, func(fyi w.ExternalInboxDelivery) bool {
			return fyi.Target == coalesced.Target || fyi.Target == coalesced.Scope
		})
		ev.plan.Owner = &coalesced
		return nil
	}
	return nil
}

func (s *externalDispatcher) deliverExternalPlan(ctx context.Context, store ExternalDispatchStore, now time.Time, ev externalInboxReady) error {
	plan := &ev.plan
	when := time.Time{}
	waitFor := func(at time.Time) {
		if when.IsZero() || at.Before(when) {
			when = at
		}
	}
	save := func() error { return store.SaveExternalInboxProgress(ctx, ev.work.Key, now, plan, false) }
	retry := func(at time.Time, err error) error { // each delivery done ends the deliveries' run of failures (Route)
		return errors.Join(err, store.SaveExternalInboxProgress(ctx, ev.work.Key, at, plan, false))
	}
	if owner := plan.Owner; owner != nil && !owner.Delivered {
		at, allowed := ev.selection.DeliveryTime(*owner, true)
		switch {
		case !allowed:
			plan.Owner = nil
		case at.After(now):
			waitFor(at)
		default:
			if at, err := s.pace.Route(ev.work.Key, "deliver", s.SendOwner(ctx, ev.work, owner, ev.selection.DeliveryRoute(*owner), save), now); err != nil {
				return retry(at, err)
			}
			owner.Delivered = true
			if err := save(); err != nil {
				return err
			}
		}
	}
	for i := range plan.FYI {
		fyi := &plan.FYI[i]
		if fyi.Delivered {
			continue
		}
		at, allowed := ev.selection.DeliveryTime(*fyi, false)
		if !allowed {
			continue
		}
		if at.After(now) {
			waitFor(at)
			continue
		}
		if at, err := s.pace.Route(ev.work.Key, "deliver", s.RecordFYI(ctx, ev.work, *fyi), now); err != nil {
			return retry(at, err)
		}
		fyi.Delivered = true
	}
	if plan.Ask && !ev.selection.ReadyAt().IsZero() {
		at := ev.selection.ReadyAt()
		if at.After(now) {
			waitFor(at)
		} else if at, err := s.pace.Route(ev.work.Key, "deliver", s.OfferTodo(ctx, ev.work), now); err != nil {
			return retry(at, err)
		} else {
			plan.Ask = false
		}
	}
	return store.SaveExternalInboxProgress(ctx, ev.work.Key, when, plan, when.IsZero())
}

const externalInboxSweepInterval = 15 * time.Second

// RunExternalInbox wakes on a committed source event or a periodic deadline.
func RunExternalInbox(ctx context.Context, wake <-chan struct{}, sweep func(context.Context, time.Time) error,
	prune func(context.Context), logf func(string, ...any)) {
	tick := time.NewTicker(externalInboxSweepInterval)
	defer tick.Stop()
	eventExpiry := time.NewTicker(time.Hour)
	defer eventExpiry.Stop()
	prune(ctx)
	for {
		cctx, stop := context.WithTimeout(ctx, 90*time.Second)
		if err := sweep(cctx, triagepace.Now()); err != nil && cctx.Err() == nil {
			logf("inbox: external routing: %v", err)
		}
		stop()
		select {
		case <-ctx.Done():
			return
		case <-wake:
		case <-tick.C:
		case <-eventExpiry.C:
			prune(ctx)
		}
	}
}

type ExternalSweepStore interface {
	ExternalDispatchStore
	AcquireExternalInboxSweepLease(context.Context, string, time.Duration) (*db.ManagerBackgroundLease, error)
	ReleaseExternalInboxSweepLease(context.Context, *db.ManagerBackgroundLease) error
}

// SweepExternalInbox takes a lease only when the outbox has ready work.
func SweepExternalInbox(ctx context.Context, host ExternalDispatchHost, store ExternalSweepStore, pace *triagepace.Book, owner string, now time.Time) error {
	work, err := store.ReadyExternalInboxEvents(ctx, now, 1)
	if err != nil || len(work) == 0 {
		return err
	}
	lease, err := store.AcquireExternalInboxSweepLease(ctx, owner, ExternalInboxSweepLeaseTTL)
	if err != nil || lease == nil {
		return err
	}
	defer func() {
		relCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_ = store.ReleaseExternalInboxSweepLease(relCtx, lease)
	}()
	return DispatchExternalInbox(ctx, host, store, pace, lease, now)
}
