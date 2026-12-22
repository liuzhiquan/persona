package pushburst_test

import (
	"testing"

	"github.com/nwverse/persona/server/internal/extwire"
	"github.com/nwverse/persona/server/internal/hub/pushburst"
)

// Migrated from server/internal/hub/notify_categories_test.go. The resolver takes the manager's reported categories
// directly, so the six resolution cases need no Hub or extension-report store.
// TestNotifyCategoriesAlertCategory covers the six resolution cases of design section 6.4 at the resolver itself.
func TestNotifyCategoriesAlertCategory(t *testing.T) {
	var report *extwire.Report
	keep := func(r *extwire.Report) { report = r }

	// Case 1a: no report at all (manager never reported).
	if p, off, code := pushburst.ResolveAlertCategory(report, "cat-ext", "reminders"); p != "" || off || code != "" {
		t.Fatalf("nil report: priority=%q off=%v code=%q", p, off, code)
	}

	// Case 1b: an older manager reports without the declared flag, even with category rows present.
	keep(&extwire.Report{NotifyCategories: []extwire.ExtensionAlertCategory{testCategory("reminders", "P2", true)}})
	if p, off, code := pushburst.ResolveAlertCategory(report, "cat-ext", "anything"); p != "" || off || code != "" {
		t.Fatalf("older manager: priority=%q off=%v code=%q", p, off, code)
	}

	// Case 2: the report declares categories but lists none for this extension (report not caught up).
	keep(testCategoryReport(
		extwire.ExtensionAlertCategory{Extension: "other-ext", ID: "news", Priority: extwire.ExtensionAlertPriorityP1, Enabled: true},
	))
	if p, off, code := pushburst.ResolveAlertCategory(report, "cat-ext", "anything"); p != "" || off || code != "" {
		t.Fatalf("extension absent from report: priority=%q off=%v code=%q", p, off, code)
	}

	// The extension now has two categories.
	keep(testCategoryReport(
		testCategory("reminders", "P2", true),
		testCategory("failures", "P0", false),
	))

	// Case 3: categories declared, request names none -> category_required.
	if p, off, code := pushburst.ResolveAlertCategory(report, "cat-ext", ""); code != pushburst.AlertCategoryRequired || p != "" || off {
		t.Fatalf("missing category: priority=%q off=%v code=%q", p, off, code)
	}

	// Case 4: named id is not declared -> unknown_category.
	if p, off, code := pushburst.ResolveAlertCategory(report, "cat-ext", "nope"); code != pushburst.AlertUnknownCategory || p != "" || off {
		t.Fatalf("unknown category: priority=%q off=%v code=%q", p, off, code)
	}

	// Case 5: switched-off category -> its priority is still returned but off=true and no code.
	if p, off, code := pushburst.ResolveAlertCategory(report, "cat-ext", "failures"); p != "P0" || !off || code != "" {
		t.Fatalf("disabled category: priority=%q off=%v code=%q", p, off, code)
	}

	// Case 6: enabled category -> priority and off=false.
	if p, off, code := pushburst.ResolveAlertCategory(report, "cat-ext", "reminders"); p != "P2" || off || code != "" {
		t.Fatalf("enabled category: priority=%q off=%v code=%q", p, off, code)
	}

	// A different extension with no categories in the report is case 2: any category (or none) is accepted unchecked.
	if p, off, code := pushburst.ResolveAlertCategory(report, "other-ext", "reminders"); p != "" || off || code != "" {
		t.Fatalf("other extension with a category but no reported categories: priority=%q off=%v code=%q", p, off, code)
	}
	if _, _, code := pushburst.ResolveAlertCategory(report, "other-ext", ""); code != "" {
		t.Fatalf("other extension without a category but no reported categories: code=%q, want accepted", code)
	}

	// With both extensions reported, a category id belonging to cat-ext is unknown to other-ext.
	keep(testCategoryReport(
		testCategory("reminders", "P2", true),
		testCategory("failures", "P0", false),
		extwire.ExtensionAlertCategory{Extension: "other-ext", ID: "digest", Priority: extwire.ExtensionAlertPriorityP1, Enabled: true},
	))
	if _, _, code := pushburst.ResolveAlertCategory(report, "other-ext", "reminders"); code != pushburst.AlertUnknownCategory {
		t.Fatalf("cross-extension category id: code=%q, want %q", code, pushburst.AlertUnknownCategory)
	}
	if p, off, code := pushburst.ResolveAlertCategory(report, "other-ext", "digest"); p != "P1" || off || code != "" {
		t.Fatalf("other extension's own category: priority=%q off=%v code=%q", p, off, code)
	}
}

func testCategoryReport(cats ...extwire.ExtensionAlertCategory) *extwire.Report {
	return &extwire.Report{NotifyCategoriesDeclared: true, NotifyCategories: cats}
}

func testCategory(id, priority string, enabled bool) extwire.ExtensionAlertCategory {
	return extwire.ExtensionAlertCategory{
		Extension:     "cat-ext",
		ExtensionName: "Cat Extension",
		ID:            extwire.ExtensionAlertCategoryID(id),
		Title:         "Category " + id,
		Priority:      extwire.ExtensionAlertPriority(priority),
		Enabled:       enabled,
	}
}
