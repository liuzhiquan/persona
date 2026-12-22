package extmgr

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/nwverse/persona/server/internal/extension"
	"github.com/nwverse/persona/server/internal/extension/host"
	"github.com/nwverse/persona/server/internal/i18n"
	"github.com/nwverse/persona/server/internal/imessagewire"
)

// The built-in extension Messages (#1830 step 6, docs/plans/plan-extensions.md "How iMessage uses it"): which Mac's Messages
// the connector imessage reads, picked in Settings › Extensions › Messages instead of manager.json's imessage.machine. The
// connector is the one it always was (its id, inbox, knowledge base, "Hand to Persona", "Delete data"); only where its
// Mac comes from changed:
//
//   - the extension on with a Mac picked: that Mac;
//   - else manager.json's imessage.machine until the untouched built-in shell is migrated;
//   - else no connector.
//
// hub.json's value moves into the extension once (migrateIMessage), marked so a Mac the user turns off later is not
// put back. An owner-off row stays off even if that marker write fails; a move that cannot be made for an untouched
// row is logged and the connector goes on with hub.json's, so migration trouble alone does not cut iMessage off.
// The Mac's node answers over plugin.node.call {id: imessage} when it says it has the built-in program, by the old
// connector.* names when it does not (Machine.callBuiltinProgram).

const imessageExtensionID = imessagewire.ID

// imessageMigratedKey marks manager.json's imessage.machine moved into the extension (or found nothing to move).
const imessageMigratedKey = "imessage.migrated_to_extension"

// imessageConfigSchema is the settings form's canonical (English) schema; imessageTranslations supplies the
// zh-Hans/ja field titles and descriptions through the extension L10n mechanism.
func imessageConfigSchema() json.RawMessage {
	ct := func(key string) string { return i18n.T(i18n.En, "hub-imessage_extension.cfg_"+key) }
	return json.RawMessage(`{"type":"object","properties":{"machines":{"type":"array","title":` + jsonString(ct("machines_title")) +
		`,"description":` + jsonString(ct("machines_description")) +
		`,"items":{"type":"string","format":"machine","x-os":["darwin"]},"uniqueItems":true,"maxItems":1}}}`)
}

// Keep the installed settings, translations and node.command=builtin contract.
// The Manager command and connector contribution come from the standard program.
// The embedded reader needs neither package installation nor a new hub grant.
func addIMessageBuiltin(reg *extension.Registry, m *extension.Manifest) error {
	if !builtinHandoffShape(imessagewire.ID, m) {
		return errors.New("invalid Messages connector manifest")
	}
	m.Node = builtinNode("machines")
	m.Permissions = extension.Permissions{}
	m.Name = i18n.T(i18n.En, "hub-imessage_extension.manifest_name")
	m.Description = i18n.T(i18n.En, "hub-imessage_extension.manifest_description")
	m.Configuration = imessageConfigSchema()
	return reg.AddBuiltinTranslated(m, "", false, imessageTranslations())
}

// imessageTranslations are the manifest's name, description and settings-form text in every language but English.
func imessageTranslations() extension.Translations {
	out := extension.Translations{}
	for _, l := range []i18n.Lang{i18n.ZhHans, i18n.Ja} {
		t := func(key string) string { return i18n.T(l, "hub-imessage_extension."+key) }
		ct := func(key string) string { return i18n.T(l, "hub-imessage_extension.cfg_"+key) }
		out[l] = &extension.Translation{
			Name:        t("manifest_name"),
			Description: t("manifest_description"),
			Configuration: map[string]*extension.FieldText{
				"machines": {Title: ct("machines_title"), Description: ct("machines_description")},
			},
		}
	}
	return out
}

func imessageRowPickedMac(row *extension.Extension) string {
	if row == nil {
		return ""
	}
	var cfg struct {
		Machines []string `json:"machines"`
	}
	if json.Unmarshal(row.Record.Config, &cfg) != nil || len(cfg.Machines) != 1 {
		return ""
	}
	return cfg.Machines[0]
}

func (h *Manager) imessageRow() *extension.Extension {
	if h.extensions == nil || h.extensions.reg == nil {
		return nil
	}
	return h.extensions.reg.SnapshotExact(imessageExtensionID)
}

func (h *Manager) imessageMachine(row *extension.Extension) string {
	machine, _ := h.imessageSelection(row)
	return machine
}

// imessageExplicitlyDisabled reports whether a saved built-in row records an owner's switch or settings write while
// off. The untouched shell created at registration has no revision; migrateIMessage may still move the legacy Mac
// into it. Once a revision exists, the off switch is the owner's decision and the migration marker is only a repeat-
// protection optimization, never permission to fall back to manager.json.
func imessageExplicitlyDisabled(row *extension.Extension) bool {
	return row != nil && !row.Record.Enabled && !row.Record.UpdatedAt.IsZero()
}

