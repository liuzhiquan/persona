"""A pending card changed under an open terminal (#38698), a domain of scripts/mock/mock_domains.py.

GET /mock/card-churn?id=<interaction id>&how=<how> changes a pending card the way the hub changes a terminal's question
card while its terminal is open on a phone: the pane, resized to the phone, is drawn again; the hub withdraws the card
for the moment the session stops reading as blocked and makes it again from the next read, and a card's id carries its
dialog's revision. how is one of
  withdraw  the card goes (interaction_resolved), as the hub withdraws it;
  swap      it goes, and comes back under another id (another revision);
  rev       the same id, another revision;
  nodialog  the same id, its dialog not read (the terminal's screen only);
  blink     it goes, and comes back under the same id after ms (default 800).
As the hub's, a withdrawal names the occurrence it ends (its created_at) and a card that comes back is a later
occurrence (created now): the app keeps an id it saw ended out for good, an occurrence only until a later one comes.
It answers {"id"} of the card pending after it (the one coming back, for blink), or 404 when no pending card has that
id. /mock/reset takes the cards it made away again (each fixture's own reset brings back the card it had). Nothing
changes until it is called, so there is no switch.
"""
import copy
from datetime import datetime, timezone
import threading

HELP = ("GET /mock/card-churn?id=<interaction>&how=withdraw|swap|rev|nodialog|blink[&ms=]  a pending card withdrawn, "
        "made again or changed, as the hub's terminal cards are under an open terminal (#38698)")
HOWS = ("withdraw", "swap", "rev", "nodialog", "blink")


def now():
    return datetime.now(timezone.utc).isoformat(timespec="milliseconds").replace("+00:00", "Z")


def churned(ix, how, n):
    """The card after change `how` (swap, rev or nodialog), the n-th made here: a copy, never `ix` itself. A swap is
    another occurrence: created now."""
    out = copy.deepcopy(ix)
    if how == "nodialog":
        out.pop("dialog", None)
        return out
    rev = "%012x" % (0xc0ffee000000 + n)  # made-up revisions, apart from any parser's
    if isinstance(out.get("dialog"), dict):
        out["dialog"]["rev"] = rev
    if how == "swap":
        out["id"] = out["id"].rsplit("_", 1)[0] + "_" + rev if out["id"].startswith("scr_") else out["id"] + "_" + rev
        out["created_at"] = now()
    return out


def register(d):
    d.help(HELP)
    made, timers, count = set(), [], [0]  # ids made here; blinks still to come back; cards made so far

    def churn(h, req):
        hub = d.hub
        wanted = (req.query.get("id") or [""])[0]
        how = (req.query.get("how") or [""])[0]
        if how not in HOWS:
            return h.send_json({"error": "how: one of " + ", ".join(HOWS)}, 400)
        ms = (req.query.get("ms") or ["800"])[0]
        if not ms.isdigit():
            return h.send_json({"error": "ms: a whole number of milliseconds"}, 400)
        ms = int(ms)
        with hub.REQUEST_LOCK:
            ix = next((x for x in hub.INTERACTIONS if x["id"] == wanted), None)
            if ix is None:
                return h.send_json({"error": "no pending card " + wanted}, 404)
            count[0] += 1
            after = None if how in ("withdraw", "blink") else churned(ix, how, count[0])
            hub.INTERACTIONS[:] = [x for x in hub.INTERACTIONS if x["id"] != wanted]
            if after is not None:
                hub.INTERACTIONS.append(after)
                if after["id"] != wanted:
                    made.add(after["id"])
        if after is None or after["id"] != wanted:
            # As the hub withdraws a screen card: that occurrence ended.
            hub.broadcast({"type": "interaction_resolved", "id": wanted, "created_at": ix.get("created_at")})
        if after is not None:
            hub.broadcast({"type": "interaction", "interaction": after})
        if how == "blink":
            again = dict(copy.deepcopy(ix), created_at=now())

            def back():
                with hub.REQUEST_LOCK:
                    if any(x["id"] == wanted for x in hub.INTERACTIONS):
                        return
                    hub.INTERACTIONS.append(again)
                hub.broadcast({"type": "interaction", "interaction": again})
            t = threading.Timer(ms / 1000, back)
            timers.append(t)
            t.start()
        return h.send_json({"id": wanted if after is None else after["id"]})

    def reset():
        for t in timers:
            t.cancel()
        timers.clear()
        with d.hub.REQUEST_LOCK:
            d.hub.INTERACTIONS[:] = [x for x in d.hub.INTERACTIONS if x["id"] not in made]
        made.clear()

    d.route("GET", "/mock/card-churn", churn)
    d.on_reset(reset)
