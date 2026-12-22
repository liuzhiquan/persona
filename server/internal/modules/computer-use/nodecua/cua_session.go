package nodecua

// The Cua Driver session names behind the labels the node is called with. A label ("persona-gate", a conversation's
// "persona-<id>") is a name in the daemon, and the daemon ties a name to the connection that used it: each
// `cua-driver mcp` child is one, and the one-shot calls share another. When a child goes (reaped after
// cuaMCPIdleTimeout, crashed, the node restarted) its names end, and in Cua Driver 0.38.0 and the releases after it
// up to trycua/cua#7083 no other connection may ever start them again: start_session answers "session is not
// available to this transport" for as long as the daemon runs. So a name that cannot be started from here is given
// up and the label goes on under a fresh one.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/node/nodekit"
	"github.com/nwverse/persona/server/internal/proto"
)

// cuaNameKeep is how long a label's fresh name is kept after its last use. The label's own name is tried again after
// that, and given up again if it still cannot be started.
const cuaNameKeep = 24 * time.Hour

type cuaNameKey struct{ bin, label string }

type cuaName struct {
	name string
	used time.Time
}

// cuaSessionNames holds the labels that go under a fresh name; any other label is its own name.
type cuaSessionNames struct {
	mu    sync.Mutex
	fresh map[cuaNameKey]cuaName
}

var cuaNames = &cuaSessionNames{fresh: map[cuaNameKey]cuaName{}}

// of is the name label goes under now.
func (n *cuaSessionNames) of(bin, label string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	k := cuaNameKey{bin, label}
	e, ok := n.fresh[k]
	if !ok {
		return label
	}
	e.used = time.Now()
	n.fresh[k] = e
	return e.name
}

// move puts label under name in place of from, and answers the name it goes under: another call's when that one moved
// it first.
func (n *cuaSessionNames) move(bin, label, from, name string) string {
	n.mu.Lock()
	defer n.mu.Unlock()
	now := time.Now()
	for k, e := range n.fresh {
		if now.Sub(e.used) > cuaNameKeep {
			delete(n.fresh, k)
		}
	}
	k := cuaNameKey{bin, label}
	if e, ok := n.fresh[k]; ok && e.name != from {
		return e.name
	}
	n.fresh[k] = cuaName{name: name, used: now}
	return name
}

// cuaInputUnder is input with its session label replaced by name. Input naming another session, or none, is returned
// as it is.
func cuaInputUnder(input []byte, label, name string) []byte {
	if label == "" || name == label {
		return input
	}
	var args map[string]json.RawMessage
	var own string
	if json.Unmarshal(input, &args) != nil || json.Unmarshal(args["session"], &own) != nil || own != label {
		return input
	}
	args["session"], _ = json.Marshal(name)
	out, err := json.Marshal(args)
	if err != nil {
		return input
	}
	return out
}

func cuaEnded(err error) bool { return strings.Contains(err.Error(), "session has ended") }

// cuaRefusalMax bounds the answers looked at for a refusal: one is a few hundred bytes, an element tree megabytes.
const cuaRefusalMax = 4 << 10

