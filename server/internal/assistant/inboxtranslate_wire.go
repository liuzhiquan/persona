package assistant

import (
	"context"
	"sort"
	"time"

	"github.com/nwverse/persona/server/internal/assistant/inboxtranslate"
	"github.com/nwverse/persona/server/internal/assistant/models"
	"github.com/nwverse/persona/server/internal/assistant/platform"
	"github.com/nwverse/persona/server/internal/assistantwire"
)

// Translation's component host and book-locked pass; the component is created on first use and a literal test Service starts with none.
// Jobs are immutable snapshots; sameMailVersion and translateJobAllowed recheck the live item, mail version and visibility, passing the stored item so a deletion cannot drop its quarantine marker. The host's s field follows platform_host.go.
func (s *Service) inboxtranslate() *inboxtranslate.Component {
	if c := s.inbox.translation.Load(); c != nil {
		return c
	}
	s.inbox.translation.CompareAndSwap(nil, inboxtranslate.New(inboxtranslateHost{s, s, s}))
	return s.inbox.translation.Load()
}

type inboxtranslateHost struct {
	platform.Base
	platform.Routes
	s *Service
}

var _ inboxtranslate.Host = inboxtranslateHost{}

func (h inboxtranslateHost) MailBody(ctx context.Context, ref assistantwire.InboxMailRef) (assistantwire.InboxMailMessage, error) {
	return h.s.inboxMailBody(ctx, ref)
}
func (h inboxtranslateHost) ModelJSON(ctx context.Context, purpose string, system string, input string, maxTokens int, out any) error {
	return h.s.inboxModelJSON(ctx, purpose, system, input, maxTokens, out)
}
func (h inboxtranslateHost) Models() *models.Component { return h.s.models() }

type InboxTranslation = assistantwire.InboxTranslation

type translateJob struct {
	id, source, target, account, mailbox, last string
	updatedAt                                  time.Time
	generation, uid                            uint32
}

func (j translateJob) sameMailVersion(it *InboxItem) bool {
	return it != nil && it.open() && it.Source == j.source && it.Last == j.last && it.BodyOf == j.last && it.UpdatedAt.Equal(j.updatedAt) && it.Mail != nil && it.Mail.AccountID == j.account && it.Mail.Mailbox == j.mailbox && it.Mail.Generation == j.generation && len(it.Mail.UIDs) > 0 && it.Mail.UIDs[len(it.Mail.UIDs)-1] == j.uid
}

func (s *Service) translateJobAllowed(ctx context.Context, j translateJob) (bool, error) {
	s.inbox.mu.Lock()
	it := s.inbox.items[j.id]
	current := j.sameMailVersion(it) && !it.VisibilityExcluded
	s.inbox.mu.Unlock()
	if !current {
		return false, nil
	}
	return s.inboxVisibilityModelAllowed(ctx, it)
}

// translateInbox translates what needs it, in the background, one pass at a time.
func (s *Service) translateInbox(ctx context.Context) {
	// Like triageInbox: the pass outlives the caller, since a pull to refresh answers before it is done.
	ctx = context.WithoutCancel(ctx)
	if v, _ := s.settingsLastGood(ctx); !inboxTranslateEnabledOf(v) {
		return
	}
	targets := s.inboxConfig(ctx).Translate
	if len(targets) == 0 {
		return
	}
	fingerprint, err := s.inboxtranslate().Fingerprint(ctx)
	b := &s.inbox
	if err != nil || !b.translating.TryLock() {
		return
	}
	b.mu.Lock()
	var jobs []translateJob
	for _, it := range b.items {
		if it.Mail == nil || len(it.Mail.UIDs) == 0 {
			continue
		}
		m := it.Mail
		for _, t := range targets {
			if !inboxtranslate.MailPassCandidate(true, it.open(), len(m.UIDs), it.BodyOf == it.Last,
				it.Translations[t], it.Last, fingerprint, it.Title+"\n"+it.Preview, t) {
				continue
			}
			jobs = append(jobs, translateJob{id: it.ID, source: it.Source, target: t, account: m.AccountID, mailbox: m.Mailbox, last: it.Last, updatedAt: it.UpdatedAt, generation: m.Generation, uid: m.UIDs[len(m.UIDs)-1]})
		}
	}
	b.mu.Unlock()
	if len(jobs) == 0 {
		b.translating.Unlock()
		return
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].updatedAt.After(jobs[j].updatedAt) }) // newest first
	go func() {
		defer b.translating.Unlock()
		for _, j := range jobs {
			if ctx.Err() != nil {
				return
			}
			if v, _ := s.settingsLastGood(ctx); !inboxTranslateEnabledOf(v) {
				return
			}
			if allowed, err := s.translateJobAllowed(ctx, j); err != nil {
				s.logf("inbox: translate %s: chat visibility: %v", j.id, err)
				return
			} else if !allowed {
				continue
			}
			t, err := s.inboxtranslate().MailFresh(ctx, assistantwire.InboxMailRef{AccountID: j.account, UID: j.uid, Mailbox: j.mailbox}, j.target, fingerprint)
			if err != nil {
				if paused, _ := modelPaused(err); paused {
					return
				}
				s.logf("inbox: translate %s into %s: %v", j.id, j.target, err)
				continue
			}
			if b.trHook != nil {
				b.trHook()
			}
			if v, _ := s.settingsLastGood(ctx); !inboxTranslateEnabledOf(v) {
				return
			}
			if allowed, err := s.translateJobAllowed(ctx, j); err != nil {
				s.logf("inbox: translate %s: chat visibility: %v", j.id, err)
				return
			} else if !allowed {
				continue
			}
			b.mu.Lock()
			cur := b.items[j.id]
			if !j.sameMailVersion(cur) || cur.VisibilityExcluded {
				b.mu.Unlock()
				continue
			}
			w := beginWrite(cur)
			if cur.Translations == nil {
				cur.Translations = map[string]*InboxTranslation{}
			}
			cur.Translations[j.target] = &InboxTranslation{Subject: t.Subject, Preview: clip(oneLine(t.Text), 200), Text: t.Text,
				Clipped: t.Clipped, Of: j.last, ModelFingerprint: t.ModelFingerprint}
			b.settle(w)
			b.mu.Unlock()
			// Undone (#4981), the item holds what its row does: the next pass makes this one again, from the cache.
			s.saveWrites(ctx, []*inboxWrite{w}, "its translation")
		}
	}()
}

func (h inboxtranslateHost) StoredMailTranslation(ctx context.Context, ref assistantwire.InboxMailRef, target, fingerprint string) (inboxtranslate.MailTranslation, bool) {
	if h.s.inboxReady(ctx) != nil {
		return inboxtranslate.MailTranslation{}, false
	}
	b := &h.s.inbox
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, it := range b.items {
		m := it.Mail
		if t := it.Translations[target]; m != nil && m.folderKey() == assistantwire.MailFolderKey(ref.AccountID, ref.Mailbox) && len(m.UIDs) > 0 &&
			m.UIDs[len(m.UIDs)-1] == ref.UID && t != nil && t.Of == it.Last && t.Text != "" && t.ModelFingerprint == fingerprint {
			return inboxtranslate.MailTranslation{Subject: t.Subject, Text: t.Text, Clipped: t.Clipped, ModelFingerprint: fingerprint}, true
		}
	}
	return inboxtranslate.MailTranslation{}, false
}

func (h inboxtranslateHost) MailGeneration(folder string) uint32 {
	h.s.inbox.mu.Lock()
	defer h.s.inbox.mu.Unlock()
	return h.s.inbox.mailBaselines[folder+"#e"]
}
