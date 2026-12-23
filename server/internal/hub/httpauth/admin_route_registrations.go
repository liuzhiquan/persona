package httpauth

import "net/http"

// Route registration for the administrator machine/device, disaster-recovery, TLS and node-revocation APIs. The hub
// root mounts these on the same closed admin mux (and on the loopback CLI peer mux); the handlers and their dependency
// types live in this package. Deps are read per request because the root's runtime state changes after construction.

// RegisterMachineRoutes mounts the machines admin API, including machine revocation.
func (a *Admin) RegisterMachineRoutes(mux *http.ServeMux, revokeDeps func() MachineRevokeDeps) {
	mux.HandleFunc("GET /api/v1/admin/machines", a.HandleMachines)
	mux.HandleFunc("POST /api/v1/admin/machines/ssh/test", a.HandleMachinesSSHTest)
	mux.HandleFunc("POST /api/v1/admin/machines", a.HandleCreateMachine)
	mux.HandleFunc("PUT /api/v1/admin/machines/{id}", a.HandleRenameMachine)
	mux.HandleFunc("DELETE /api/v1/admin/machines/{id}", a.HandleDeleteMachine)
	mux.HandleFunc("POST /api/v1/admin/machines/{id}/connector", a.HandleMachineConnector)
	mux.HandleFunc("POST /api/v1/admin/machines/{id}/reconnect", a.HandleMachineReconnect)
	mux.HandleFunc("POST /api/v1/admin/machines/{id}/link-pair", a.HandleMachineLinkPair)
	mux.HandleFunc("POST /api/v1/admin/machines/{id}/revoke", func(w http.ResponseWriter, r *http.Request) {
		ServeMachineRevoke(w, r, revokeDeps(), "admin", "admin")
	})
	mux.HandleFunc("POST /api/v1/admin/machines/{id}/unrevoke", func(w http.ResponseWriter, r *http.Request) {
		ServeMachineUnrevoke(w, r, revokeDeps(), "admin", "admin")
	})
	mux.HandleFunc("GET /api/v1/admin/machines/revoked", func(w http.ResponseWriter, r *http.Request) {
		ServeMachineRevokedList(w, r, revokeDeps())
	})
}

// RegisterDeviceRoutes mounts the devices admin API.
func (a *Admin) RegisterDeviceRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/admin/devices", a.HandleDevices)
	mux.HandleFunc("DELETE /api/v1/admin/devices/{id}", a.HandleDeleteDevice)
	mux.HandleFunc("POST /api/v1/admin/devices/pair", a.HandlePairDevice)
}

// RegisterDRRoutes mounts the disaster-recovery status and quarantine endpoints.
func RegisterDRRoutes(mux *http.ServeMux, deps func() DRHandlerDeps) {
	mux.HandleFunc("GET /api/v1/admin/dr/status", func(w http.ResponseWriter, r *http.Request) {
		ServeDRStatus(w, r, deps())
	})
	mux.HandleFunc("GET /api/v1/admin/dr/uncertain", func(w http.ResponseWriter, r *http.Request) {
		ServeDRUncertainList(w, r, deps())
	})
	mux.HandleFunc("POST /api/v1/admin/dr/uncertain/{seq}/resolve", func(w http.ResponseWriter, r *http.Request) {
		ServeDRUncertainResolve(w, r, deps())
	})
	mux.HandleFunc("POST /api/v1/admin/dr/unquarantine", func(w http.ResponseWriter, r *http.Request) {
		ServeDRUnquarantine(w, r, deps())
	})
}

// RegisterTLSRoutes mounts the public TLS status and rotation endpoints.
func RegisterTLSRoutes(mux *http.ServeMux, deps func() TLSHandlerDeps) {
	mux.HandleFunc("GET /api/v1/admin/tls/status", func(w http.ResponseWriter, r *http.Request) {
		ServeTLSStatus(w, r, deps())
	})
	mux.HandleFunc("POST /api/v1/admin/tls/rotate", func(w http.ResponseWriter, r *http.Request) {
		ServeTLSRotate(w, r, deps())
	})
}

// RegisterNodeRevokeCLIRoutes mounts the node revocation endpoints used by the loopback `personad hub` CLI peer API.
func RegisterNodeRevokeCLIRoutes(mux *http.ServeMux, deps func() MachineRevokeDeps) {
	mux.HandleFunc("POST /api/v1/admin/nodes/{id}/revoke", func(w http.ResponseWriter, r *http.Request) {
		ServeMachineRevoke(w, r, deps(), "cli", "cli")
	})
	mux.HandleFunc("POST /api/v1/admin/nodes/{id}/unrevoke", func(w http.ResponseWriter, r *http.Request) {
		ServeMachineUnrevoke(w, r, deps(), "cli", "cli")
	})
	mux.HandleFunc("GET /api/v1/admin/nodes/revoked", func(w http.ResponseWriter, r *http.Request) {
		ServeMachineRevokedList(w, r, deps())
	})
}
