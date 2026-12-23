package telemetry

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// A page's operation and the request it made: what the web app's traceparent names.
const (
	pageTrace = "4bf92f3577b34da6a3ce929d0e0e4736"
	pageSpan  = "00f067aa0ba902b7"
	sendRoute = "POST /api/v1/sessions/{mid}/{sid}/messages"
)

// traced runs telemetry with an in-memory tracer under sampler for the rest of the test, and gives its spans.
func traced(t *testing.T, sampler sdktrace.Sampler) *tracetest.InMemoryExporter {
	t.Helper()
	exp := tracetest.NewInMemoryExporter()
	r := &Run{tracer: sdktrace.NewTracerProvider(sdktrace.WithSyncer(exp), sdktrace.WithSampler(sampler)).Tracer(scopeName)}
	current.Store(r)
	t.Cleanup(func() { current.CompareAndSwap(r, nil) })
	return exp
}

func pageRequest(traceparent ...string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/api/v1/sessions/m1/s1/messages", nil)
	for _, v := range traceparent {
		r.Header.Add("traceparent", v)
	}
	return r
}

// A request from one of the user's own full devices continues the trace its page started, even on a hub that samples
// none of its own: its span is the child of the page's request span, the send it brings is its child and carries the
// send's trace id, and message.execute runs from the dispatch to the first token, which came after the node returned.
func TestARequestContinuesThePagesTrace(t *testing.T) {
	exp := traced(t, sdktrace.ParentBased(sdktrace.TraceIDRatioBased(0)))
	r, done := Request(pageRequest("00-"+pageTrace+"-"+pageSpan+"-01"), "device-1", sendRoute)
	key, origin := new(int), SendFrom(r.Context(), "0123456789abcdef")
	for _, m := range []struct {
		phase string
		ms    int
	}{{phaseReceived, 0}, {phaseProcessing, 3}, {phaseDispatched, 10}, {phaseDelivered, 40}, {phaseFirstToken, 900}} {
		SendPhase(key, origin, m.phase, time.Duration(m.ms)*time.Millisecond, true)
	}
	done(http.StatusAccepted)

	spans := map[string]tracetest.SpanStub{}
	for _, s := range exp.GetSpans() {
		spans[s.Name] = s
	}
	request, send, execute := spans[sendRoute], spans[spanSend], spans[spanExecute]
	if len(spans) != 5 || request.SpanContext.TraceID().String() != pageTrace || !request.Parent.IsRemote() ||
		request.Parent.SpanID().String() != pageSpan || request.SpanKind != trace.SpanKindServer {
		t.Fatalf("spans %v; the request's %+v", exp.GetSpans(), request)
	}
	if !hasAttr(request.Attributes, attribute.String(keyRoute.name, "/api/v1/sessions/{mid}/{sid}/messages")) ||
		!hasAttr(request.Attributes, attribute.Int(keyStatus.name, http.StatusAccepted)) {
		t.Errorf("the request's attributes %v", request.Attributes)
	}
	if send.Parent.SpanID() != request.SpanContext.SpanID() ||
		!hasAttr(send.Attributes, attribute.String(keySendTrace.name, "0123456789abcdef")) {
		t.Errorf("message.send: parent %v, attributes %v", send.Parent.SpanID(), send.Attributes)
	}
	if execute.Parent.SpanID() != send.SpanContext.SpanID() || execute.EndTime.Sub(execute.StartTime) != 890*time.Millisecond {
		t.Errorf("message.execute: parent %v, %v long", execute.Parent.SpanID(), execute.EndTime.Sub(execute.StartTime))
	}
	if n := len(current.Load().sends.flights); n != 0 {
		t.Errorf("%d sends still followed after the first token", n)
	}
}

// Only one well-formed version-00 traceparent from a device is continued; anything else, a request from no own device,
// and every request while traces are off, goes on as it came, and its send starts a trace of its own.
func TestOnlyAWellFormedTraceIsContinued(t *testing.T) {
	good := "00-" + pageTrace + "-" + pageSpan + "-01"
	if r, _ := Request(pageRequest(good), "device-1", sendRoute); trace.SpanContextFromContext(r.Context()).IsValid() {
		t.Error("a trace was continued while traces are off")
	}
	exp := traced(t, sdktrace.AlwaysSample())
	for name, c := range map[string]struct {
		device string
		values []string
	}{
		"no own device": {"", []string{good}}, "none": {"device-1", nil}, "two": {"device-1", []string{good, good}},
		"version 01":    {"device-1", []string{"01-" + pageTrace + "-" + pageSpan + "-01"}},
		"uppercase":     {"device-1", []string{"00-4BF92F3577B34DA6A3CE929D0E0E4736-" + pageSpan + "-01"}},
		"zero trace":    {"device-1", []string{"00-00000000000000000000000000000000-" + pageSpan + "-01"}},
		"zero span":     {"device-1", []string{"00-" + pageTrace + "-0000000000000000-01"}},
		"more after it": {"device-1", []string{good + "-extra"}},
		"short flags":   {"device-1", []string{"00-" + pageTrace + "-" + pageSpan + "-1"}},
	} {
		in := pageRequest(c.values...)
		if r, done := Request(in, c.device, sendRoute); r != in {
			t.Errorf("%s: continued", name)
		} else {
			done(http.StatusOK)
		}
	}
	if spans := exp.GetSpans(); len(spans) != 0 {
		t.Errorf("spans %v", spans)
	}
	r, done := Request(pageRequest("00-"+pageTrace+"-"+pageSpan+"-03"), "device-1", sendRoute)
	done(http.StatusOK)
	if sc := trace.SpanContextFromContext(r.Context()); sc.TraceID().String() != pageTrace || sc.TraceFlags() != trace.FlagsSampled {
		t.Errorf("flags 03: %v %v, want the page's trace, sampled only", sc.TraceID(), sc.TraceFlags())
	}
}

