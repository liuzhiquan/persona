package telemetry

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/nwverse/persona/server/internal/causaltrace"
)

// A request the manager answers for the hub is a server span in the trace the hub's call carried, named by the route
// that answered it; a list build's lookup, build and phases, and a database query and wait inside it, are its children
// with counts, closed sets and a table's name only (#38442).
func TestARelayedRequestAndTheWorkBehindIt(t *testing.T) {
	exp := traced(t, sdktrace.ParentBased(sdktrace.TraceIDRatioBased(0)))
	ctx, done := Relayed(context.Background(), "00-"+pageTrace+"-"+pageSpan+"-01")
	RelayedRoute(ctx, "GET /api/v1/todos")
	ListLookup(ctx, ListTodos)(LookupBuilt)
	bctx, built := ListPhase(ctx, ListTodos, PhaseBuild)
	cctx, collected := ListPhase(bctx, ListTodos, PhaseCollect)
	_, acquired := DBAcquire(cctx)
	acquired(false)
	_, ended := DBQuery(cctx)
	ended("select", "todos", 12, false)
	collected(12)
	built(-1)
	done(200)

	spans := map[string]tracetest.SpanStub{}
	for _, s := range exp.GetSpans() {
		spans[s.Name] = s
	}
	relayed, lookup, build, collect, query, acquire := spans["GET /api/v1/todos"], spans[spanListLookup], spans[PhaseBuild],
		spans[PhaseCollect], spans[spanDBQuery], spans[spanDBAcquire]
	if len(spans) != 6 || relayed.SpanContext.TraceID().String() != pageTrace || relayed.Parent.SpanID().String() != pageSpan ||
		relayed.SpanKind != trace.SpanKindServer || !hasAttr(relayed.Attributes, attribute.String(keyRoute.name, "/api/v1/todos")) ||
		!hasAttr(relayed.Attributes, attribute.Int(keyStatus.name, 200)) {
		t.Fatalf("spans %v; the relayed request's %+v", exp.GetSpans(), relayed)
	}
	if lookup.Parent.SpanID() != relayed.SpanContext.SpanID() || !hasAttr(lookup.Attributes, attribute.String(keyListCache.name, LookupBuilt)) ||
		!hasAttr(lookup.Attributes, attribute.String(keyList.name, ListTodos)) {
		t.Errorf("list.lookup: parent %v, attributes %v", lookup.Parent.SpanID(), lookup.Attributes)
	}
	if build.Parent.SpanID() != relayed.SpanContext.SpanID() || len(build.Attributes) != 1 {
		t.Errorf("list.build: parent %v, attributes %v (no rows said)", build.Parent.SpanID(), build.Attributes)
	}
	if collect.Parent.SpanID() != build.SpanContext.SpanID() || !hasAttr(collect.Attributes, attribute.Int(keyListRows.name, 12)) {
		t.Errorf("list.collect: parent %v, attributes %v", collect.Parent.SpanID(), collect.Attributes)
	}
	if query.Parent.SpanID() != collect.SpanContext.SpanID() || len(query.Attributes) != 3 ||
		!hasAttr(query.Attributes, attribute.String(keyDBOperation.name, "select")) ||
		!hasAttr(query.Attributes, attribute.String(keyDBTable.name, "todos")) ||
		!hasAttr(query.Attributes, attribute.Int64(keyDBRows.name, 12)) {
		t.Errorf("db.query: parent %v, attributes %v", query.Parent.SpanID(), query.Attributes)
	}
	if acquire.Parent.SpanID() != collect.SpanContext.SpanID() {
		t.Errorf("db.acquire: parent %v", acquire.Parent.SpanID())
	}
	for _, name := range []string{"GET /api/v1/todos", spanRelayedUnmatched, spanListLookup, PhaseBuild, PhaseSettings,
		PhaseCollect, PhaseProject, PhaseLock, spanDBQuery, spanDBAcquire} {
		if got := NewEgress().SpanName(name); got != name {
			t.Errorf("%s leaves as %s", name, got)
		}
	}
}

