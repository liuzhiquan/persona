package integration_test

// Link the built-in modules: Health is opt-in since #38778, and its start and Tell paths refuse when the module is not
// in the build, so the Health cases here need it linked.
import (
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/healthhost"
	_ "github.com/nwverse/persona/server/internal/modules/all"
	"github.com/nwverse/persona/server/internal/moduleswitch"
)

func init() {
	if healthhost.InBuild(moduleswitch.Set{}) {
		return
	}
	healthhost.Provide(healthhost.ModuleID, func(healthhost.Host) healthhost.Layer {
		return &platformtest.HealthLayer{}
	})
}
