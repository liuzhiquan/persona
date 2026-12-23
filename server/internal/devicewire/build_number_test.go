package devicewire_test

import (
	"strconv"
	"testing"

	"github.com/nwverse/persona/server/internal/devicewire"
	"github.com/nwverse/persona/server/internal/update"
)

// validBuild keeps update.ParseNumber's rule without importing it (a contract package imports no business package).
func TestValidBuildNumberMatchesUpdate(t *testing.T) {
	for _, n := range []int64{0, 42, -1, 202611230942, 202611239942, 202602290000, 202402290000, 202612312359, 202612312360,
		999999999999, 100000000000, 99999999999, 1000000000000, -20261123094} {
		_, err := update.ParseNumber(strconv.FormatInt(n, 10))
		if got := devicewire.ValidBuild(n); got != (err == nil) {
			t.Errorf("validBuild(%d) = %v, update.ParseNumber says %v", n, got, err)
		}
	}
}
