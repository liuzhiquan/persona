package kbcli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/nwverse/persona/server/internal/assistantwire"
	"github.com/nwverse/persona/server/internal/nodeclient"
)

const (
	searchUsage = `usage: personad kb search --query <text> [--messages=<bool>] [--limit <n>]
  Search the knowledge base through this machine's Persona node without reading a token or hub.json.
  --messages defaults to true; --limit defaults to 40 and may be at most 200.
  Success prints the manager's existing kb.search JSON object with its hits array as one line.
  Exit codes: 0 read, 1 rejected or bad reply, 2 bad command line or manager invalid_params,
  3 the node/hub/knowledge base is unavailable, 130 interrupted.`
	listUsage = `usage: personad kb list --kind <kind> [--tag <tag>] [--limit <n>] [--offset <n>]
                          [--include-untitled]
  List one kind: projects, chats, people, docs, meetings, events, recordings or topics.
  The read goes through this machine's Persona node without reading a token or hub.json.
  --limit defaults to 30 and may be at most 200; --offset defaults to 0.
  Success prints the manager's existing kb.list JSON object (items, tags, total and next_offset) as one line.
  Exit codes: 0 read, 1 rejected or bad reply, 2 bad command line or manager invalid_params,
  3 the node/hub/knowledge base is unavailable, 130 interrupted.`
	getUsage = `usage: personad kb get --kind <kind> --id <id> [--recent-chars <n>]
  Read one knowledge-base entity through this machine's Persona node without reading a token or hub.json.
  --recent-chars defaults to 12000; 0 omits recent messages and the maximum is 20000.
  Success prints the manager's existing kb.get JSON object with its detail object as one line.
  Exit codes: 0 read, 1 rejected or bad reply, 2 bad command line or manager invalid_params,
  3 the node/hub/knowledge base is unavailable, 130 interrupted.`
)

func readUsage(command string) string {
	switch command {
	case "search":
		return searchUsage
	case "list":
		return listUsage
	default:
		return getUsage
	}
}

// readRequest parses one read-only command and returns the existing kb.read RPC kind and its strict JSON params.
// No write flag or positional operation is accepted, so an invalid command never reaches the socket.
func readRequest(command string, fs *flag.FlagSet, args []string) (string, json.RawMessage, error) {
	fs.SetOutput(io.Discard)
	switch command {
	case "search":
		var p assistantwire.KBSearchParams
		messages := true
		fs.StringVar(&p.Query, "query", "", "text to find (required)")
		fs.BoolVar(&messages, "messages", true, "include message archives")
		fs.IntVar(&p.Limit, "limit", 0, "maximum hits (default 40, at most 200)")
		if err := fs.Parse(args); err != nil {
			return "", nil, err
		}
		if fs.NArg() != 0 {
			return "", nil, fmt.Errorf("unexpected arguments %v", fs.Args())
		}
		p.Messages = &messages
		if strings.TrimSpace(p.Query) == "" || p.Limit < 0 || p.Limit > 200 {
			return "", nil, errors.New("--query is required and --limit must be between 0 and 200")
		}
		raw, err := json.Marshal(p)
		return assistantwire.MethodKBSearch, raw, err
	case "list":
		var p assistantwire.KBListParams
		var kind string
		fs.StringVar(&kind, "kind", "", "entity kind (required)")
		fs.StringVar(&p.Tag, "tag", "", "only entries carrying this tag")
		fs.IntVar(&p.Limit, "limit", 0, "page size (default 30, at most 200)")
		fs.IntVar(&p.Offset, "offset", 0, "nonnegative page offset")
		fs.BoolVar(&p.IncludeUntitled, "include-untitled", false, "include untitled documents, meetings and events")
		if err := fs.Parse(args); err != nil {
			return "", nil, err
		}
		if fs.NArg() != 0 {
			return "", nil, fmt.Errorf("unexpected arguments %v", fs.Args())
		}
		p.Kind = assistantwire.KBEntityKind(strings.TrimSpace(kind))
		if !p.Kind.Valid() || p.Limit < 0 || p.Limit > 200 || p.Offset < 0 {
			return "", nil, errors.New("--kind must name an entity kind; --limit must be between 0 and 200 and --offset nonnegative")
		}
		raw, err := json.Marshal(p)
		return assistantwire.MethodKBList, raw, err
	case "get":
		var p assistantwire.KBGetParams
		var kind, id string
		recentChars := 12000
		fs.StringVar(&kind, "kind", "", "entity kind (required)")
		fs.StringVar(&id, "id", "", "entity id (required)")
		fs.IntVar(&recentChars, "recent-chars", 12000, "recent message or transcript characters (0 to 20000)")
		if err := fs.Parse(args); err != nil {
			return "", nil, err
		}
		if fs.NArg() != 0 {
			return "", nil, fmt.Errorf("unexpected arguments %v", fs.Args())
		}
		p.Kind = assistantwire.KBEntityKind(strings.TrimSpace(kind))
		p.ID = assistantwire.KBEntityID(strings.TrimSpace(id))
		p.RecentChars = &recentChars
		if problem := p.Validate(); problem != "" {
			return "", nil, errors.New(problem)
		}
		raw, err := json.Marshal(p)
		return assistantwire.MethodKBGet, raw, err
	default:
		return "", nil, fmt.Errorf("unknown read command %q", command)
	}
}

func (r runner) runRead(ctx context.Context, command string, args []string, stdout, stderr io.Writer) int {
	usage := readUsage(command)
	fs := flag.NewFlagSet("kb "+command, flag.ContinueOnError)
	kind, raw, err := readRequest(command, fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(stdout, usage)
			return exitOK
		}
		fmt.Fprintf(stderr, "personad kb %s: %v\n%s\n", command, err, usage)
		return exitUsage
	}
	callCtx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	rep, err := callKBNode(callCtx, r.dial, kind, raw)
	if err != nil {
		if ctx.Err() != nil {
			fmt.Fprintf(stderr, "personad kb %s: interrupted\n", command)
			return exitInterrupted
		}
		if errors.Is(err, nodeclient.ErrNoNode) {
			fmt.Fprintf(stderr, "personad kb %s: the Persona node on this machine is not reachable: is the resident node running and connected to its hub?\n", command)
			return exitUnavailable
		}
		fmt.Fprintf(stderr, "personad kb %s: cannot reach the local Persona node: %v\n", command, err)
		return exitUnavailable
	}
	if !rep.OK {
		code := rep.Code
		if code == "" {
			code = "failed"
		}
		msg := rep.Error
		if msg == "" {
			msg = "the node or hub rejected the read"
		}
		fmt.Fprintf(stderr, "personad kb %s: %s\n", command, msg)
		return exitForCode(code)
	}
	if !validReadResult(command, rep.Result) {
		fmt.Fprintf(stderr, "personad kb %s: bad result from the Persona node\n", command)
		return exitFailed
	}
	_, _ = stdout.Write(append(rep.Result, '\n'))
	return exitOK
}

// validReadResult pins the success envelope to the existing read RPC and corresponding HTTP JSON fields.
func validReadResult(command string, raw json.RawMessage) bool {
	var fields map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &fields) != nil {
		return false
	}
	field := map[string]string{"search": "hits", "list": "items", "get": "detail"}[command]
	value, ok := fields[field]
	if !ok {
		return false
	}
	return command != "get" || !bytes.Equal(bytes.TrimSpace(value), []byte("null"))
}