// Each device has requestsMost traced requests a minute; another device has its own, and the next minute starts again.
func TestTracedRequestsAreBoundedPerDevice(t *testing.T) {
	var b requestBudget
	t0 := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	for i := range requestsMost {
		if !b.take("device-1", t0.Add(time.Duration(i)*time.Millisecond)) {
			t.Fatalf("request %d refused", i)
		}
	}
	if b.take("device-1", t0.Add(59*time.Second)) || !b.take("device-2", t0.Add(59*time.Second)) ||
		!b.take("device-1", t0.Add(time.Minute)) {
		t.Error("the bound is not per device and per minute")
	}
}

// A sampled request over its device's limit is served untraced and counted; one its page did not sample is not counted,
// as it would leave no span anyway.
func TestSampledRequestsOverTheLimitAreCounted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) { // the minute stands still
		traced(t, sdktrace.AlwaysSample())
		count := counted(t, current.Load())
		ask := func(flags string) bool {
			in := pageRequest("00-" + pageTrace + "-" + pageSpan + "-" + flags)
			out, done := Request(in, "device-1", sendRoute)
			done(http.StatusOK)
			return out != in
		}
		for i := range requestsMost {
			if !ask("01") {
				t.Fatalf("request %d not traced", i)
			}
		}
		if n := count(metricRequestsOver); n != 0 {
			t.Errorf("%d counted within the limit", n)
		}
		if ask("01") || ask("01") || ask("00") {
			t.Error("traced over the limit")
		}
		if n := count(metricRequestsOver); n != 2 {
			t.Errorf("%d counted over the limit, want 2", n)
		}
	})
}

// counted gives r instruments of its own and reads a counter's sum from them.
func counted(t *testing.T, r *Run) func(metricDef) int64 {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	r.inst = newInstruments(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)).Meter(scopeName))
	return func(d metricDef) (sum int64) {
		var rm metricdata.ResourceMetrics
		if err := reader.Collect(context.Background(), &rm); err != nil {
			t.Fatal(err)
		}
		for _, sm := range rm.ScopeMetrics {
			for _, m := range sm.Metrics {
				if data, ok := m.Data.(metricdata.Sum[int64]); ok && m.Name == d.name {
					for _, p := range data.DataPoints {
						sum += p.Value
					}
				}
			}
		}
		return sum
	}
}

func hasAttr(kvs []attribute.KeyValue, want attribute.KeyValue) bool {
	for _, kv := range kvs {
		if kv == want {
			return true
		}
	}
	return false
}

func TestItemsReadTagsOnlyATracedRequestsSpan(t *testing.T) {
	const itemsRoute = "GET /api/v1/sessions/{mid}/{sid}/items"
	exp := traced(t, sdktrace.ParentBased(sdktrace.TraceIDRatioBased(0)))
	r, done := Request(pageRequest("00-"+pageTrace+"-"+pageSpan+"-01"), "device-1", itemsRoute)
	ItemsRead(r.Context(), "latest", "rev")
	done(http.StatusOK)
	r, done = Request(pageRequest("00-"+pageTrace+"-"+pageSpan+"-01"), "device-1", itemsRoute)
	ItemsRead(r.Context(), "navigation", "")
	done(http.StatusOK)
	ItemsRead(pageRequest().Context(), "latest", "hit") // not traced: nothing to tag, nothing breaks

	spans := exp.GetSpans()
	if len(spans) != 2 {
		t.Fatalf("spans = %d, want 2", len(spans))
	}
	first, second := spans[0].Attributes, spans[1].Attributes
	if !hasAttr(first, attribute.String("persona.items.read", "latest")) || !hasAttr(first, attribute.String("persona.items.cache", "rev")) {
		t.Fatalf("the first read's span: %v", first)
	}
	if !hasAttr(second, attribute.String("persona.items.read", "navigation")) {
		t.Fatalf("the navigation read's span: %v", second)
	}
	for _, kv := range second {
		if kv.Key == "persona.items.cache" {
			t.Fatalf("a read the cache never sees carries no cache answer: %v", second)
		}
	}
}
