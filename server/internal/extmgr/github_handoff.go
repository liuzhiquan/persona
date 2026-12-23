package extmgr

import (
	"bytes"
	"encoding/json"
	"io"
	"reflect"
	"slices"

	"github.com/nwverse/persona/sdk/go/wire"
	"github.com/nwverse/persona/server/internal/connectorwire"
	"github.com/nwverse/persona/server/internal/extension"
)

// githubHandoffID is the reserved GitHub installation and connector id. The
// manifest contract keeps the literal here rather than depending on the
// module's wire package.
const githubHandoffID = "github"

// githubCILogHost is the one destination the A2 top-level GitHub package adds
// for signed CI-log downloads. It is not part of the legacy built-in's grant:
// the owner sees it in the upgrade consent and the automatic-upgrade path
// stays at needs-consent until the owner approves the new digest.
const githubCILogHost = "*.blob.core.windows.net"

var githubLegacyCapabilities = []string{
	"actions", "archive", "catalog", "events", "inbox", "login", "machines",
	"options", "recall", "settle", "status", "threads", "tools",
}

var githubA2Capabilities = slices.Sorted(slices.Values(append(slices.Clone(githubLegacyCapabilities), "fallback")))

// githubKinds is the exact inbox kind order of the approved connector.
var githubKinds = []string{"review_requested", "mention", "team_mention", "assign", "author", "ci_failed"}

// githubConnectorIdentity is every connector field the two approved GitHub
// manifests share. Capabilities and kind_descriptions are compared separately
// because the A2 package adds fallback and model-facing kind descriptions.
func githubConnectorIdentity() extension.ConnectorItem {
	return extension.ConnectorItem{
		ID:    githubHandoffID,
		Name:  "GitHub",
		Hosts: []string{"github.com"},
		Unlisted: []string{
			"github_ci_snapshot_v1",
		},
		VisibleWrites: []connectorwire.VisibleWritePolicy{
			{
				Action:            "github_comment",
				Audience:          connectorwire.VisibleWriteAudienceHumanExternal,
				Format:            connectorwire.VisibleWriteFormatMarkdown,
				VisibleTextFields: []string{"body"},
			},
			{
				Action:            "github_review",
				Audience:          connectorwire.VisibleWriteAudienceHumanExternal,
				Format:            connectorwire.VisibleWriteFormatMarkdown,
				VisibleTextFields: []string{"body"},
			},
		},
		Autolinks: []string{"#"},
		Kinds:     slices.Clone(githubKinds),
	}
}

func githubLegacyNetwork() []string {
	return []string{"api.github.com", "avatars.githubusercontent.com", "github.com", "*.actions.githubusercontent.com"}
}

func githubA2Network() []string {
	return append(githubLegacyNetwork(), githubCILogHost)
}

func githubNavPage() extension.UIItem {
	return extension.UIItem{ID: githubHandoffID, Title: "GitHub", Placement: wire.PlacementNavPage, Icon: "pull_request"}
}

func githubTodayCard() extension.UIItem {
	return extension.UIItem{ID: "github-today", Title: "GitHub", Placement: wire.PlacementOverviewCard, Opens: githubHandoffID}
}

// githubHandoff admits a complete approved manifest: the legacy built-in /
// compatible package, or the A2 top-level package with its two UI contributions.
func githubHandoff(m *extension.Manifest) bool {
	return githubHandoffManifest(m, true)
}

// githubHandoffActive admits the effective manifest after the owner switched
// contributions off. Disabled UI cards disappear from Manifest while Full
// keeps the approved identity; the connector itself must remain present.
func githubHandoffActive(m *extension.Manifest) bool {
	return githubHandoffManifest(m, false)
}

func githubHandoffManifest(m *extension.Manifest, complete bool) bool {
	if m == nil || m.ID != githubHandoffID || m.Runtime == nil || !m.Runtime.SpeaksRPC() || m.Runtime.HTTP ||
		m.Runtime.IsDeno() || m.Node != nil || len(m.Secrets) != 0 || len(m.HostIntegrations) != 0 ||
		len(m.Tools) != 0 || m.Auth != nil {
		return false
	}
	rawConnectors, ok := m.Contributes["connectors"]
	if !ok {
		return false
	}
	var connectors []extension.ConnectorItem
	if err := decodeGitHubContribution(rawConnectors, &connectors); err != nil || len(connectors) != 1 {
		return false
	}
	a2, ok := githubConnectorShape(connectors[0])
	if !ok || !githubContributionPoints(m, a2, complete) || !githubPermissionShape(m, a2) {
		return false
	}
	if connectors[0].SendsAsUser || len(connectors[0].WritePolicies) != 0 || len(connectors[0].ArchiveSources) != 0 {
		return false
	}
	return true
}

func decodeGitHubContribution(raw json.RawMessage, out any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return io.ErrUnexpectedEOF
	}
	return nil
}