// Without a traced request there is no span: no trace carried, a pattern without a method, work outside a request.
// DBQuery's end is nil then, so the caller does not read its statement.
func TestNoSpanWithoutATracedRequest(t *testing.T) {
	if ctx, done := Relayed(context.Background(), "00-"+pageTrace+"-"+pageSpan+"-01"); trace.SpanFromContext(ctx).IsRecording() {
		t.Error("a span while traces are off")
	} else {
		done(200)
	}
	exp := traced(t, sdktrace.AlwaysSample())
	for _, carried := range []string{"", "00-" + pageTrace + "-" + pageSpan, "00-" + pageTrace + "-0000000000000000-01"} {
		ctx, done := Relayed(context.Background(), carried)
		if _, end := DBQuery(ctx); end != nil {
			t.Errorf("%q: a query span", carried)
		}
		ListLookup(ctx, ListInbox)(LookupHit)
		_, phase := ListPhase(ctx, ListInbox, PhaseCollect)
		phase(3)
		_, acquired := DBAcquire(ctx)
		acquired(true)
		done(200)
	}
	RelayedRoute(context.Background(), "GET /api/v1/inbox")
	if spans := exp.GetSpans(); len(spans) != 0 {
		t.Fatalf("spans %v", spans)
	}
	ctx, done := Relayed(context.Background(), "00-"+pageTrace+"-"+pageSpan+"-01")
	RelayedRoute(ctx, "/api/v1/inbox") // no method: not a route the span can be named by
	done(503)
	if spans := exp.GetSpans(); len(spans) != 1 || spans[0].Name != spanRelayedUnmatched || spans[0].Status.Code.String() != "Error" {
		t.Errorf("spans %v", spans)
	}
}

// The hub's span for a request it traces is what the request's causal slot hands on (hubhealth.TraceRequest: Request,
// then RequestSlot.Follow), so the manager's span for the request is that span's child. A request the hub does not
// trace hands on an unsampled trace, and the manager records nothing for it (#38442).
func TestTheManagersSpanIsTheHubRequestsChild(t *testing.T) {
	exp := traced(t, sdktrace.ParentBased(sdktrace.TraceIDRatioBased(0)))
	slotted := func(traceparent string) (*causaltrace.RequestSlot, context.Context) {
		ctx, slot := causaltrace.BeginRequest(context.Background())
		slot.AdoptTrusted(traceparent, "", sendRoute)
		return slot, ctx
	}
	slot, ctx := slotted("00-" + pageTrace + "-" + pageSpan + "-01")
	r, done := Request(pageRequest("00-"+pageTrace+"-"+pageSpan+"-01").WithContext(ctx), "device-1", sendRoute)
	slot.Follow(SampledSpanID(r.Context()))
	_, relayedDone := Relayed(context.Background(), causaltrace.TraceparentOf(r.Context()))
	relayedDone(200)
	done(200)
	spans := exp.GetSpans()
	if len(spans) != 2 || spans[0].Name != spanRelayedUnmatched || spans[1].Name != sendRoute ||
		spans[0].Parent.SpanID() != spans[1].SpanContext.SpanID() || spans[0].SpanContext.TraceID().String() != pageTrace {
		t.Fatalf("spans %v", spans)
	}

	// no own device (Request leaves it untraced), and a page that did not sample: nothing on either side
	for _, c := range []struct{ device, traceparent string }{{"", "00-" + pageTrace + "-" + pageSpan + "-01"},
		{"device-1", "00-" + pageTrace + "-" + pageSpan + "-00"}} {
		slot, ctx := slotted(c.traceparent)
		r, done := Request(pageRequest(c.traceparent).WithContext(ctx), c.device, sendRoute)
		slot.Follow(SampledSpanID(r.Context()))
		_, relayedDone := Relayed(context.Background(), causaltrace.TraceparentOf(r.Context()))
		relayedDone(200)
		done(200)
	}
	if spans := exp.GetSpans(); len(spans) != 2 {
		t.Errorf("an untraced request left spans: %v", spans)
	}
}
