package autonomy_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nwverse/persona/server/internal/assistant/autonomy"
)

func TestUnattendedReportNamesTheFirstTen(t *testing.T) {
	var list []autonomy.UnattendedItem
	for i := range autonomy.UnattendedListed + 3 {
		list = append(list, autonomy.NewUnattendedItem(fmt.Sprintf("t%d", i), "task", "lead1"))
	}
	r := autonomy.FormatUnattendedReport(list, nil)
	if !strings.Contains(r, "\n- and 3 more") || strings.Contains(r, "t10 ") {
		t.Fatalf("report:\n%s", r)
	}
}
