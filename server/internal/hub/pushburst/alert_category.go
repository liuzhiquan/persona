package pushburst

import "github.com/nwverse/persona/server/internal/extwire"

// Stable machine-readable codes for the two category refusals. They are untyped string constants like the Hub's
// other error codes; the protocol docs list them with the POST /api/v1/notify row.
const (
	AlertCategoryRequired = "category_required"
	AlertUnknownCategory  = "unknown_category"
)

// ResolveAlertCategory resolves one notify request's category against the report of the caller's manager. It returns
// the category's priority ("" when no priority applies), whether the category's contribution switch is off, and a
// non-empty error code when the request must be refused with 400.
//
// The six resolution cases of design 6.4:
//  1. no report or the report predates notify_categories_declared (an older manager): unchecked, accepted;
//  2. the report lists no category for this extension (its report has not caught up after an upgrade): unchecked;
//  3. the extension has categories and the request names none: AlertCategoryRequired;
//  4. the named id is not among the extension's categories: AlertUnknownCategory;
//  5. the category is switched off: off=true, and the caller answers {sent:false, reason:"muted"};
//  6. otherwise the priority is returned and the alert is delivered.
func ResolveAlertCategory(report *extwire.Report, extension, category string) (priority string, off bool, code string) {
	if report == nil || !report.NotifyCategoriesDeclared {
		return "", false, ""
	}
	var cats []extwire.ExtensionAlertCategory
	for _, c := range report.NotifyCategories {
		if string(c.Extension) == extension {
			cats = append(cats, c)
		}
	}
	if category == "" {
		if len(cats) > 0 {
			return "", false, AlertCategoryRequired
		}
		return "", false, ""
	}
	// The extension declares no categories in this report: accept the named category unchecked (case 2).
	if len(cats) == 0 {
		return "", false, ""
	}
	for _, c := range cats {
		if string(c.ID) != category {
			continue
		}
		return string(c.Priority), !c.Enabled, ""
	}
	return "", false, AlertUnknownCategory
}