// githubConnectorShape compares the whole connector, not only its capability
// list. The only tolerated differences from the shared identity are the
// closed capability set and descriptions for the six declared inbox kinds.
func githubConnectorShape(c extension.ConnectorItem) (a2 bool, ok bool) {
	caps := slices.Sorted(slices.Values(c.Capabilities))
	switch {
	case slices.Equal(caps, githubLegacyCapabilities):
		a2 = false
	case slices.Equal(caps, githubA2Capabilities):
		a2 = true
	default:
		return false, false
	}
	if !a2 && len(c.KindDescriptions) != 0 {
		return false, false
	}
	for kind := range c.KindDescriptions {
		if !slices.Contains(githubKinds, kind) {
			return false, false
		}
	}
	c.Capabilities = nil
	c.KindDescriptions = nil
	if !reflect.DeepEqual(c, githubConnectorIdentity()) {
		return false, false
	}
	return a2, true
}

func githubContributionPoints(m *extension.Manifest, a2, complete bool) bool {
	for point := range m.Contributes {
		switch point {
		case "connectors":
		case "ui":
			if !a2 {
				return false
			}
		default:
			return false
		}
	}
	rawUI, hasUI := m.Contributes["ui"]
	if !a2 {
		return !hasUI && (!complete || len(m.Contributes) == 1)
	}
	if complete && (!hasUI || len(m.Contributes) != 2) {
		return false
	}
	var items []extension.UIItem
	if hasUI {
		if err := decodeGitHubContribution(rawUI, &items); err != nil {
			return false
		}
	}
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		var expected extension.UIItem
		switch item.ID {
		case githubHandoffID:
			expected = githubNavPage()
		case "github-today":
			expected = githubTodayCard()
		default:
			return false
		}
		if seen[item.ID] || !reflect.DeepEqual(item, expected) {
			return false
		}
		seen[item.ID] = true
	}
	return !complete || len(items) == 2 && seen[githubHandoffID] && seen["github-today"]
}

func githubPermissionShape(m *extension.Manifest, a2 bool) bool {
	network := githubLegacyNetwork()
	if a2 {
		network = githubA2Network()
	}
	if !m.Permissions.GhLogin {
		return false
	}
	allowed := extension.Permissions{GhLogin: true, Network: network}
	return allowed.Covers(m.Permissions)
}

// githubHandoffUpgrade compares the installed full manifest with the proposed
// one. Legacy packages must stay byte-for-byte equivalent in their connector
// declaration. An A2 successor may add only fallback and descriptions for the
// six known kinds; every other connector field still has to match the installed
// contract and the approved identity above.
func githubHandoffUpgrade(old, next *extension.Manifest) bool {
	if old == nil || !githubHandoff(next) {
		return false
	}
	oldConnectors := old.Connectors()
	if len(oldConnectors) != 1 {
		return false
	}
	oldA2, ok := githubConnectorShape(oldConnectors[0])
	if !ok {
		return false
	}
	nextConnectors := next.Connectors()
	if len(nextConnectors) != 1 {
		return false
	}
	nextA2, ok := githubConnectorShape(nextConnectors[0])
	if !ok || oldA2 && !nextA2 {
		return false
	}
	before, after := oldConnectors[0], nextConnectors[0]
	before.Capabilities, after.Capabilities = nil, nil
	before.KindDescriptions, after.KindDescriptions = nil, nil
	return reflect.DeepEqual(before, after)
}

// githubGrantAllows separates the one approved A2 permission increment from
// the permissions the owner already granted. A first legacy-to-A2 handoff may
// lack only the CI-log host, which the preview then shows as new and the owner
// confirms through the digest. Every base permission, and every permission an
// already-A2 installation previously asked for, must still be covered: an
// owner who revoked one never has it silently restored by an upgrade.
func githubGrantAllows(old *extension.Extension, next *extension.Manifest) bool {
	if old == nil || next == nil {
		return false
	}
	before := old.Full
	if before == nil {
		before = old.Manifest
	}
	if before == nil {
		return false
	}
	required := next.Permissions
	if !slices.Contains(before.Permissions.Network, githubCILogHost) {
		required.Network = slices.DeleteFunc(slices.Clone(required.Network), func(host string) bool {
			return host == githubCILogHost
		})
	}
	return old.Record.Granted.Covers(required)
}

// The connector id owns the historical sealed login, even on a build
// without the module. Another extension cannot claim it by contribution.
func claimsGitHub(m *extension.Manifest) bool {
	return m != nil && (m.ID == githubHandoffID || slices.Contains(m.Items("connectors"), githubHandoffID))
}

func (h *Manager) trustedGitHub(rec extension.Record, m *extension.Manifest) bool {
	if rec.ID != githubHandoffID || rec.Remote != nil || !githubHandoffActive(m) || !rec.Granted.Covers(m.Permissions) {
		return false
	}
	if rec.Source == extension.SourceBuiltin {
		return rec.UsesPublicRuntime()
	}
	return h.signedOfficialPackage(rec)
}