// cuaRefusal is why Cua Driver refused a call that came back as JSON (a one-shot call prints a refusal as its answer,
// cuaInvokeRaw), "" when res is no refusal.
func cuaRefusal(res *proto.ComputerResult) string {
	if res == nil || len(res.Output) == 0 || len(res.Output) > cuaRefusalMax {
		return ""
	}
	var r struct {
		Code    string `json:"code"`
		Refusal *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"refusal"`
	}
	switch err := json.Unmarshal(res.Output, &r); {
	case err != nil:
		return ""
	case r.Refusal != nil && r.Refusal.Message != "":
		return nodekit.FirstLine(r.Refusal.Message)
	case r.Refusal != nil:
		return "refused: " + r.Refusal.Code
	case r.Code == "session_unavailable": // start_session's
		return cuaNotOurs
	}
	return ""
}

// cuaNotOurs is Cua Driver's answer about a session another connection holds.
const cuaNotOurs = "session is not available to this transport"

// cuaHeldElsewhere: Cua Driver refused the call before running any of it, because another connection holds the live
// session name. A session the user stopped on the screen never answers this: the daemon says it has ended first,
// whichever connection asks. Newer releases say it in other words.
func cuaHeldElsewhere(tool, name string, res *proto.ComputerResult, err error) bool {
	why := cuaRefusal(res)
	if err != nil {
		why = strings.TrimPrefix(err.Error(), "cua-driver "+tool+": ")
	}
	return why == cuaNotOurs || strings.HasPrefix(why, "session '"+name+"' is live on another connection")
}

// startSession starts label again and answers the name it then goes under: the current one, unless that is lost (a
// name known not to start from this connection) or fails to start, then a fresh one, which later calls use too.
//
// A fresh name costs what an ended session costs under its own name: its cursor and element tokens went when it
// ended, and the new one draws its own cursor.
func (startCua CuaStarter) startSession(ctx context.Context, bin, label, lost string) (*proto.ComputerResult, string, error) {
	start := func(name string) (*proto.ComputerResult, error) {
		input, _ := json.Marshal(map[string]any{"session": name})
		res, _, err := startCua.callNamed(ctx, bin, "start_session", input)
		if err == nil {
			if why := cuaRefusal(res); why != "" {
				err = errors.New("cua-driver start_session: " + why)
			}
		}
		return res, err
	}
	name := cuaNames.of(bin, label)
	var err error
	if name != lost {
		var res *proto.ComputerResult
		if res, err = start(name); err == nil {
			return res, name, nil
		}
	}
	if ctx.Err() != nil {
		if err == nil {
			err = ctx.Err()
		}
		return nil, "", err
	}
	suffix, rerr := randomHex(4) // not a counter: an earlier node process may have used up the first ones
	if rerr != nil {
		return nil, "", rerr
	}
	fresh := label + "-" + suffix
	res, err := start(fresh)
	if err != nil {
		return nil, "", err
	}
	now := cuaNames.move(bin, label, name, fresh)
	log.Printf("cua: session %s could not be started again from this connection: %s goes on as %s", name, label, now)
	return res, now, nil
}

// callRaw runs tool under session's current name, and recovers a session whose name this connection cannot use:
//   - the node's own (nodeSessions) that ended is started again, and the read retried once;
//   - a conversation's that ended is left to the hub, which knows whether the user stopped it (extmgr's
//     computer_session.go) and sends start_session when it may go on; that start falls back to a fresh name here;
//   - one another connection holds goes on under a fresh name: the refused call did nothing, and nobody stopped it.
func (startCua CuaStarter) callRaw(ctx context.Context, bin, session, tool string, input []byte) (*proto.ComputerResult, []byte, error) {
	name := cuaNames.of(bin, session)
	res, rawImg, err := startCua.callNamed(ctx, bin, tool, cuaInputUnder(input, session, name))
	if session == "" || ctx.Err() != nil {
		return res, rawImg, err
	}
	held := cuaHeldElsewhere(tool, name, res, err)
	if tool == "start_session" {
		if err == nil && !held {
			return res, rawImg, nil
		}
		res, _, err = startCua.startSession(ctx, bin, session, name)
		return res, nil, err
	}
	ended := err != nil && cuaReadOnlyTools[tool] && nodeSessions[session] && cuaEnded(err)
	if !held && !ended {
		return res, rawImg, err
	}
	lost := ""
	if held {
		lost = name
	}
	_, now, serr := startCua.startSession(ctx, bin, session, lost)
	switch {
	case serr != nil && ended:
		// Not Cua Driver's own sentence: it tells the reader to start this session, which is the node's, not theirs.
		return nil, nil, fmt.Errorf("cua-driver %s: session has ended and could not be started again: %w", tool, serr)
	case serr != nil:
		return res, rawImg, err
	}
	return startCua.callNamed(ctx, bin, tool, cuaInputUnder(input, session, now))
}
