package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAPICancellationBeforeRecordRun(t *testing.T) {
	a, tf, handler := newAPIApp(t)
	tf.f.setSelected([]string{"m-1a2b"})
	seedExplicitRunForCancellation(t, a)
	ctx, cancel := context.WithCancel(context.Background())
	a.fleet.nodes = cancelAfterNodes{fakeNodes: tf.nodes, cancel: cancel}
	req := httptest.NewRequest(http.MethodGet, "/search/laptop-zc/persona-extensions/conversation?q=quota", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestTimeout || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatalf("cancelled API response = %d %s, ctx=%v", rec.Code, rec.Body.String(), ctx.Err())
	}
	assertExplicitRunUnchangedAfterCancellation(t, a)
}
