package service

import (
	"fmt"
	"time"

	e "github.com/koderover/zadig/v2/pkg/tool/errors"
)

const valueDashboardMinYear = 2000

// ValuePeriod 是价值大盘的统计期间：当年从 1 月 1 日到当前时间，往年为整年。时间按服务端时区计算。
type ValuePeriod struct {
	Year  int
	Start time.Time
	// End 不包含在统计期间内，查询时使用 [Start, End)。
	End time.Time
}

func newValuePeriod(year int, now time.Time) (*ValuePeriod, error) {
	if year < valueDashboardMinYear || year > now.Year() {
		return nil, e.NewWithDesc(e.ErrInvalidParam, fmt.Sprintf("year 必须在 %d 到 %d 之间", valueDashboardMinYear, now.Year()))
	}

	start := time.Date(year, time.January, 1, 0, 0, 0, 0, now.Location())
	end := start.AddDate(1, 0, 0)
	if year == now.Year() {
		end = now
	}
	return &ValuePeriod{Year: year, Start: start, End: end}, nil
}
