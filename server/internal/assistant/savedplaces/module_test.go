package savedplaces_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/kernel/seam"
	"github.com/nwverse/persona/server/internal/assistant/platform/platformtest"
	"github.com/nwverse/persona/server/internal/assistant/savedplaces"
	"github.com/nwverse/persona/server/internal/domainkit/defect"
)

// kernelPorts are a test registry's ports; the tool registration uses none of them.
type kernelPorts struct{}

func (kernelPorts) Install(seam.Route)                      {}
func (kernelPorts) Full(*http.Request) bool                 { return true }
func (kernelPorts) Write(http.ResponseWriter, error, error) {}
func (kernelPorts) Report(*http.Request, defect.Defect)     {}

func newModule(t *testing.T) *savedplaces.Component {
	t.Helper()
	base := platformtest.NewBase(t)
	return savedplaces.New(base.Store)
}

// The component registers both place tools under their frozen names and answers them through the kernel exactly as
// the central cases did: the empty list is the model-facing line, and save_place adds a place.
func TestModuleRegistersBothPlaceToolsThroughTheKernel(t *testing.T) {
	m := newModule(t)
	reg := seam.NewRegistry(kernelPorts{}, kernelPorts{}, kernelPorts{}, kernelPorts{})
	reg.Register(m)
	reg.Seal()

	out, ok, err := reg.RunTool(context.Background(), savedplaces.ListToolName, json.RawMessage(`{}`))
	if !ok || err != nil {
		t.Fatalf("RunTool list_places: ok=%v err=%v out=%q", ok, err, out)
	}
	if !strings.Contains(out, "No saved places") {
		t.Fatalf("empty list answer = %q", out)
	}
	out, ok, err = reg.RunTool(context.Background(), savedplaces.SaveToolName,
		json.RawMessage(`{"name":"home","latitude":31.23,"longitude":121.47}`))
	if !ok || err != nil || !strings.HasPrefix(out, "Saved") {
		t.Fatalf("RunTool save_place: ok=%v err=%v out=%q", ok, err, out)
	}
}

// A saved place read through the registered tool is the component's ListTool answer.
func TestModuleListPlacesAnswersSavedPlaces(t *testing.T) {
	base := platformtest.NewBase(t)
	c := savedplaces.New(base.Store)
	if _, err := c.SaveTool(context.Background(), json.RawMessage(`{"name":"home","latitude":31.23,"longitude":121.47}`)); err != nil {
		t.Fatal(err)
	}
	reg := seam.NewRegistry(kernelPorts{}, kernelPorts{}, kernelPorts{}, kernelPorts{})
	reg.Register(c)
	reg.Seal()

	out, ok, err := reg.RunTool(context.Background(), savedplaces.ListToolName, json.RawMessage(`{}`))
	if !ok || err != nil {
		t.Fatalf("RunTool: ok=%v err=%v", ok, err)
	}
	var listed struct {
		Places []map[string]any `json:"places"`
	}
	if json.Unmarshal([]byte(out), &listed) != nil || len(listed.Places) != 1 || listed.Places[0]["name"] != "home" {
		t.Fatalf("listed = %q", out)
	}
}

// list_places is registered once in a registry: a second module taking the same tool is a defect.
func TestModuleToolNameIsTakenOnce(t *testing.T) {
	m := newModule(t)
	p := kernelPorts{}
	reg := seam.NewRegistry(p, p, p, p)
	reg.Register(m)
	raises(t, `"list_places" is registered twice, by "saved-places" and "other-list"`, func() {
		reg.Register(toolOwner(savedplaces.ListToolName))
	})
}

type toolOwner string

func (n toolOwner) Name() seam.ModuleName { return seam.NewModuleName("other-list") }
func (n toolOwner) Register(k seam.Kernel) {
	k.Tool(seam.NewTool(string(n), func(context.Context, json.RawMessage) (string, error) { return "", nil }))
}

func raises(t *testing.T, want string, f func()) {
	t.Helper()
	defer func() {
		d, ok := recover().(defect.Defect)
		if !ok {
			t.Fatalf("want a defect.Defect containing %q, got none", want)
		}
		if !strings.Contains(d.Error(), want) {
			t.Fatalf("defect %q does not say %q", d.Error(), want)
		}
	}()
	f()
}
