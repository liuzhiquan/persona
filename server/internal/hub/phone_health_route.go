package hub

import (
	"context"
	"strings"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/taskcaps"
)

func isPhoneHealthTool(name string) bool  { return taskcaps.IsPhoneHealthTool(name) }
func isIPadOSName(osName string) bool     { return taskcaps.IsIPadOSName(osName) }
func isIOSPhoneOSName(osName string) bool { return taskcaps.IsIOSPhoneOSName(osName) }
func isAndroidOSName(osName string) bool  { return taskcaps.IsAndroidOSName(osName) }

func (h *Hub) healthModuleDisabled() bool {
	id := h.defaultOwner(context.Background())
	for _, m := range h.busRoster() {
		if m.ID == id {
			return !taskcaps.HealthModuleAllowed(true, m.Features, h.managerModuleFeatures(m))
		}
	}
	return true
}

// phoneDeviceHints snapshots per-device OS and push kind hints outside h.mu so routing and wake helpers never acquire
// h.apps.mu or h.push.mu while holding h.mu (h.push callbacks may take h.mu).
type phoneDeviceHints struct {
	appsOS  map[string]string
	pushPad map[string]bool
}

func (h *Hub) phoneDeviceHints() phoneDeviceHints {
	return phoneDeviceHints{
		appsOS:  h.knownClientAppsOS(),
		pushPad: h.pushIPadIDs(),
	}
}

func (h *Hub) knownClientAppsOS() map[string]string {
	a := &h.apps
	a.mu.Lock()
	if !a.loaded {
		ctx, cancel := context.WithTimeout(context.Background(), helloStoreTimeout)
		h.loadClientAppsLocked(ctx)
		cancel()
	}
	var out map[string]string
	if len(a.byCred) > 0 {
		out = make(map[string]string, len(a.byCred))
		for cred, app := range a.byCred {
			if osName := strings.TrimSpace(app.OS); osName != "" {
				out[cred] = osName
			}
		}
	}
	a.mu.Unlock()
	return out
}

func (h *Hub) pushIPadIDs() map[string]bool {
	if h.push == nil {
		return nil
	}
	h.push.mu.Lock()
	var out map[string]bool
	for _, d := range h.push.devices {
		if strings.EqualFold(strings.TrimSpace(d.Kind), "ipad") {
			if out == nil {
				out = map[string]bool{}
			}
			if d.DeviceID != "" {
				out[d.DeviceID] = true
			}
			if d.CredentialID != "" {
				out[d.CredentialID] = true
			}
		}
	}
	h.push.mu.Unlock()
	return out
}

// clientOSLocked returns c's best known OS name (client_hello.os.name first, then the hub's cached hello/apps entry
// for its credential). The caller holds h.mu.
func (h *Hub) clientOSLocked(c *client, hints phoneDeviceHints) string {
	if osName := c.osName(); osName != "" {
		return osName
	}
	if c.device != "" {
		if osName := h.clientOS[c.device]; osName != "" {
			return osName
		}
		if osName := hints.appsOS[c.device]; osName != "" {
			return osName
		}
	}
	return ""
}

// isClientIPadLocked reports whether a connected client is an iPadOS device. The caller holds h.mu.
func (h *Hub) isClientIPadLocked(c *client, hints phoneDeviceHints) bool {
	if isIPadOSName(h.clientOSLocked(c, hints)) {
		return true
	}
	if hints.pushPad != nil {
		if hints.pushPad[c.phoneID] || hints.pushPad[c.pushDevice] || (c.device != "" && hints.pushPad[c.device]) {
			return true
		}
	}
	return false
}

// isClientIOSPhoneLocked reports whether a connected client is explicitly identified as an iOS (iPhone) device.
// The caller holds h.mu.
func (h *Hub) isClientIOSPhoneLocked(c *client, hints phoneDeviceHints) bool {
	if h.isClientIPadLocked(c, hints) {
		return false
	}
	return isIOSPhoneOSName(h.clientOSLocked(c, hints))
}

// regOSLocked returns r's best known OS name by credential. The caller holds h.mu.
func (h *Hub) regOSLocked(r db.PhoneToolRegistration, hints phoneDeviceHints) string {
	if r.CredentialID == "" {
		return ""
	}
	if osName := h.clientOS[r.CredentialID]; osName != "" {
		return osName
	}
	return hints.appsOS[r.CredentialID]
}

// isRegIPadLocked reports whether a stored phone tool registration belongs to an iPadOS device. The caller holds h.mu.
func (h *Hub) isRegIPadLocked(r db.PhoneToolRegistration, hints phoneDeviceHints) bool {
	if isIPadOSName(h.regOSLocked(r, hints)) {
		return true
	}
	if hints.pushPad != nil {
		if hints.pushPad[r.DeviceID] || (r.CredentialID != "" && hints.pushPad[r.CredentialID]) {
			return true
		}
	}
	return false
}

// isRegIOSPhoneLocked reports whether a stored phone tool registration belongs to an iOS (iPhone) device.
// The caller holds h.mu.
func (h *Hub) isRegIOSPhoneLocked(r db.PhoneToolRegistration, hints phoneDeviceHints) bool {
	if h.isRegIPadLocked(r, hints) {
		return false
	}
	return isIOSPhoneOSName(h.regOSLocked(r, hints))
}

// onlyIPadConnectedForHealth reports whether an iPadOS device is connected and the hub knows of no paired non-iPadOS
// phone (iPhone or Android) that could serve Health/workout tools. When a paired iPhone exists offline, this returns
// false so callers report the iPhone's offline/wake failure instead.
func (h *Hub) onlyIPadConnectedForHealth() (string, bool) {
	hints := h.phoneDeviceHints()
	h.mu.Lock()
	defer h.mu.Unlock()
	var ipad *client
	for c := range h.clients {
		select {
		case <-c.done:
			continue
		default:
		}
		if !c.phone {
			continue
		}
		if !h.isClientIPadLocked(c, hints) {
			return "", false
		}
		if ipad == nil || (ipad.sim && !c.sim) || (ipad.sim == c.sim &&
			(c.activeAt.After(ipad.activeAt) || (c.activeAt.Equal(ipad.activeAt) && c.since.After(ipad.since)))) {
			ipad = c
		}
	}
	if ipad == nil {
		return "", false
	}
	for _, r := range h.phoneTools {
		if !h.isRegIPadLocked(r, hints) {
			return "", false
		}
	}
	for cred, osName := range h.clientOS {
		if (isIOSPhoneOSName(osName) || isAndroidOSName(osName)) && !h.isDeviceRevoked(cred) {
			return "", false
		}
	}
	for cred, osName := range hints.appsOS {
		if (isIOSPhoneOSName(osName) || isAndroidOSName(osName)) && !h.isDeviceRevoked(cred) {
			return "", false
		}
	}
	return ipad.name, true
}