func (h *Manager) imessageSelection(row *extension.Extension) (machine string, legacy bool) {
	if row != nil && row.Record.Enabled {
		if machine := imessageRowPickedMac(row); machine != "" {
			return machine, false
		}
	}
	if imessageExplicitlyDisabled(row) {
		return "", false
	}
	if row != nil && row.Record.Source != extension.SourceBuiltin || !h.cfg.IMessage.Configured() {
		return "", false
	}
	if h.store != nil {
		var migrated bool
		if _, err := h.store.Setting(context.Background(), imessageMigratedKey, &migrated); err != nil {
			return "", true
		}
		if migrated {
			return "", false
		}
	}
	return h.cfg.IMessage.Machine, true
}

// imessageMigrationMachineID resolves the legacy manager.json choice to one Darwin machine of this hub. An exact
// machine id wins over every alias; without one, the normalized id, name, SSH host and reported hostname may name
// exactly one machine. A missing, ambiguous or non-Darwin match returns "" and the caller keeps reading the old
// choice instead of guessing another Mac.
func (h *Manager) imessageMigrationMachineID(typed string) string {
	type match struct {
		id     string
		system string
	}
	machines := h.machinesNow()
	info := func(m *Machine) match {
		m.mu.Lock()
		defer m.mu.Unlock()
		return match{id: m.config().ID, system: m.info.OS}
	}
	var exact []match
	for _, m := range machines {
		if m.config().ID == typed {
			exact = append(exact, info(m))
		}
	}
	if len(exact) != 0 {
		for _, m := range exact {
			if m.id != exact[0].id || m.system != "darwin" {
				return ""
			}
		}
		return exact[0].id
	}
	key := machineKey(typed)
	var found *match
	for _, m := range machines {
		cfg := m.config()
		m.mu.Lock()
		host, system := m.info.Hostname, m.info.OS
		m.mu.Unlock()
		names := []string{cfg.ID, cfg.Name, cfg.SSHHost, host}
		if !slices.ContainsFunc(names, func(name string) bool { return name != "" && machineKey(name) == key }) {
			continue
		}
		got := match{id: cfg.ID, system: system}
		if found != nil && found.id != got.id {
			return "" // several machines answer to this alias: not this one's to guess
		}
		copy := got
		found = &copy
	}
	if found == nil || found.system != "darwin" {
		return ""
	}
	return found.id
}

// migrateIMessage moves manager.json's imessage.machine into the extension once. The configuration and the enabled
// switch commit in one registry write at the row revision read here, so a crash or a failed write cannot leave a
// saved Mac that a later start mistakes for the owner's own choice while the extension is still off. The migrated
// marker is only a repeat-protection optimization: after a lost marker write, the committed enabled row is recognized
// as already selected and is never switched again. A row the owner already saved or switched off is left alone.
func (h *Manager) migrateIMessage(ctx context.Context) {
	im := h.cfg.IMessage
	if !im.Configured() || h.store == nil || h.extensions == nil || h.extensions.reg == nil {
		return
	}
	var done bool
	ok, err := h.store.Setting(ctx, imessageMigratedKey, &done)
	if err != nil {
		h.logf("imessage: reading the migration marker failed; keeping manager.json's choice: %v", err)
		return
	}
	if ok && done {
		return
	}
	reg := h.extensions.reg
	p := h.imessageRow()
	if p == nil || p.Record.Source != extension.SourceBuiltin || p.Problem != "" {
		return
	}
	if imessageRowPickedMac(p) != "" {
		// The owner picked one (or the atomic migration already committed): that choice stands, and a disabled row
		// stays disabled. Only the idempotent marker is left to write.
		if err := h.store.PutSetting(ctx, imessageMigratedKey, true); err != nil {
			h.logf("imessage: marking the move done: %v", err)
		}
		return
	}
	if imessageExplicitlyDisabled(p) {
		// A row with a saved revision and no Mac was already touched by its owner (including an explicit off switch).
		// Never turn it on from the legacy value. Mark this settled so later starts do not reconsider it; selection
		// keeps it off even if this marker write fails.
		if err := h.store.PutSetting(ctx, imessageMigratedKey, true); err != nil {
			h.logf("imessage: marking the owner's switch settled: %v", err)
		}
		return
	}
	id := h.imessageMigrationMachineID(im.Machine)
	if id == "" {
		h.logf("imessage: manager.json's imessage.machine does not identify exactly one Darwin machine of this hub; 信息 reads it from manager.json")
		return
	}
	raw, _ := json.Marshal(map[string]any{"machines": []string{id}})
	_, revision := reg.ConfigSnapshot(p)
	if _, err := reg.SaveConfigAndEnable(ctx, imessageExtensionID, raw, "hub", revision); err != nil {
		h.logf("imessage: moving manager.json's machine into 设置 › 扩展 › 信息: %v; 信息 reads it from manager.json", err)
		return
	}
	if err := h.store.PutSetting(ctx, imessageMigratedKey, true); err != nil {
		h.logf("imessage: marking the move done: %v", err)
	}
	h.logf("imessage: manager.json's imessage.machine moved to 设置 › 扩展 › 信息 (manager.json's is read-only now)")
}

