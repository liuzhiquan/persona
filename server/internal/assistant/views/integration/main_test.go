//go:build !assistant_shard || assistant_cards_views

package integration

import (
	"os"
	"testing"

	"github.com/nwverse/persona/server/internal/db/dbtest"
)

func TestMain(m *testing.M) { os.Exit(dbtest.Main(m)) }
