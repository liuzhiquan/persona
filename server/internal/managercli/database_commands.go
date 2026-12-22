package managercli

import (
	"context"
	"errors"
	"flag"
	"io"

	"github.com/nwverse/persona/server/internal/assistant/managerhost"
	"github.com/nwverse/persona/server/internal/assistant/owndb"
	"github.com/nwverse/persona/server/internal/identity"
)

// The built-in manager's database maintenance commands (`personad assistant …`, also `persona-manager assistant …`):
// the hub's database address read as the assistant start reads it (managerhost.ReadHubConfigAt), and the work in
// internal/assistant/owndb. They make and move nothing.

// dropSharedCommand is `assistant drop-shared-tables [--yes]`: once the built-in manager's data moved into its own
// database, the hub's database still has the manager's tables as they were then, for a build from before switched
// back. This drops them there, only when asked: without --yes it lists what it would drop. Never automatic: a build
// from before switched back afterwards starts without the manager's data.
func dropSharedCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("assistant drop-shared-tables", flag.ContinueOnError)
	flags.SetOutput(stderr)
	yes := flags.Bool("yes", false, "drop them (without it: only list what would be dropped)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("assistant drop-shared-tables takes no arguments")
	}
	shared, _, err := managerhost.ReadHubConfigAt(identity.HomeDir())
	if err != nil {
		return err
	}
	return owndb.DropShared(ctx, identity.HomeDir(), shared, *yes, stdout)
}

// searchReindexCommand is `assistant search-reindex` (#6340): ask the built-in manager's chat search index
// (internal/assistant/searchindex) for an online full rebuild in the database it runs on.
func searchReindexCommand(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("assistant search-reindex", flag.ContinueOnError)
	flags.SetOutput(stderr)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("assistant search-reindex takes no arguments")
	}
	url, err := builtinDatabaseURL()
	if err != nil {
		return err
	}
	return owndb.ResetChatSearch(ctx, url, "the built-in manager", stdout)
}

// builtinDatabaseURL is the database the built-in manager runs on, as hub.json and its manager.json say now.
func builtinDatabaseURL() (string, error) {
	home := identity.HomeDir()
	shared, _, err := managerhost.ReadHubConfigAt(home)
	if err != nil {
		return "", err
	}
	return owndb.BuiltinDatabaseNow(home, shared)
}
