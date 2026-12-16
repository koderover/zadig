package service

import (
	"context"
	"math"
	"time"

	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/tool/log"
)

type ValueReleaseOverview struct {
	// Total 是发布次数，口径与价值测算中的发布次数一致。
	Total int64 `json:"total"`
	// AverageDuration 是平均执行耗时，单位秒；没有发布时为 0。
	AverageDuration int64                `json:"average_duration"`
	Monthly         []*ValueReleaseMonth `json:"monthly"`
}

type ValueReleaseMonth struct {
	Month string `json:"month"`
	Count int64  `json:"count"`
}

// GetValueReleaseOverview 统计某一年的生产环境发布，供发布概况卡片使用。
func GetValueReleaseOverview(ctx context.Context, year int) (*ValueReleaseOverview, error) {
	period, err := newValuePeriod(year, time.Now())
	if err != nil {
		return nil, err
	}

	releases, err := listValueReleases(ctx, period)
	if err != nil {
		log.Errorf("统计 %d 年发布概况失败: %v", year, err)
		return nil, e.NewWithDesc(e.ErrInternalError, "发布概况统计失败，请稍后重试")
	}
	return summarizeValueReleases(period, releases), nil
}

// summarizeValueReleases 汇总发布次数、平均执行耗时和每月发布次数。
//   - 平均执行耗时只取耗时大于 0 的发布，缺少起止时间的记录不参与平均。
//   - 每月发布次数包含统计期间内的每个月，没有发布的月份为 0，按月份从早到晚排列；当年只到当前月份。
func summarizeValueReleases(period *ValuePeriod, releases []*valueRelease) *ValueReleaseOverview {
	monthly := make([]*ValueReleaseMonth, 0, 12)
	monthIndex := make(map[string]*ValueReleaseMonth, 12)
	lastDay := period.End.Add(-time.Second)
	for month := period.Start; !month.After(lastDay); month = month.AddDate(0, 1, 0) {
		item := &ValueReleaseMonth{Month: month.Format("2006-01")}
		monthly = append(monthly, item)
		monthIndex[item.Month] = item
	}

	var durationCount, totalDuration int64
	for _, release := range releases {
		if item, ok := monthIndex[time.Unix(release.Time, 0).In(period.Start.Location()).Format("2006-01")]; ok {
			item.Count++
		}
		if release.Duration > 0 {
			durationCount++
			totalDuration += release.Duration
		}
	}

	resp := &ValueReleaseOverview{Total: int64(len(releases)), Monthly: monthly}
	if durationCount > 0 {
		resp.AverageDuration = int64(math.Round(float64(totalDuration) / float64(durationCount)))
	}
	return resp
}
