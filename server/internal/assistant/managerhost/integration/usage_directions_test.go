package integration_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/db/dbtest"
	"github.com/nwverse/persona/server/internal/devices"
	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/proto"
	"github.com/nwverse/persona/server/internal/usagemeter"
)

func TestUsageDirectionsManualAndUnknownPostgres(t *testing.T) {
	dsn := os.Getenv(dbtest.Env)
	if dsn == "" {
		t.Skip("test database is required")
	}
	ctx := t.Context()
	store, err := db.Open(ctx, dsn, db.AllSets)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := store.TruncateForTest(ctx); err != nil {
		t.Fatal(err)
	}
	counts := func(n int64) devicewire.UsageTokens {
		return devicewire.UsageTokens{Input: n, Output: 2 * n, CacheRead: 3 * n, CacheWrite: 4 * n, Requests: int(n)}
	}
	total := counts(12)
	bucket := proto.UsageBucket{Minute: time.Now().UTC().Truncate(time.Minute).Unix(), Agent: "claude", Model: "model", Dir: "/repo/shared", Input: total.Input, Output: total.Output, CacheRead: total.CacheRead, CacheWrite: total.CacheWrite, Requests: total.Requests}
	shards := map[string]proto.UsageCounts{"cli": proto.UsageCounts(counts(5)), "orphan": proto.UsageCounts(counts(7))}
	lookup := func(_, sid string, _ int64) devicewire.UsageOwner {
		role := devicewire.UsageUnknown
		if sid == "cli" {
			role = devicewire.UsageManual
		}
		return devicewire.UsageOwner{DirectionID: devicewire.UsageUnassigned, Role: role}
	}
	w := db.UsageWrite{Machine: "box", Buckets: []proto.UsageBucket{bucket}, SessionShards: []map[string]proto.UsageCounts{shards}, OwnerLookup: lookup, Directions: [][]devicewire.UsageAllocation{usagemeter.Allocate("box", bucket, shards, lookup)}}
	if rejected, err := store.PutUsages(ctx, []db.UsageWrite{w}); err != nil || len(rejected) > 0 {
		t.Fatalf("write: %v %v", rejected, err)
	}
	d := devices.New(devices.Options{Store: store})
	rec := httptest.NewRecorder()
	d.Handler(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/api/v1/usage/directions", nil))
	var reply devicewire.UsageDirectionsReply
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &reply) != nil {
		t.Fatalf("GET directions: %d %s", rec.Code, rec.Body.String())
	}
	u := reply.Usage
	if !u.Stored || u.Total != total || u.NotSplit != (devicewire.UsageTokens{}) || len(u.Directions) != 1 {
		t.Fatalf("usage conservation: %+v", u)
	}
	dir := u.Directions[0]
	if dir.DirectionID != devicewire.UsageUnassigned || dir.Total != total || len(dir.Roles) != 2 {
		t.Fatalf("unassigned: %+v", dir)
	}
	roles := map[devicewire.UsageRole]devicewire.UsageTokens{}
	for _, p := range dir.Roles {
		roles[p.Role] = p.Tokens
	}
	if roles[devicewire.UsageManual] != counts(5) || roles[devicewire.UsageUnknown] != counts(7) {
		t.Fatalf("manual and unknown: %+v", roles)
	}
}
