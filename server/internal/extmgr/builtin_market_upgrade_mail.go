package extmgr

import (
	"context"
	"errors"
	"reflect"
	"slices"

	"github.com/nwverse/persona/server/internal/connector"
	"github.com/nwverse/persona/server/internal/extension"
)

const mailID = "mail"

// Reserve both the installation and connector names, including in a build
// without the embedded program. Neither name grants access to a mailbox.
func claimsMail(m *extension.Manifest) bool {
	return m.ID == mailID || slices.Contains(m.Items("connectors"), mailID)
}

func mailHandoff(m *extension.Manifest) bool {
	if m == nil || m.ID != mailID || !m.Runtime.SpeaksRPC() || m.Runtime.HTTP || m.Runtime.IsDeno() || m.Node != nil || len(m.Contributes) != 1 {
		return false
	}
	items := m.Connectors()
	if len(items) != 1 || items[0].ID != mailID || items[0].SendsAsUser {
		return false
	}
	allowed := extension.Permissions{Network: []string{"oauth2.googleapis.com", "gmail.googleapis.com", "login.microsoftonline.com", "imap.gmail.com", "smtp.gmail.com", "outlook.office365.com", "smtp.office365.com"}}
	return reflect.DeepEqual(connectorManifest(items[0]), mailManifest()) && allowed.Covers(m.Permissions) && len(m.Secrets) == 0 && len(m.HostIntegrations) == 0 && len(m.Tools) == 0 && m.Auth == nil
}

// trustedMail is the runtime admission gate. It deliberately does not imply access to the legacy global tables:
// a fresh official package may run with its installation-scoped store, while mailLegacyHistory decides whether
// the old rows are visible. The caller's snapshot must still be the exact active installation.
func (h *Manager) trustedMail(ctx context.Context, p *extension.Extension) bool {
	if h == nil || h.extensions == nil || h.extensions.reg == nil || p == nil || p.Record.ID != mailID {
		return false
	}
	current := h.extensions.reg.SnapshotExact(p.Record.ID)
	if !sameExtensionRevision(current, p) || current.Record.StorageKey() != p.Record.StorageKey() ||
		current.Record.Source != p.Record.Source || current.Record.Origin != p.Record.Origin ||
		current.Record.MarketKey != p.Record.MarketKey || current.Record.BuiltinPredecessor != p.Record.BuiltinPredecessor ||
		current.Record.LegacyDataOwner != p.Record.LegacyDataOwner || !reflect.DeepEqual(current.Record.Granted, p.Record.Granted) {
		return false
	}
	if !p.Record.Enabled || p.Problem != "" || p.PendingBuiltin != nil || p.Record.Remote != nil ||
		p.Full == nil || p.Manifest == nil || p.Full.ID != mailID || p.Full.Version != p.Record.Version {
		return false
	}
	if !h.modules().On(mailID) || h.extensions.reg.ModuleHeld(mailID) {
		return false
	}
	// Both the installed contract and the effective contributions must be intact; switching the connector off
	// withdraws runtime admission even while the rest of the package remains installed.
	if !mailHandoff(p.Full) || !mailHandoff(p.Manifest) || !p.Record.Granted.Covers(p.Full.Permissions) {
		return false
	}
	if !h.extensions.reg.ContributionProvider(ctx, p) {
		return false
	}
	switch p.Record.Source {
	case extension.SourceBuiltin:
		return p.Record.UsesPublicRuntime() && !p.Record.InstalledAt.IsZero()
	case extension.SourceInstalled:
		return officialPackage(p.Record, h.signedMarketSpec(ctx))
	default:
		return false
	}
}

// mailLegacyHistory decides whether an already admitted runtime may use the pre-isolation global accounts,
// Microsoft setting, file import and connector secret. The compiled public built-in owns them; an installed
// package needs the durable proof committed by guardHandoff for a real predecessor row. A bare predecessor bit,
// a same-ID package, an in-memory shell or NewInstallation process state never qualifies.
func mailLegacyHistory(p *extension.Extension) bool {
	if p == nil {
		return false
	}
	if p.Record.Source == extension.SourceBuiltin {
		return p.Record.TrustedBuiltin()
	}
	return p.Record.VerifiedLegacyDataOwner()
}

// mailConnectorSecrets withholds the legacy global connector secret store from a fresh Mail installation. The
// program's connector.secrets.* calls then fail closed at the same proc boundary as every other unbound secret.
func mailConnectorSecrets(connectorID string, p *extension.Extension, secrets connector.Secrets) connector.Secrets {
	if connectorID == mailID && !mailLegacyHistory(p) {
		return nil
	}
	return secrets
}

// mailKnowledgeBase keeps archive and item writes available for a fresh installation but withholds the read methods
// that return earlier conversations, pending posts and their historical cursors. Those belong to the legacy owner.
func mailKnowledgeBase(connectorID string, p *extension.Extension, kb connector.KnowledgeBase) connector.KnowledgeBase {
	if connectorID != mailID || mailLegacyHistory(p) || kb == nil {
		return kb
	}
	return mailWriteOnlyKnowledgeBase{KnowledgeBase: kb}
}

type mailWriteOnlyKnowledgeBase struct {
	connector.KnowledgeBase
}

func (mailWriteOnlyKnowledgeBase) PendingPosts(context.Context, int) ([]connector.PendingPost, error) {
	return nil, errors.New("mail: historical pending posts are unavailable to this installation")
}

func (mailWriteOnlyKnowledgeBase) ArchivedChats(context.Context, string) ([]connector.ArchivedChat, error) {
	return nil, errors.New("mail: historical archived chats are unavailable to this installation")
}
