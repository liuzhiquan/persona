package updateprogram_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/db"
	"github.com/nwverse/persona/server/internal/hub/updateprogram"
	"github.com/nwverse/persona/server/internal/proto"
)

func TestMigrationContractFindingsBlocksDestructiveDDL(t *testing.T) {
	checks, err := updateprogram.MigrationContractFindings(func(db.Sets) ([]db.MigrationContractViolation, error) {
		return []db.MigrationContractViolation{
			{Part: "hub", Migration: "20261204000001_drop.sql", Rule: "drop_table", Detail: "DROP TABLE legacy"},
			{Part: "manager", Migration: "20261204000002_alter.sql", Rule: "alter_column_type", Detail: "ALTER TYPE"},
		}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(checks) != 2 ||
		checks[0].Code != proto.HubUpgradeCodeDatabaseIncompatible || checks[0].Severity != proto.HubUpgradeSeverityBlocking ||
		checks[0].Affected[0] != proto.HubUpgradeAffectedHubDatabase ||
		checks[1].Affected[0] != proto.HubUpgradeAffectedManagerDatabase {
		t.Fatalf("unexpected contract findings: %+v", checks)
	}
	okChecks, err := updateprogram.MigrationContractFindings(db.CheckEmbeddedMigrations)
	if err != nil || len(okChecks) != 0 {
		t.Fatalf("embedded migrations failed contract preflight: checks=%+v err=%v", okChecks, err)
	}
}
