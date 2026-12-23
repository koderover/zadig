/*
Copyright 2022 The KodeRover Authors.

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
	"encoding/xml"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/jinzhu/now"
	"go.mongodb.org/mongo-driver/bson"
	"go.uber.org/zap"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonmongodb "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	templaterepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb/template"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/base"
	s3service "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/s3"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/stat/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/stat/repository/mongodb"
	"github.com/koderover/zadig/v2/pkg/tool/cache"
	s3tool "github.com/koderover/zadig/v2/pkg/tool/s3"
	"github.com/koderover/zadig/v2/pkg/types/step"
	"github.com/koderover/zadig/v2/pkg/util"
)

const initTestStatLockKey = "InitTestStatLock"

var testStatTaskProjection = bson.M{
	"_id":                    0,
	"create_time":            1,
	"is_debug":               1,
	"stages.jobs.type":       1,
	"stages.jobs.status":     1,
	"stages.jobs.start_time": 1,
	"stages.jobs.end_time":   1,
	"stages.jobs.spec.steps": 1,
}

type testStatDayAccumulator struct {
	totalSuccess     int
	totalFailure     int
	totalTimeout     int
	totalDuration    int64
	totalDeployCount int
	totalTestCount   int
	totalTestCase    int
}

type testReportFetcher func(objectKey string) (*commonmodels.TestReport, error)

func (a *testStatDayAccumulator) addTask(taskP *commonmodels.WorkflowTask, fetchReport testReportFetcher, log *zap.SugaredLogger) {
	if taskP == nil || taskP.IsDebug {
		return
	}
	for _, stage := range taskP.Stages {
		if stage == nil {
			continue
		}
		for _, job := range stage.Jobs {
			if job == nil {
				continue
			}
			switch job.JobType {
			case string(config.JobZadigTesting):
				switch job.Status {
				case config.StatusPassed:
					a.totalSuccess++
				case config.StatusFailed:
					a.totalFailure++
				case config.StatusTimeout:
					a.totalTimeout++
				default:
					continue
				}
				a.totalDuration += job.EndTime - job.StartTime
				a.totalTestCount++
				jobTaskSpec := &commonmodels.JobTaskFreestyleSpec{}
				if err := commonmodels.IToi(job.Spec, jobTaskSpec); err != nil {
					continue
				}
				var stepTask *commonmodels.StepTask
				for _, s := range jobTaskSpec.Steps {
					if s == nil || s.Name != config.TestJobJunitReportStepName || s.StepType != config.StepJunitReport {
						continue
					}
					stepTask = s
				}
				if stepTask == nil {
					continue
				}
				stepSpec := &step.StepJunitReportSpec{}
				if err := commonmodels.IToi(stepTask.Spec, stepSpec); err != nil {
					log.Errorf("unmashal step spec error: %v", err)
					continue
				}
				objectKey := filepath.Join(stepSpec.S3DestDir, stepSpec.FileName)
				if fetchReport != nil {
					testReport, err := fetchReport(objectKey)
					if err != nil {
						log.Error(err)
					} else if testReport != nil && testReport.FunctionTestSuite != nil {
						a.totalTestCase += testReport.FunctionTestSuite.Tests
					}
				}
			case string(config.JobZadigDeploy):
				a.totalDeployCount++
			}
		}
	}
}

func InitTestStat(log *zap.SugaredLogger) error {
	lock := cache.NewRedisTryLock(initTestStatLockKey, 30*time.Minute)
	if err := lock.TryLock(); err != nil {
		if cache.IsLockTaken(err) {
			log.Infof("initTestStat is already running, skip duplicate trigger")
			return nil
		}
		log.Errorf("failed to acquire initTestStat lock: %v", err)
		return fmt.Errorf("failed to acquire initTestStat lock: %w", err)
	}
	defer lock.Unlock()

	count, err := mongodb.NewTestStatColl().FindCount()
	if err != nil {
		log.Errorf("testStat FindCount err:%v", err)
		return fmt.Errorf("testStat FindCount err:%v", err)
	}
	var createTime int64
	if count > 0 {
		createTime = time.Now().AddDate(0, 0, -1).Unix()
	}
	//获取所有的项目名称
	allProducts, err := templaterepo.NewProductColl().List()
	if err != nil {
		log.Errorf("testStat ProductTmpl List err:%v", err)
		return fmt.Errorf("testStat ProductTmpl List err:%v", err)
	}
	for _, product := range allProducts {
		testStats, err := GetTestStatByProdutName(product.ProductName, createTime, log)
		if err != nil {
			log.Errorf("list workkflow deploy stat err: %v", err)
			return fmt.Errorf("list workkflow deploy stat err: %v", err)
		}
		for _, testStat := range testStats {
			if err := mongodb.NewTestStatColl().Update(testStat); err != nil {
				log.Errorf("TestStat Update err:%v", err)
				continue
			}
		}
	}
	return nil
}

func GetTestStatByProdutName(productName string, startTimestamp int64, log *zap.SugaredLogger) ([]*models.TestStat, error) {
	ctx := context.Background()
	v4Option := &commonmongodb.ListWorkflowTaskV4Option{
		ProjectName:  productName,
		CreateTime:   startTimestamp,
		ExcludeDebug: true,
		Projection:   testStatTaskProjection,
		BatchSize:    statCursorBatchSize,
	}
	v4Cursor, err := commonmongodb.NewworkflowTaskv4Coll().ListByCursor(v4Option)
	if err != nil {
		return nil, fmt.Errorf("workflow v4 list err:%v", err)
	}
	defer v4Cursor.Close(ctx)

	var (
		s3InitDone       bool
		defaultS3Storage *s3service.S3
		defaultS3Client  *s3tool.Client
		defaultS3InitErr error
	)
	fetchReport := func(objectKey string) (*commonmodels.TestReport, error) {
		if !s3InitDone {
			s3InitDone = true
			defaultS3Storage, defaultS3InitErr = s3service.FindDefaultS3()
			if defaultS3InitErr == nil && defaultS3Storage != nil {
				defaultS3Client, defaultS3InitErr = s3tool.NewClient(
					defaultS3Storage.Endpoint,
					defaultS3Storage.Ak,
					defaultS3Storage.Sk,
					defaultS3Storage.Region,
					defaultS3Storage.Insecure,
					defaultS3Storage.Provider,
				)
			}
		}
		if defaultS3InitErr != nil {
			return nil, fmt.Errorf("failed to create s3 client for download, error: %s", defaultS3InitErr)
		}
		if defaultS3Storage == nil || defaultS3Client == nil {
			return nil, fmt.Errorf("default s3 storage is not configured")
		}
		return getTestReportFromS3Client(defaultS3Client, defaultS3Storage.Bucket, objectKey)
	}

	dayAccMap := make(map[string]*testStatDayAccumulator)
	for v4Cursor.Next(ctx) {
		var workflowTask commonmodels.WorkflowTask
		if err := v4Cursor.Decode(&workflowTask); err != nil {
			return nil, fmt.Errorf("decode workflow v4 task err:%v", err)
		}
		if workflowTask.IsDebug {
			continue
		}
		date := time.Unix(workflowTask.CreateTime, 0).Format(config.Date)
		acc, ok := dayAccMap[date]
		if !ok {
			acc = &testStatDayAccumulator{}
			dayAccMap[date] = acc
		}
		acc.addTask(&workflowTask, fetchReport, log)
	}
	if err := v4Cursor.Err(); err != nil {
		return nil, fmt.Errorf("iterate workflow v4 cursor err:%v", err)
	}

	nowTime := time.Now()
	if len(dayAccMap) == 0 {
		yesterday := nowTime.AddDate(0, 0, -1).In(time.Local).Format(config.Date)
		dayAccMap[yesterday] = &testStatDayAccumulator{}
	}

	taskDateKeys := make([]string, 0, len(dayAccMap))
	for taskDate := range dayAccMap {
		taskDateKeys = append(taskDateKeys, taskDate)
	}
	sort.Strings(taskDateKeys)

	testStats := make([]*models.TestStat, 0, len(taskDateKeys))
	for _, taskDate := range taskDateKeys {
		acc := dayAccMap[taskDate]
		testStat := &models.TestStat{
			ProductName:      productName,
			TotalSuccess:     acc.totalSuccess,
			TotalFailure:     acc.totalFailure,
			TotalTimeout:     acc.totalTimeout,
			TotalDuration:    acc.totalDuration,
			TotalTestCount:   acc.totalTestCount,
			TotalDeployCount: acc.totalDeployCount,
			TotalTestCase:    acc.totalTestCase,
			Date:             taskDate,
			UpdateTime:       nowTime.Unix(),
		}
		tt, _ := time.ParseInLocation(config.Date, taskDate, time.Local)
		testStat.CreateTime = tt.Unix()
		testStats = append(testStats, testStat)
	}
	return testStats, nil
}

func getTestReportFromDefaultS3(objectKey string) (*commonmodels.TestReport, error) {
	defaultS3Storage, err := s3service.FindDefaultS3()
	if err != nil {
		return new(commonmodels.TestReport), fmt.Errorf("failed to find default s3, error: %s", err)
	}
	client, err := s3tool.NewClient(defaultS3Storage.Endpoint, defaultS3Storage.Ak, defaultS3Storage.Sk, defaultS3Storage.Region, defaultS3Storage.Insecure, defaultS3Storage.Provider)
	if err != nil {
		return new(commonmodels.TestReport), fmt.Errorf("failed to create s3 client for download, error: %s", err)
	}
	return getTestReportFromS3Client(client, defaultS3Storage.Bucket, objectKey)
}

func getTestReportFromS3Client(client *s3tool.Client, bucket, objectKey string) (*commonmodels.TestReport, error) {
	testReport := new(commonmodels.TestReport)
	filename, err := util.GenerateTmpFile()
	if err != nil {
		return testReport, fmt.Errorf("failed to genarate tmp file, err: %s", err)
	}
	defer func() {
		_ = os.Remove(filename)
	}()

	if err = client.Download(bucket, objectKey, filename); err != nil {
		return testReport, fmt.Errorf("s3Service download err:%s", err)
	}

	f, err := os.Open(filename)
	if err != nil {
		return testReport, fmt.Errorf("InitTestStat get local test result file error: %v", err)
	}
	defer f.Close()

	if err := xml.NewDecoder(f).Decode(&testReport.FunctionTestSuite); err != nil {
		return testReport, fmt.Errorf("unmarshal it report xml error: %v", err)
	}
	return testReport, nil
}

type testStatDailyArg struct {
	Date            string `json:"date"`
	AverageDuration int    `json:"averageDuration"`
}

func GetTestAverageMeasure(startDate, endDate int64, productNames []string, log *zap.SugaredLogger) ([]*testStatDailyArg, error) {
	testStats, err := mongodb.NewTestStatColl().ListTestStat(&mongodb.TestStatOption{StartDate: startDate, EndDate: endDate, IsAsc: true, ProductNames: productNames})
	if err != nil {
		log.Errorf("ListTestStat err:%v", err)
		return nil, fmt.Errorf("ListTestStat err:%v", err)
	}
	testStatMap := make(map[string][]*models.TestStat)
	for _, testStat := range testStats {
		if _, isExist := testStatMap[testStat.Date]; isExist {
			testStatMap[testStat.Date] = append(testStatMap[testStat.Date], testStat)
		} else {
			tempTestStats := make([]*models.TestStat, 0)
			tempTestStats = append(tempTestStats, testStat)
			testStatMap[testStat.Date] = tempTestStats
		}
	}
	testStatDateKeys := make([]string, 0, len(testStatMap))
	for testStatDateMapKey := range testStatMap {
		testStatDateKeys = append(testStatDateKeys, testStatDateMapKey)
	}
	sort.Strings(testStatDateKeys)
	testStatDailyArgs := make([]*testStatDailyArg, 0)
	for _, testStatDateKey := range testStatDateKeys {
		totalDuration := 0
		totalTestCount := 0
		for _, testStat := range testStatMap[testStatDateKey] {
			totalDuration += int(testStat.TotalDuration)
			totalTestCount += testStat.TotalTestCount
		}
		testStatDailyArg := new(testStatDailyArg)
		testStatDailyArg.Date = testStatDateKey
		if totalTestCount > 0 {
			testStatDailyArg.AverageDuration = int(math.Floor(float64(totalDuration)/float64(totalTestCount) + 0.5))
		}

		testStatDailyArgs = append(testStatDailyArgs, testStatDailyArg)
	}
	return testStatDailyArgs, nil
}

type testCaseStat struct {
	Day      int64 `json:"day"`
	TestCase int   `json:"testCase"`
}

func GetTestCaseMeasure(startDate, endDate int64, productNames []string, log *zap.SugaredLogger) ([]*testCaseStat, error) {
	testStats, err := mongodb.NewTestStatColl().ListTestStat(&mongodb.TestStatOption{StartDate: startDate, EndDate: endDate, IsAsc: true, ProductNames: productNames})
	if err != nil {
		log.Errorf("ListTestStat err:%v", err)
		return nil, fmt.Errorf("ListTestStat err:%v", err)
	}
	testStatMap := make(map[string][]*models.TestStat)
	for _, testStat := range testStats {
		if _, isExist := testStatMap[testStat.Date]; isExist {
			testStatMap[testStat.Date] = append(testStatMap[testStat.Date], testStat)
		} else {
			tempTestStats := make([]*models.TestStat, 0)
			tempTestStats = append(tempTestStats, testStat)
			testStatMap[testStat.Date] = tempTestStats
		}
	}
	testStatDateKeys := make([]string, 0, len(testStatMap))
	for testStatDateMapKey := range testStatMap {
		testStatDateKeys = append(testStatDateKeys, testStatDateMapKey)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(testStatDateKeys)))
	testCaseStats := make([]*testCaseStat, 0)
	totalTestCase := 0
	if len(testStatMap) <= config.Day {
		for _, testStat := range testStats {
			totalTestCase += testStat.TotalTestCount * testStat.TotalTestCase
		}
		testCaseStat := &testCaseStat{
			Day:      time.Now().Unix(),
			TestCase: totalTestCase,
		}
		testCaseStats = append(testCaseStats, testCaseStat)
	} else {
		for index, testStatDate := range testStatDateKeys {
			for _, testStat := range testStatMap[testStatDate] {
				totalTestCase += testStat.TotalTestCount * testStat.TotalTestCase
			}

			if ((index + 1) % config.Day) == 0 {
				day, err := time.ParseInLocation("2006-01-02", testStatDate, time.Local)
				if err != nil {
					log.Errorf("Failed to parse %s as time, err:", testStatDate, err)
					return nil, err
				}
				testCaseStat := &testCaseStat{
					Day:      day.Unix(),
					TestCase: totalTestCase,
				}
				testCaseStats = append(testCaseStats, testCaseStat)
				totalTestCase = 0
			}
		}
	}

	return testCaseStats, nil
}

type testDeployStat struct {
	Day            int64 `json:"day"`
	DeliveryDeploy int   `json:"deliveryDeploy"`
}

func GetTestDeliveryDeployMeasure(startDate, endDate int64, productNames []string, log *zap.SugaredLogger) ([]*testDeployStat, error) {
	testStats, err := mongodb.NewTestStatColl().ListTestStat(&mongodb.TestStatOption{StartDate: startDate, EndDate: endDate, IsAsc: true, ProductNames: productNames})
	if err != nil {
		log.Errorf("ListTestStat err:%v", err)
		return nil, fmt.Errorf("ListTestStat err:%v", err)
	}
	testStatMap := make(map[string][]*models.TestStat)
	for _, testStat := range testStats {
		if _, isExist := testStatMap[testStat.Date]; isExist {
			testStatMap[testStat.Date] = append(testStatMap[testStat.Date], testStat)
		} else {
			tempTestStats := make([]*models.TestStat, 0)
			tempTestStats = append(tempTestStats, testStat)
			testStatMap[testStat.Date] = tempTestStats
		}
	}
	testStatDateKeys := make([]string, 0, len(testStatMap))
	for testStatDateMapKey := range testStatMap {
		testStatDateKeys = append(testStatDateKeys, testStatDateMapKey)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(testStatDateKeys)))
	testDeployStats := make([]*testDeployStat, 0)
	totalDeploy := 0
	if len(testStatMap) <= config.Day {
		for _, testStat := range testStats {
			totalDeploy += testStat.TotalDeployCount
		}
		testDeployStat := &testDeployStat{
			Day:            time.Now().Unix(),
			DeliveryDeploy: totalDeploy,
		}
		testDeployStats = append(testDeployStats, testDeployStat)
	} else {
		for index, testStatDate := range testStatDateKeys {
			for _, testStat := range testStatMap[testStatDate] {
				totalDeploy += testStat.TotalDeployCount
			}

			if ((index + 1) % config.Day) == 0 {
				day, err := time.ParseInLocation("2006-01-02", testStatDate, time.Local)
				if err != nil {
					log.Errorf("Failed to parse %s as time, err:", testStatDate, err)
					return nil, err
				}
				testDeployStat := &testDeployStat{
					Day:            day.Unix(),
					DeliveryDeploy: totalDeploy,
				}
				testDeployStats = append(testDeployStats, testDeployStat)
				totalDeploy = 0
			}
		}
	}

	return testDeployStats, nil
}

type testStatTotal struct {
	TotalSuccess int `json:"totalSuccess"`
	TotalFailure int `json:"totalFailure"`
}

func GetTestHealthMeasure(startDate, endDate int64, productNames []string, log *zap.SugaredLogger) (*testStatTotal, error) {
	testStats, err := mongodb.NewTestStatColl().ListTestStat(&mongodb.TestStatOption{StartDate: startDate, EndDate: endDate, IsAsc: true, ProductNames: productNames})
	if err != nil {
		log.Errorf("ListTestStat err:%v", err)
		return nil, fmt.Errorf("ListTestStat err:%v", err)
	}
	var (
		totalSuccess = 0
		totalFailure = 0
	)
	for _, testStat := range testStats {
		totalSuccess += testStat.TotalSuccess
		totalFailure += testStat.TotalFailure
	}
	testStatTotal := &testStatTotal{
		TotalSuccess: totalSuccess,
		TotalFailure: totalFailure,
	}
	return testStatTotal, nil
}

type testTrend struct {
	*CurrentDay
	Sum []*sumData `json:"sum"`
}

func GetTestTrendMeasure(startDate, endDate int64, productNames []string, log *zap.SugaredLogger) (*testTrend, error) {
	todayDate := now.BeginningOfDay().Unix()
	var (
		totalSuccess = 0
		totalFailure = 0
		totalTimeout = 0
	)
	allTasks, err := commonmongodb.NewTaskColl().ListAllTasks(&commonmongodb.ListAllTaskOption{Type: config.WorkflowType, CreateTime: todayDate, ProductNames: productNames})
	if err != nil {
		log.Errorf("ListAllTasks err:%v", err)
		return nil, fmt.Errorf("ListAllTasks err:%v", err)
	}
	for _, taskPreview := range allTasks {
		stages := taskPreview.Stages
		for _, subStage := range stages {
			taskType := subStage.TaskType
			switch taskType {
			case config.TaskTestingV2:
				// 获取构建时长
				for _, subTask := range subStage.SubTasks {
					testInfo, err := base.ToTestingTask(subTask)
					if err != nil {
						log.Errorf("TestStat ToTestingTask err:%v", err)
						continue
					}
					if testInfo.TaskStatus == config.StatusPassed {
						totalSuccess++
					} else if testInfo.TaskStatus == config.StatusFailed {
						totalFailure++
					} else if testInfo.TaskStatus == config.StatusTimeout {
						totalTimeout++
					} else {
						continue
					}
				}
			}
		}
	}
	currDay := &CurrentDay{
		Success: totalSuccess,
		Failure: totalFailure,
		Timeout: totalTimeout,
	}
	sumDatas := make([]*sumData, 0)

	testStats, err := mongodb.NewTestStatColl().ListTestStat(&mongodb.TestStatOption{StartDate: startDate, EndDate: endDate, IsAsc: false, ProductNames: productNames})
	if err != nil {
		log.Errorf("ListTestStat err:%v", err)
		return nil, fmt.Errorf("ListTestStat err:%v", err)
	}
	testStatMap := make(map[string][]*models.TestStat)
	for _, testStat := range testStats {
		if _, isExist := testStatMap[testStat.Date]; isExist {
			testStatMap[testStat.Date] = append(testStatMap[testStat.Date], testStat)
		} else {
			tempTestStats := make([]*models.TestStat, 0)
			tempTestStats = append(tempTestStats, testStat)
			testStatMap[testStat.Date] = tempTestStats
		}
	}
	testStatDateKeys := make([]string, 0, len(testStatMap))
	for testStatDateMapKey := range testStatMap {
		testStatDateKeys = append(testStatDateKeys, testStatDateMapKey)
	}
	sort.Sort(sort.StringSlice(testStatDateKeys))

	totalSuccess = 0
	totalFailure = 0
	totalTimeout = 0
	if len(testStatMap) <= config.Day {
		for _, testStat := range testStats {
			totalSuccess += testStat.TotalSuccess
			totalFailure += testStat.TotalFailure
			totalTimeout += testStat.TotalTimeout
		}
		sumData := &sumData{
			Day: time.Now().Unix(),
			CurrentDay: &CurrentDay{
				Success: totalSuccess,
				Failure: totalFailure,
				Timeout: totalTimeout,
			},
		}
		sumDatas = append(sumDatas, sumData)
	} else {
		for index, testStatDate := range testStatDateKeys {
			for _, testStat := range testStatMap[testStatDate] {
				totalSuccess += testStat.TotalSuccess
				totalFailure += testStat.TotalFailure
				totalTimeout += testStat.TotalTimeout
			}

			if ((index + 1) % config.Day) == 0 {
				day, err := time.ParseInLocation("2006-01-02", testStatDate, time.Local)
				if err != nil {
					log.Errorf("Failed to parse %s as time, err:", testStatDate, err)
					return nil, err
				}
				sumData := &sumData{
					Day: day.Unix(),
					CurrentDay: &CurrentDay{
						Success: totalSuccess,
						Failure: totalFailure,
						Timeout: totalTimeout,
					},
				}
				sumDatas = append(sumDatas, sumData)
				totalSuccess = 0
				totalFailure = 0
				totalTimeout = 0
			}
		}
	}

	testTrend := &testTrend{
		CurrentDay: currDay,
		Sum:        sumDatas,
	}

	return testTrend, nil
}
