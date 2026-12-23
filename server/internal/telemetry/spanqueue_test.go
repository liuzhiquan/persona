package telemetry

import (
	"context"
	"testing"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// heldExporter keeps every batch until it is let go, and counts the spans it was given.
type heldExporter struct {
	let   chan struct{}
	spans int // read after Shutdown only
}

func (x *heldExporter) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	<-x.let
	x.spans += len(spans)
	return nil
}

func (x *heldExporter) Shutdown(context.Context) error { return nil }

// While nothing leaves, spansMostWaiting spans wait and each one more is dropped and counted; every span that waited
// leaves, so the SDK dropped none of its own, and then there is room again.
func TestSpansTheQueueHasNoRoomForAreCounted(t *testing.T) {
	r := &Run{}
	current.Store(r)
	t.Cleanup(func() { current.CompareAndSwap(r, nil) })
	count := counted(t, r)
	exp := &heldExporter{let: make(chan struct{})}
	q := newSpanQueue(exp)
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(q))
	end := func(n int) {
		for range n {
			_, span := tp.Tracer(scopeName).Start(context.Background(), spanSend)
			span.End()
		}
	}
	end(spansMostWaiting)
	if n := count(metricSpansDropped); n != 0 {
		t.Errorf("%d dropped with room left", n)
	}
	end(3)
	if n := count(metricSpansDropped); n != 3 {
		t.Errorf("%d dropped, want 3", n)
	}
	close(exp.let)
	if err := tp.ForceFlush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := q.waiting.Load(); n != 0 {
		t.Errorf("%d still waiting after a flush", n)
	}
	end(5)
	if err := tp.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
	if want := spansMostWaiting + 5; exp.spans != want || count(metricSpansDropped) != 3 {
		t.Errorf("%d spans left, %d dropped; want %d, 3", exp.spans, count(metricSpansDropped), want)
	}
}
