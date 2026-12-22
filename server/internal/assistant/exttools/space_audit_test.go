package exttools

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/proto"
)

func TestAuditSpaceCatalog(t *testing.T) {
	var events []string
	logf := func(format string, args ...any) { events = append(events, fmt.Sprintf(format, args...)) }
	full := []proto.Tool{{Name: "kb_search"}, {Name: "kb_get"}, {Name: "decisions_query"}}
	space := func() string { return "space-a" }
	AuditSpaceCatalog(logf, true, space, full)
	AuditSpaceCatalog(logf, true, func() string { return "" }, nil)
	AuditSpaceCatalog(logf, false, nil, nil)
	if len(events) != 0 {
		t.Fatalf("events = %v", events)
	}
	if got := AuditSpaceCatalog(logf, true, space, full[:1]); len(got) != 1 {
		t.Fatalf("catalog changed: %v", got)
	}
	if len(events) != 1 || !strings.Contains(events[0], "missing=kb_get,decisions_query") {
		t.Fatalf("events = %v", events)
	}
}
