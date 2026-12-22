// Package healthtest provides deterministic fakes and shared route fixtures
// for the Health feature slices. It is test support: production code does not
// import it.
//
//persona:layer testkit
package healthtest

import (
	"context"
	"sync"
	"time"

	"github.com/nwverse/persona/sdk/go/wire"

	"github.com/nwverse/persona-extensions/extensions/health/internal/healthapi"
)

// Access is an in-memory capability set. An absent capability is denied.
type Access map[healthapi.Capability]bool

// Allows implements healthapi.Access.
func (a Access) Allows(capability healthapi.Capability) bool { return a[capability] }

// Allow returns an Access set containing capabilities.
func Allow(capabilities ...healthapi.Capability) Access {
	a := Access{}
	for _, capability := range capabilities {
		a[capability] = true
	}
	return a
}

// Clock is a fixed, concurrency-safe healthapi.Clock.
type Clock struct {
	mu  sync.Mutex
	now time.Time
}

// NewClock returns a clock fixed at at.
func NewClock(at time.Time) *Clock { return &Clock{now: at} }

// Now implements healthapi.Clock.
func (c *Clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

// Set moves the clock.
func (c *Clock) Set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = at
}

// Status is a programmable healthapi.StatusProvider.
type Status struct {
	mu     sync.Mutex
	Calls  int
	Value  healthapi.Status
	Err    error
	Locale string
	Now    time.Time
}

// HealthStatus implements healthapi.StatusProvider.
func (s *Status) HealthStatus(_ context.Context, req healthapi.StatusRequest) (healthapi.Status, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Calls++
	s.Locale = req.Locale
	s.Now = req.Now
	return s.Value, s.Err
}

// CallCount returns the number of home status requests.
func (s *Status) CallCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Calls
}

// LastRequest returns the locale and clock reading of the most recent call.
func (s *Status) LastRequest() (string, time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Locale, s.Now
}

// Page records routing calls and can substitute feature behavior. The zero
// value is a valid read-only page with a minimal drawable view.
type Page struct {
	mu sync.Mutex

	RenderFn func(context.Context, healthapi.PageRequest) (*wire.View, error)
	ActionFn func(context.Context, healthapi.PageRequest) (*wire.ActionResult, error)
	WriteFn  func(action string) (healthapi.Capability, bool)

	renders []string
	actions []string
}

// Render implements healthapi.Page.
func (p *Page) Render(ctx context.Context, req healthapi.PageRequest) (*wire.View, error) {
	p.mu.Lock()
	p.renders = append(p.renders, req.State)
	fn := p.RenderFn
	p.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return PageView("Fixture"), nil
}

// Action implements healthapi.Page.
func (p *Page) Action(ctx context.Context, req healthapi.PageRequest) (*wire.ActionResult, error) {
	p.mu.Lock()
	p.actions = append(p.actions, req.Action)
	fn := p.ActionFn
	p.mu.Unlock()
	if fn != nil {
		return fn(ctx, req)
	}
	return &wire.ActionResult{Toast: "ok"}, nil
}

// WriteCapability implements healthapi.WritePage when WriteFn is set.
func (p *Page) WriteCapability(action string) (healthapi.Capability, bool) {
	p.mu.Lock()
	fn := p.WriteFn
	p.mu.Unlock()
	if fn == nil {
		return "", false
	}
	return fn(action)
}

// Calls returns the observed render states and action ids.
func (p *Page) Calls() (renders, actions []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.renders...), append([]string(nil), p.actions...)
}

// PageView is a minimal valid full-page view for contract tests.
func PageView(title string) *wire.View {
	return &wire.View{
		Title: title,
		Sections: []wire.Section{{Items: []wire.Component{
			{Type: "text", Text: "Fixture"},
		}}},
	}
}

// RouteCase is one shared routing fixture.
type RouteCase struct {
	Name    string
	State   string
	Area    healthapi.AreaID
	Page    string
	Legacy  bool
	Invalid bool
}

// RouteCases returns the compatibility shapes the root accepts. Feature
// packages can table-test their own state fields against the same fixtures.
func RouteCases() []RouteCase {
	return []RouteCase{
		{Name: "empty is home", Area: healthapi.AreaHome, Page: "home"},
		{Name: "explicit home", State: `{"page":"home"}`, Area: healthapi.AreaHome, Page: "home"},
		{Name: "legacy empty intake state", State: `{}`, Area: healthapi.AreaIntake, Page: "intake", Legacy: true},
		{Name: "legacy water", State: `{"kind":"water","days":7,"offset":0}`, Area: healthapi.AreaIntake, Page: "intake", Legacy: true},
		{Name: "legacy protein", State: `{"kind":"protein","days":30}`, Area: healthapi.AreaIntake, Page: "intake", Legacy: true},
		{Name: "intake settings", State: `{"page":"intake","kind":"water","edit":true}`, Area: healthapi.AreaIntake, Page: "intake"},
		{Name: "strength draft", State: `{"page":"strength.draft","draft":"d-1"}`, Area: healthapi.AreaStrength, Page: "strength.draft"},
		{Name: "archive", State: `{"page":"archive","seq":42}`, Area: healthapi.AreaArchive, Page: "archive"},
		{Name: "tell receipt", State: `{"page":"tell","id":"t-1"}`, Area: healthapi.AreaDevices, Page: "tell"},
		{Name: "workout receipt", State: `{"page":"workouts","id":"w-1"}`, Area: healthapi.AreaDevices, Page: "workouts"},
		{Name: "unknown area", State: `{"page":"future.thing"}`, Area: healthapi.AreaID("future"), Page: "future.thing"},
		{Name: "invalid json", State: `{"page":`, Invalid: true},
		{Name: "unknown legacy kind", State: `{"kind":"sleep"}`, Invalid: true},
	}
}
