package contextbudget

import (
	"strings"
	"time"

	"github.com/nwverse/persona/server/internal/lazyre"
)

// timeLine is the time a context starts with, in each form its templates write it (prompts/assistant snapshot.md,
// snapshot_direct.md, space_context.md): the label, the date, the weekday with what is around it, the clock and the zone.
var timeLine = lazyre.New(`(?m)^(- (?:现在：|現在：|Now：|Now: ))\d{4}-\d{2}-\d{2}( 周|（| )([^ ）]+)( |）)\d{2}:\d{2}( ?[（(])([^（）()\n]+)([）)])$`) // i18n-ignore

var (
	chineseWeekdays  = [7]string{"日", "一", "二", "三", "四", "五", "六"} // i18n-ignore
	japaneseWeekdays = [7]string{"日", "月", "火", "水", "木", "金", "土"} // i18n-ignore
)

// timeLabel is how a line that says what time it is starts.
var timeLabel = lazyre.New(`(?m)^- (?:现在|現在|Now)[：:]`) // i18n-ignore

// atTime is text with its time line at now, in the zone the line names. A text that never says the time (a task's own
// conversation) is as it was; false when it has a time line that cannot be read.
func atTime(text string, now time.Time) (string, bool) {
	m := timeLine.FindStringSubmatchIndex(text)
	if m == nil {
		return text, !timeLabel.MatchString(text)
	}
	part := func(i int) string { return text[m[2*i]:m[2*i+1]] }
	loc, err := time.LoadLocation(part(6))
	if err != nil {
		return "", false
	}
	now = now.In(loc)
	weekday := now.Format("Mon")
	switch {
	case strings.HasSuffix(part(2), "周"): // i18n-ignore
		weekday = chineseWeekdays[now.Weekday()]
	case part(2) == "（": // i18n-ignore
		weekday = japaneseWeekdays[now.Weekday()]
	}
	line := part(1) + now.Format("2006-01-02") + part(2) + weekday + part(4) + now.Format("15:04") + part(5) + part(6) + part(7)
	return text[:m[0]] + line + text[m[1]:], true
}
