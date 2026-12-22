package updateprogram_test

import (
	"os"
	"testing"

	"github.com/nwverse/persona/server/internal/testhome"
)

// TestMain keeps identity.HomeDir off the developer's real ~/.persona; tests that need a home set PERSONA_HOME themselves.
// Database tests call dbtest.Own or upgradetest.Database directly, so dbtest.Main's shared-database fallback lock would
// deadlock their nested Own calls when the role cannot create databases.
func TestMain(m *testing.M) {
	os.Exit(testhome.Main(m.Run))
}
