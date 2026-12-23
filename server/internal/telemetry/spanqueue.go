package telemetry

import (
	"context"
	"sync/atomic"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
)

// spansMostWaiting is how many ended spans may wait to leave, the batch being sent among them: the SDK's own defaults
// for its queue and a batch, together.
const spansMostWaiting = sdktrace.DefaultMaxQueueSize + sdktrace.DefaultMaxExportBatchSize

// spanQueue is the SDK's batch processor with the spans it has no room for counted (metricSpansDropped): the SDK drops
// them and tells nobody. The count of those waiting is kept here, and the SDK's queue has room for all of them, so
// what is dropped is dropped here.
type spanQueue struct {
	sdktrace.SpanProcessor
	waiting atomic.Int64
}

// newSpanQueue is the queue a run's spans leave through to next.
func newSpanQueue(next sdktrace.SpanExporter) *spanQueue {
	q := &spanQueue{}
	q.SpanProcessor = sdktrace.NewBatchSpanProcessor(leavingExporter{SpanExporter: next, waiting: &q.waiting},
		sdktrace.WithMaxQueueSize(spansMostWaiting))
	return q
}

func (q *spanQueue) OnEnd(s sdktrace.ReadOnlySpan) {
	if !s.SpanContext().IsSampled() {
		return // the SDK takes none of these
	}
	if q.waiting.Add(1) > spansMostWaiting {
		q.waiting.Add(-1)
		if in := meterOf(); in != nil {
			in.spansDropped.Add(context.Background(), 1)
		}
		return
	}
	q.SpanProcessor.OnEnd(s)
}

// leavingExporter takes the spans of each batch off the count once next is done with them, sent or not: the SDK keeps
// no batch for another try.
type leavingExporter struct {
	sdktrace.SpanExporter
	waiting *atomic.Int64
}

func (x leavingExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	defer x.waiting.Add(-int64(len(spans)))
	return x.SpanExporter.ExportSpans(ctx, spans)
}
