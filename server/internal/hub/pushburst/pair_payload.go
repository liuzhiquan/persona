package pushburst

import "github.com/nwverse/persona/server/internal/i18n"

// Pairing receipt categories.
const (
	PairCategoryReceipt = "pair_receipt"
	PairCategoryJoining = "computer_joining"
)

// ComputerCodePayload is the receipt for a code a device made for a computer: device_id is the issuing device's
// credential id (DELETE /api/v1/auth/tokens/{id}), machine the computer's id (POST /api/v1/machines/{id}/reject).
// ComputerCodePayload builds a computer pairing-code receipt.
func ComputerCodePayload(l i18n.Lang, device, name, credential, machine string) map[string]any {
	return map[string]any{
		"aps": map[string]any{
			"alert":    map[string]any{"title": "Persona", "body": i18n.T(l, "hub-pairing.computer_code", i18n.Args{"device": device, "name": name})},
			"sound":    "default",
			"category": PairCategoryReceipt,
		},
		"pair": map[string]any{"kind": "computer_code", "device_id": credential, "machine": machine},
	}
}

// ComputerJoiningPayload asks whether a pending computer that just traded its code is the user's (confirm / reject).
// ComputerJoiningPayload builds a pending-computer confirmation receipt.
func ComputerJoiningPayload(l i18n.Lang, name, machine string) map[string]any {
	return map[string]any{
		"aps": map[string]any{
			"alert":    map[string]any{"title": "Persona", "body": i18n.T(l, "hub-pairing.computer_joining", i18n.Args{"name": name})},
			"sound":    "default",
			"category": PairCategoryJoining,
		},
		"pair": map[string]any{"kind": "computer_joining", "machine": machine},
	}
}

// DevicePairedPayload is the receipt for a new credential: device_id is its id, the one to revoke.
// DevicePairedPayload builds a newly paired-device receipt.
func DevicePairedPayload(l i18n.Lang, name, credential string) map[string]any {
	return map[string]any{
		"aps": map[string]any{
			"alert":    map[string]any{"title": "Persona", "body": i18n.T(l, "hub-pairing.new_device", i18n.Args{"name": name})},
			"sound":    "default",
			"category": PairCategoryReceipt,
		},
		"pair": map[string]any{"kind": "device", "device_id": credential},
	}
}
