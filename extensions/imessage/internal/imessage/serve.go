package imessage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"time"

	"github.com/nwverse/persona-extensions/extensions/imessage/internal/imessagewire"
	"github.com/nwverse/persona/sdk/go/ext"
	"github.com/nwverse/persona/sdk/go/wire"
)

// Wire error codes the built-in reader returned on the node's connector.* RPCs (persona server/internal/proto:
// CodeNoPermission and CodeNoChat). The package's node program answers with the same codes so the manager's
// existing mapping and the parity goldens stay unchanged.
const (
	codeNoPermission = "no_permission"
	codeNoChat       = "no_chat"
)

// NewLocalReader builds the production Mac reader for the current user. The start way and program hint come from
// the node so the permission guide names the same program whose Full Disk Access attribution covers this child.
func NewLocalReader() (*Reader, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	via := os.Getenv("PERSONA_NODE_VIA")
	if via == "" {
		via = "launchd"
		if os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_CLIENT") != "" {
			via = "ssh"
		}
	}
	exe := os.Getenv("PERSONA_NODE_PRIVACY_PROGRAM")
	if exe == "" {
		exe, _ = os.Executable()
	}
	return &Reader{Home: home, Via: via, Executable: exe}, nil
}

// Serve answers the connector.* RPCs on this computer with r: the same method set, parameter rules and JSON shapes
// as the built-in module's serveLocalConnector at the commit pinned in ../../port.json. mac says whether this
// program runs on a Mac (the node only starts the darwin build there, but the in-process tests pass it explicitly).
//
// The three failures the manager acts on are *ext.Error with the built-in wire codes; the no-permission message is
// the reader's own status sentence (the same Chinese guide text the built-in list carries). Every other error is
// returned as the reader produced it, so the ext layer encodes it like any program error.
// Serve answers the built-in reader protocol used by the parity fixtures. mac=false represents a computer without
// Messages. Packaged node entry points use ServePackaged so contact-scoping is enforced.
func Serve(ctx context.Context, r *Reader, mac bool, method string, params json.RawMessage) (any, error) {
	if !mac {
		r = nil
	}
	return serve(ctx, r, method, params, false)
}

// ServePackaged answers connector RPCs from the standalone Mac node. Owner chats/older pages may use an empty keep;
// every other content read must be contacts-only.
func ServePackaged(ctx context.Context, r *Reader, method string, params json.RawMessage) (any, error) {
	return serve(ctx, r, method, params, true)
}

func serve(ctx context.Context, r *Reader, method string, params json.RawMessage, packaged bool) (any, error) {
	var p struct {
		ID     string `json:"id"`
		Chat   string `json:"chat"`
		Before string `json:"before"`
		Limit  int    `json:"limit"`
		Cursor string `json:"cursor"`
		Query  string `json:"query"`
		Days   int    `json:"days"` // connector.changes: where the first page starts; connector.search: how far back
		Keep   string `json:"keep"` // contacts (default) | all
	}
	if raw := bytes.TrimSpace(params); len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &p); err != nil {
			return nil, &ext.Error{Message: "invalid parameters"}
		}
	}
	if method == imessagewire.MethodList {
		list := []imessagewire.ReaderEntry{}
		if r != nil {
			list = append(list, imessagewire.ReaderEntry{ID: imessagewire.ReaderID(ID), ReaderStatus: r.Status(ctx)})
		}
		return map[string]any{"connectors": list}, nil
	}
	switch method {
	case imessagewire.MethodChats, imessagewire.MethodOlder, imessagewire.MethodChanges, imessagewire.MethodSearch:
	default:
		return nil, &ext.Error{Message: "unknown method " + method}
	}
	if r == nil || p.ID != ID {
		return nil, &ext.Error{Message: "no connector " + p.ID + " on this machine"}
	}
	if p.Keep != "" && p.Keep != KeepContacts && p.Keep != KeepAll {
		return nil, &ext.Error{Message: "invalid parameters"}
	}
	// The host requests unfiltered pages only for the owner's Messages view. Packaged reads through nodes.call are
	// otherwise restricted to contacts; changes and search never expose the owner's unfiltered archive.
	ownerPage := (method == imessagewire.MethodChats || method == imessagewire.MethodOlder) && p.Keep == ""
	if packaged && !ownerPage && p.Keep != KeepContacts {
		return nil, &ext.Error{Code: wire.ErrorCodePermissionDenied, Message: "expected a contacts-only read"}
	}
	if p.Days <= 0 {
		p.Days = 30 // the first page of changes: a month back
		if method == imessagewire.MethodSearch {
			p.Days = 365
		}
	} else if p.Days > 36500 {
		p.Days = 36500
	}
	since := time.Now().AddDate(0, 0, -p.Days)
	var res any
	var err error
	switch method {
	case imessagewire.MethodChats: // keep is empty for the app's own view: every conversation
		res, err = r.Chats(ctx, p.Limit, p.Before, p.Keep)
	case imessagewire.MethodOlder:
		res, err = r.Messages(ctx, p.Chat, p.Limit, p.Before, p.Keep)
	case imessagewire.MethodChanges:
		res, err = r.Changes(ctx, p.Cursor, p.Limit, since, p.Keep)
	case imessagewire.MethodSearch:
		var hits []Hit
		hits, err = r.Search(ctx, p.Query, p.Limit, since, p.Keep)
		res = map[string]any{"hits": hits}
	}
	switch {
	case errors.Is(err, ErrNoPermission):
		return nil, &ext.Error{Code: codeNoPermission, Message: string(r.Status(ctx).Error)}
	case errors.Is(err, ErrNoChat):
		return nil, &ext.Error{Code: codeNoChat, Message: "no such conversation"}
	case err != nil:
		return nil, err
	}
	return res, nil
}