// retireIMessage runs under the runtime and settings locks. Keep the old slot
// visible for Registry.Replace, but stop its workers and join outstanding reads
// before switching the package, the Mac or the archive writer.
func (h *Manager) retireIMessage(ctx context.Context) error {
	const id = imessageExtensionID
	previous := h.imessageProvider.Load()
	if previous == nil && h.connectors.Get(id) == nil {
		return nil
	}
	h.imessageArchive.revoke()
	h.imessageEpoch.Add(1)
	h.replaceIMessageProviderLocked(nil)
	// Stopping the RPC process cancels its node calls. Join already admitted
	// reads first so cancellation cannot look like a completed drain.
	h.imessageReads.Lock()
	h.imessageReads.Unlock()
	ch := h.connectorChange(id)
	ch.mu.Lock()
	h.imessageMarkHostOffLocked()
	h.connectors.StartOffAndWait(id)
	ch.mu.Unlock()
	if previous != nil {
		h.stopIMessageNode(ctx, previous.machineID)
	}
	return h.imessageArchive.disable(ctx)
}

// Serialize withdrawal with a start already on the wire. A disconnected
// node cannot read on its own: the reader serves requests only, and the
// withdrawn lease is no longer renewed.
func (h *Manager) stopIMessageNode(ctx context.Context, machine string) {
	ps := h.extensions
	lock := ps.nodes.lock(machine)
	lock.Lock()
	defer lock.Unlock()
	ps.forgetNodeState(imessageExtensionID, machine)
	m := h.machineByID(machine)
	if m == nil || !m.isOnline() || !m.handsOff(imessageExtensionID) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := m.call(ctx, "plugin.node.stop", map[string]string{"id": imessageExtensionID}, nil); err != nil {
		h.logf("imessage: stopping node reader: %v", err)
	}
}

// applyIMessage reconciles the selected Mac after startup or a runtime change.
// A rollback replaces the stopped package atomically, after its process exits.
func (h *Manager) applyIMessage() {
	_ = h.imessageSettingsMu.lock(context.Background())
	defer h.imessageSettingsMu.unlock()
	h.applyIMessageLocked()
}

func (h *Manager) applyIMessageLocked() {
	defer h.applyIMessageHold(context.Background())
	row := h.imessageRow()
	if !h.trustedIMessageReader(row) {
		h.replaceIMessageProviderLocked(nil)
		return
	}
	want := h.imessageMachine(row)
	if want == "" {
		h.rememberIMessageMac(imessageRowPickedMac(row))
	}
	h.applyIMessageProvider(want, row.Record.UpdatedAt)
}

// An enabled extension without a Mac is not running yet: its form is the next step, and the connector appears once
// one is picked. Do not turn hub.json's configured fallback into a setup failure. For an installed provider row the
// manager.json fallback does not count (imessageMachine gates it on the built-in row): the package's own settings
// own its Mac.
func (ps *extensions) imessageView(ctx context.Context, p *extension.Extension, v *ExtensionView) {
	if p.Record.ID != imessageExtensionID || !p.Record.Enabled || v.Status == extensionIncompatible || v.Status == host.StateError {
		return
	}
	if ps.h.imessageMachine(p) != "" {
		return
	}
	v.Status, v.NeedsSetup = extensionNeedsSetup, append(v.NeedsSetup, i18n.T(ps.h.contextLang(ctx), "hub-imessage_extension.no_mac"))
}

// imessageOneMac refuses a second Mac for Messages with the one already on named: one Mac only (the same Apple ID's Macs
// hold the same messages, read twice they would come twice).
func (h *Manager) imessageOneMac(raw json.RawMessage) *extension.FieldError {
	var next struct {
		Machines []string `json:"machines"`
	}
	if json.Unmarshal(raw, &next) != nil || len(next.Machines) <= 1 {
		return nil
	}
	cur := imessageRowPickedMac(h.imessageRow())
	other := next.Machines[0]
	if cur != "" && slices.Contains(next.Machines, cur) {
		other = cur
	}
	return &extension.FieldError{Path: "machines", Message: i18n.T(h.userLang(), "hub-imessage_extension.one_mac", i18n.Args{"name": h.machineName(other)})}
}

var errNoIMessageMac = i18n.Err("hub-imessage_extension.no_mac")
