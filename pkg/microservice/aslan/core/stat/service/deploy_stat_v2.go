/*
Copyright 2024 The KodeRover Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package service

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	templaterepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb/template"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/stat/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/stat/repository/mongodb"
	"github.com/koderover/zadig/v2/pkg/util"
)

// CreateWeeklyDeployStat creates deploy stats for both testing and production envs. Note that this function MUST be
// called in Monday otherwise it will CREATE STATS FOR INVALID DATE MAKING THE WHOLE STATS UNUSABLE.
func CreateWeeklyDeployStat(log *zap.SugaredLogger) error {
	projects, err := templaterepo.NewProductColl().List()
	if err != nil {
		log.Errorf("failed to list project list to create deploy stats, error: %s", err)
		return fmt.Errorf("failed to list project list to create deploy stats")
	}

	failedProjects := make([]string, 0)
	for _, project := range projects {
		testDeployStat, productionDeployStat, err := generateWeeklyDeployStatByProduct(project.ProductName, log)
		if err != nil {
			log.Errorf("failed to generate weekly deploy stat for project: %s, error: %s", project.ProjectName, err)
			// in order to minimize the damage dealt from unexpected errors, the error will not be returned immediately, the failed project list will be returned in final error
			failedProjects = append(failedProjects, project.ProductName)
			continue
		}

		inserted := false
		err = mongodb.NewWeeklyDeployStatColl().Upsert(testDeployStat)
		if err != nil {
			log.Errorf("failed to insert weekly deploy stat for project: %s, error: %s", project.ProjectName, err)
			// in order to minimize the damage dealt from unexpected errors, the error will not be returned immediately, the failed project list will be returned in final error
			failedProjects = append(failedProjects, project.ProductName)
			inserted = true
		}

		err = mongodb.NewWeeklyDeployStatColl().Upsert(productionDeployStat)
		if err != nil {
			log.Errorf("failed to insert weekly production deploy stat for project: %s, error: %s", project.ProjectName, err)
			// in order to minimize the damage dealt from unexpected errors, the error will not be returned immediately, the failed project list will be returned in final error
			if !inserted {
				failedProjects = append(failedProjects, project.ProductName)
			}
		}
	}

	if len(failedProjects) > 0 {
		return fmt.Errorf("failed to do full deploy stats, failed projects: %s", strings.Join(failedProjects, ", "))
	}

	return nil
}

// CreateMonthlyDeployStat creates deploy stats for both testing and production envs.
func CreateMonthlyDeployStat(log *zap.SugaredLogger) error {
	projects, err := templaterepo.NewProductColl().List()
	if err != nil {
		log.Errorf("failed to list project list to create deploy stats, error: %s", err)
		return fmt.Errorf("failed to list project list to create deploy stats")
	}

	failedProjects := make([]string, 0)
	for _, project := range projects {
		testDeployStat, productionDeployStat, err := generateMonthlyDeployStatByProduct(project.ProductName, log)
		if err != nil {
			log.Errorf("failed to generate weekly deploy stat for project: %s, error: %s", project.ProjectName, err)
			// in order to minimize the damage dealt from unexpected errors, the error will not be returned immediately, the failed project list will be returned in final error
			failedProjects = append(failedProjects, project.ProductName)
			continue
		}

		inserted := false
		err = mongodb.NewMonthlyDeployStatColl().Upsert(testDeployStat)
		if err != nil {
			log.Errorf("failed to insert weekly deploy stat for project: %s, error: %s", project.ProjectName, err)
			// in order to minimize the damage dealt from unexpected errors, the error will not be returned immediately, the failed project list will be returned in final error
			failedProjects = append(failedProjects, project.ProductName)
			inserted = true
		}

		err = mongodb.NewMonthlyDeployStatColl().Upsert(productionDeployStat)
		if err != nil {
			log.Errorf("failed to insert weekly production deploy stat for project: %s, error: %s", project.ProjectName, err)
			// in order to minimize the damage dealt from unexpected errors, the error will not be returned immediately, the failed project list will be returned in final error
			if !inserted {
				failedProjects = append(failedProjects, project.ProductName)
			}
		}
	}

	if len(failedProjects) > 0 {
		return fmt.Errorf("failed to do full deploy stats, failed projects: %s", strings.Join(failedProjects, ", "))
	}

	return nil
}

func GetDeployHeathStats(startTime, endTime int64, projects []string, production config.ProductionType, log *zap.SugaredLogger) (*DeployHealthStat, error) {
	deployJobs, err := commonrepo.NewJobInfoColl().GetDeployJobs(startTime, endTime, projects, production)
	if err != nil {
		log.Errorf("failed to get deploy jobs to calculate health stats, error: %s", err)
		return nil, fmt.Errorf("failed to get deploy jobs to calculate health stats, error: %s", err)
	}

	var (
		success = 0
		failure = 0
	)
	for _, job := range deployJobs {
		switch job.Status {
		case string(config.StatusPassed):
			success++
		case string(config.StatusFailed):
			failure++
		case string(config.StatusTimeout):
			failure++
		}
	}

	resp := &DeployHealthStat{
		Success: success,
		Failure: failure,
	}

	return resp, nil
}

func GetTopDeployedService(startTime, endTime int64, projects []string, top int, production config.ProductionType, log *zap.SugaredLogger) ([]*commonmodels.ServiceDeployCountWithStatus, error) {
	deployJobs, err := commonrepo.NewJobInfoColl().GetTopDeployedService(startTime, endTime, projects, production, top)
	if err != nil {
		log.Errorf("failed to get top deploy jobs, error: %s", err)
		return nil, fmt.Errorf("failed to get top deploy jobs, error: %s", err)
	}

	return deployJobs, nil
}

func GetTopDeployFailuresByService(startTime, endTime int64, projects []string, top int, production config.ProductionType, log *zap.SugaredLogger) ([]*commonmodels.ServiceDeployCountWithStatus, error) {
	deployJobs, err := commonrepo.NewJobInfoColl().GetTopDeployFailedService(startTime, endTime, projects, production, top)
	if err != nil {
		log.Errorf("failed to get top deploy jobs, error: %s", err)
		return nil, fmt.Errorf("failed to get top deploy jobs, error: %s", err)
	}

	return deployJobs, nil
}

// GetDeployWeeklyTrend 返回 [startTime, endTime) 内每周的部署次数，日期取每段的第一天：
//   - 完整的周复用每周统计。每周统计由定时任务在周一生成，统计上周一到周日，create_time 为该周周日 23:59:59。
//   - 开始时间所在的那周如果不完整（例如价值大盘按年查看，1 月 1 日不是周一），只统计开始时间之后的部分，不混入上一年的数据。
//   - 结束时间所在的那周，每周统计还没有生成（本周）或只需要其中一部分（例如查看往年的年末），按实际时间范围从执行记录统计。
//
// 时间范围为左闭右开 [startTime, endTime)，endTime 晚于当前时间时统计到当前时间；startTime 为 0 时不限制开始时间。
// endTime 为 0（不传时间参数，例如 OpenAPI）时保持原有行为，只返回本周的数据。
func GetDeployWeeklyTrend(startTime, endTime int64, projects []string, production config.ProductionType, log *zap.SugaredLogger) ([]*models.WeeklyDeployStat, error) {
	switch production {
	case config.Production, config.Testing, config.Both:
	default:
		return nil, fmt.Errorf("invalid production type: %s", production)
	}

	now := time.Now()
	if endTime <= 0 {
		point, err := countDeployTrendPoint(util.GetMonday(now).Unix(), now.Unix(), projects, production)
		if err != nil {
			log.Errorf("failed to count deploy jobs for weekly trend, error: %s", err)
			return nil, err
		}
		return []*models.WeeklyDeployStat{point}, nil
	}

	rangeEnd := now.Unix()
	if endTime < rangeEnd {
		rangeEnd = endTime
	}
	// 最后一段从结束时间所在那周的周一开始，不早于开始时间。
	tailStart := util.GetMonday(time.Unix(rangeEnd, 0)).Unix()
	if tailStart < startTime {
		tailStart = startTime
	}
	// 第一段：开始时间不是周一时，到下一个周一为止，不晚于最后一段的开始。
	headEnd := startTime
	if startTime > 0 {
		if monday := util.GetMonday(time.Unix(startTime, 0)); monday.Unix() < startTime {
			headEnd = monday.AddDate(0, 0, 7).Unix()
		}
		if headEnd > tailStart {
			headEnd = tailStart
		}
	}

	resp := make([]*models.WeeklyDeployStat, 0)
	if headEnd > startTime {
		point, err := countDeployTrendPoint(startTime, headEnd, projects, production)
		if err != nil {
			log.Errorf("failed to count deploy jobs for weekly trend, error: %s", err)
			return nil, err
		}
		resp = append(resp, point)
	}

	// 完整落在 [headEnd, tailStart) 内的周：周一不早于 headEnd，即 create_time >= headEnd；周日在 tailStart 之前，即 create_time <= tailStart - 1。
	if tailStart > headEnd {
		weeklystats, err := mongodb.NewWeeklyDeployStatColl().CalculateStat(headEnd, tailStart-1, projects, production)
		if err != nil {
			log.Errorf("failed to get weekly deploy trend, error: %s", err)
			return nil, fmt.Errorf("failed to get weekly deploy trend, error: %s", err)
		}
		resp = append(resp, weeklystats...)
	}

	if rangeEnd > tailStart {
		point, err := countDeployTrendPoint(tailStart, rangeEnd, projects, production)
		if err != nil {
			log.Errorf("failed to count deploy jobs for weekly trend, error: %s", err)
			return nil, err
		}
		resp = append(resp, point)
	}
	return resp, nil
}

// countDeployTrendPoint 从执行记录统计 [startTime, endTime) 内的部署次数，日期取开始时间所在的那天。
func countDeployTrendPoint(startTime, endTime int64, projects []string, production config.ProductionType) (*models.WeeklyDeployStat, error) {
	allDeployJobs, err := commonrepo.NewJobInfoColl().GetDeployJobs(startTime, endTime, projects, production)
	if err != nil {
		return nil, fmt.Errorf("failed to list deploy jobs for weekly trend, error: %s", err)
	}

	point := &models.WeeklyDeployStat{Date: time.Unix(startTime, 0).Format(config.Date)}
	for _, deployJob := range allDeployJobs {
		switch deployJob.Status {
		case string(config.StatusPassed):
			point.Success++
		case string(config.StatusFailed):
			point.Failed++
		case string(config.StatusTimeout):
			point.Timeout++
		}
	}
	return point, nil
}

func GetDeployMonthlyTrend(startTime, endTime int64, projects []string, production config.ProductionType, log *zap.SugaredLogger) ([]*models.WeeklyDeployStat, error) {
	// first get monthly stats
	monthlystats, err := mongodb.NewMonthlyDeployStatColl().CalculateStat(startTime, endTime, projects, production)
	if err != nil {
		log.Errorf("failed to get monthly deploy trend, error: %s", err)
		return nil, fmt.Errorf("failed to get monthly deploy trend, error: %s", err)
	}

	// then calculate the start time of this month, append it to the end of the array
	firstDayOfMonth := util.GetFirstOfMonthDay(time.Now())
	firstDayOfEndTimeMonth := util.GetFirstOfMonthDay(time.Unix(endTime, 0))
	if firstDayOfEndTimeMonth < firstDayOfMonth {
		return monthlystats, nil
	}

	allDeployJobs, err := commonrepo.NewJobInfoColl().GetDeployJobs(firstDayOfMonth, time.Now().Unix(), projects, production)
	if err != nil {
		log.Errorf("failed to list deploy jobs for monthly trend, error: %s", err)
		return nil, fmt.Errorf("failed to list deploy jobs for monthly trend, error: %s", err)
	}

	var (
		testSuccess        = 0
		testRollback       = 0
		testFailed         = 0
		testTimeout        = 0
		productionSuccess  = 0
		productionRollback = 0
		productionFailed   = 0
		productionTimeout  = 0
	)

	// count the data for both production job
	for _, deployJob := range allDeployJobs {
		if deployJob.Production {
			switch deployJob.Status {
			case string(config.StatusPassed):
				productionSuccess++
			case string(config.StatusFailed):
				productionFailed++
			case string(config.StatusTimeout):
				productionTimeout++
			}
		} else {
			switch deployJob.Status {
			case string(config.StatusPassed):
				testSuccess++
			case string(config.StatusFailed):
				testFailed++
			case string(config.StatusTimeout):
				testTimeout++
			}
		}
	}

	envInfos, _, err := commonrepo.NewEnvInfoColl().List(context.Background(), &commonrepo.ListEnvInfoOption{
		ProjectNames: projects,
		Operation:    config.EnvOperationRollback,
		StartTime:    firstDayOfMonth,
		EndTime:      time.Now().Unix(),
	})
	if err != nil {
		err = fmt.Errorf("failed to list env info for projects: %v, error: %s", projects, err)
		log.Error(err)
		return nil, err
	}

	for _, envInfo := range envInfos {
		if !envInfo.Production {
			testRollback++
		} else {
			productionRollback++
		}
	}

	date := time.Unix(firstDayOfMonth, 0).Format(config.Date)

	switch production {
	case config.Production:
		monthlystats = append(monthlystats, &models.WeeklyDeployStat{
			Production: true,
			Success:    productionSuccess,
			Rollback:   productionRollback,
			Failed:     productionFailed,
			Timeout:    productionTimeout,
			Date:       date,
		})
	case config.Testing:
		monthlystats = append(monthlystats, &models.WeeklyDeployStat{
			Production: false,
			Success:    testSuccess,
			Rollback:   testRollback,
			Failed:     testFailed,
			Timeout:    testTimeout,
			Date:       date,
		})
	case config.Both:
		monthlystats = append(monthlystats, &models.WeeklyDeployStat{
			Production: true,
			Success:    productionSuccess,
			Rollback:   productionRollback,
			Failed:     productionFailed,
			Timeout:    productionTimeout,
			Date:       date,
		})
		monthlystats = append(monthlystats, &models.WeeklyDeployStat{
			Production: false,
			Success:    testSuccess,
			Rollback:   testRollback,
			Failed:     testFailed,
			Timeout:    testTimeout,
			Date:       date,
		})
	default:
		return nil, fmt.Errorf("invlid production type: %s", production)
	}

	return monthlystats, nil
}

// GetDeployDashboard 在价值大盘中返回所选期间的总次数、成功次数和每月趋势。
// OpenAPI 保持全部历史总次数和每周趋势。未传时间时总次数都统计全部历史数据。
func GetDeployDashboard(startTime, endTime int64, projects []string, forValueDashboard bool, log *zap.SugaredLogger) (*DeployDashboard, error) {
	var trend []*models.WeeklyDeployStat
	var totalStart, totalEnd int64
	if forValueDashboard {
		totalStart, totalEnd = startTime, endTime
		trendStart, trendEnd := startTime, time.Now().Unix()
		if endTime <= 0 {
			// 沿用未传结束时间时只查看当前周期的约定，周期改为自然月。
			trendStart = util.GetFirstOfMonthDay(time.Now())
		} else if endTime < trendEnd {
			trendEnd = endTime
		}
		jobs, err := commonrepo.NewJobInfoColl().GetDeployJobs(trendStart, trendEnd, projects, config.Both)
		if err != nil {
			log.Errorf("failed to get monthly deploy trend, error: %s", err)
			return nil, err
		}
		trend = summarizeMonthlyDeploys(jobs)
	} else {
		var err error
		trend, err = GetDeployWeeklyTrend(startTime, endTime, projects, config.Both, log)
		if err != nil {
			return nil, err
		}
	}
	totalStats, err := commonrepo.NewJobInfoColl().GetDeployJobsStats(totalStart, totalEnd, projects, config.Both)
	if err != nil {
		log.Errorf("failed to get total deployment count, error: %s", err)
		return nil, err
	}

	var count, success int

	for _, totalStat := range totalStats {
		count += totalStat.Count
		success += totalStat.Success
	}

	resp := &DeployDashboard{
		Total:         count,
		Success:       success,
		WeeklyDeploys: trend,
	}

	return resp, nil
}

// summarizeMonthlyDeploys 按自然月合并生产与非生产部署，日期统一为月初。
func summarizeMonthlyDeploys(jobs []*commonmodels.JobInfo) []*models.WeeklyDeployStat {
	data := make([]*models.WeeklyDeployStat, 0)
	months := make(map[string]*models.WeeklyDeployStat)
	for _, job := range jobs {
		date := time.Unix(job.StartTime, 0).Format("2006-01") + "-01"
		point, ok := months[date]
		if !ok {
			point = &models.WeeklyDeployStat{Date: date}
			months[date] = point
			data = append(data, point)
		}
		switch job.Status {
		case string(config.StatusPassed):
			point.Success++
		case string(config.StatusFailed):
			point.Failed++
		case string(config.StatusTimeout):
			point.Timeout++
		}
	}
	sort.Slice(data, func(i, j int) bool { return data[i].Date < data[j].Date })
	return data
}

// generateWeeklyDeployStatByProduct generates the deployment stats for the week before the calling time.
// (this should be called on monday)
func generateWeeklyDeployStatByProduct(projectKey string, log *zap.SugaredLogger) (testDeployStat, productionDeployStat *models.WeeklyDeployStat, retErr error) {
	testDeployStat = nil
	productionDeployStat = nil

	startTime := time.Date(time.Now().Year(), time.Now().Month(), time.Now().Day(), 0, 0, 0, 0, time.Local).AddDate(0, 0, -7)
	endTime := time.Date(time.Now().Year(), time.Now().Month(), time.Now().Day(), 23, 59, 59, 0, time.Local).AddDate(0, 0, -1)

	allDeployJobs, err := commonrepo.NewJobInfoColl().GetDeployJobs(startTime.Unix(), endTime.Unix(), []string{projectKey}, config.Both)
	if err != nil {
		log.Errorf("failed to list deploy jobs for product: %s, error: %s", projectKey, err)
		retErr = fmt.Errorf("failed to list deploy jobs for product: %s, error: %s", projectKey, err)
		return
	}

	var (
		testSuccess       = 0
		testFailed        = 0
		testTimeout       = 0
		productionSuccess = 0
		productionFailed  = 0
		productionTimeout = 0
	)

	// count the data for both production job
	for _, deployJob := range allDeployJobs {
		if deployJob.Production {
			switch deployJob.Status {
			case string(config.StatusPassed):
				productionSuccess++
			case string(config.StatusFailed):
				productionFailed++
			case string(config.StatusTimeout):
				productionTimeout++
			}
		} else {
			switch deployJob.Status {
			case string(config.StatusPassed):
				testSuccess++
			case string(config.StatusFailed):
				testFailed++
			case string(config.StatusTimeout):
				testTimeout++
			}
		}
	}

	date := startTime.Format(config.Date)

	testDeployStat = &models.WeeklyDeployStat{
		ProjectKey: projectKey,
		Production: false,
		Success:    testSuccess,
		Failed:     testFailed,
		Timeout:    testTimeout,
		Date:       date,
		CreateTime: endTime.Unix(),
	}

	productionDeployStat = &models.WeeklyDeployStat{
		ProjectKey: projectKey,
		Production: true,
		Success:    productionSuccess,
		Failed:     productionFailed,
		Timeout:    productionTimeout,
		Date:       date,
		CreateTime: endTime.Unix(),
	}

	return
}

// generateMonthlyDeployStatByProduct generates the deployment stats for the week before the calling time.
func generateMonthlyDeployStatByProduct(projectKey string, log *zap.SugaredLogger) (testDeployStat, productionDeployStat *models.WeeklyDeployStat, retErr error) {
	testDeployStat = nil
	productionDeployStat = nil

	startTime := time.Date(time.Now().Year(), time.Now().Month(), 1, 0, 0, 0, 0, time.Local).AddDate(0, -1, 0)
	endTime := startTime.AddDate(0, 1, 0).Add(-time.Second)

	allDeployJobs, err := commonrepo.NewJobInfoColl().GetDeployJobs(startTime.Unix(), endTime.Unix(), []string{projectKey}, config.Both)
	if err != nil {
		log.Errorf("failed to list deploy jobs for product: %s, error: %s", projectKey, err)
		retErr = fmt.Errorf("failed to list deploy jobs for product: %s, error: %s", projectKey, err)
		return
	}

	var (
		testSuccess       = 0
		testFailed        = 0
		testTimeout       = 0
		productionSuccess = 0
		productionFailed  = 0
		productionTimeout = 0
	)

	// count the data for both production job
	for _, deployJob := range allDeployJobs {
		if deployJob.Production {
			switch deployJob.Status {
			case string(config.StatusPassed):
				productionSuccess++
			case string(config.StatusFailed):
				productionFailed++
			case string(config.StatusTimeout):
				productionTimeout++
			}
		} else {
			switch deployJob.Status {
			case string(config.StatusPassed):
				testSuccess++
			case string(config.StatusFailed):
				testFailed++
			case string(config.StatusTimeout):
				testTimeout++
			}
		}
	}

	date := startTime.Format(config.Date)
	testDeployStat = &models.WeeklyDeployStat{
		ProjectKey: projectKey,
		Production: false,
		Success:    testSuccess,
		Failed:     testFailed,
		Timeout:    testTimeout,
		Date:       date,
		CreateTime: endTime.Unix(),
	}

	productionDeployStat = &models.WeeklyDeployStat{
		ProjectKey: projectKey,
		Production: true,
		Success:    productionSuccess,
		Failed:     productionFailed,
		Timeout:    productionTimeout,
		Date:       date,
		CreateTime: endTime.Unix(),
	}

	return
}
