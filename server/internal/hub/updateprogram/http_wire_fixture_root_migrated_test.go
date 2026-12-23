package updateprogram_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/nwverse/persona/server/internal/hub/updateprogram"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestHubUpgradeHTTPWireFixture(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "spec", "fixtures", "hub-upgrade", "http.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Cases []struct {
			Name string                   `json:"name"`
			HTTP updateprogram.StatusView `json:"http"`
		} `json:"cases"`
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&fixture); err != nil || len(fixture.Cases) != 1 {
		t.Fatalf("HTTP upgrade fixture: %v", err)
	}
	view := fixture.Cases[0].HTTP
	status := view.Upgrade
	if !view.CanUpdate || status == nil || !status.Risk.Valid() || len(status.AffectedClients) != 2 {
		t.Fatalf("lost HTTP upgrade information: %+v", view)
	}
	public := updateprogram.PublicUpgradeStatus(status)
	if public.Risk != proto.HubUpgradeRiskClientCompatWarning || public.NewlyIncompatibleCount != 1 || public.PreviouslyIncompatibleCount != 1 ||
		len(public.AffectedClients) != 0 || len(public.Checks) != 1 || public.Checks[0].NextStep != proto.HubUpgradeNextStepUpdateClient {
		t.Fatalf("wrong public projection: %+v", public)
	}
}
