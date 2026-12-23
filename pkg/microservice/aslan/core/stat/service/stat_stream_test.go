/*
Copyright 2026 The KodeRover Authors.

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
	"testing"

	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/types/step"
)

func TestBuildStatDayAccumulator(t *testing.T) {
	acc := &buildStatDayAccumulator{}
	acc.addTask(&commonmodels.WorkflowTask{
		IsDebug:      true,
		WorkflowName: "wf-debug",
		TaskID:       99,
		Stages: []*commonmodels.StageTask{
			{
				Jobs: []*commonmodels.JobTask{
					{JobType: string(config.JobZadigBuild), Status: config.StatusPassed, StartTime: 10, EndTime: 500},
				},
			},
		},
	})
	acc.addTask(&commonmodels.WorkflowTask{
		WorkflowName:        "wf-1",
		WorkflowDisplayName: "WF 1",
		TaskID:              1,
		Stages: []*commonmodels.StageTask{
			{
				Jobs: []*commonmodels.JobTask{
					{JobType: string(config.JobZadigBuild), Status: config.StatusPassed, StartTime: 100, EndTime: 130},
					{JobType: string(config.JobZadigBuild), Status: config.StatusFailed, StartTime: 200, EndTime: 280},
					{JobType: string(config.JobZadigDeploy), Status: config.StatusPassed, StartTime: 10, EndTime: 900},
				},
			},
		},
	})
	acc.addTask(&commonmodels.WorkflowTask{
		WorkflowName:        "wf-2",
		WorkflowDisplayName: "WF 2",
		TaskID:              2,
		Stages: []*commonmodels.StageTask{
			{
				Jobs: []*commonmodels.JobTask{
					{JobType: string(config.JobZadigBuild), Status: config.StatusTimeout, StartTime: 300, EndTime: 320},
				},
			},
		},
	})

	require.Equal(t, 1, acc.totalSuccess)
	require.Equal(t, 1, acc.totalFailure)
	require.Equal(t, 1, acc.totalTimeout)
	require.Equal(t, 3, acc.totalBuildCount)
	require.Equal(t, int64(130), acc.totalDuration)
	require.NotNil(t, acc.maxDurationPipeline)
	require.Equal(t, int64(80), acc.maxDurationPipeline.MaxDuration)
	require.Equal(t, "wf-1", acc.maxDurationPipeline.PipelineName)
	require.Equal(t, int64(1), acc.maxDurationPipeline.TaskID)
}

func TestTestStatDayAccumulator(t *testing.T) {
	logger := zap.NewNop().Sugar()

	acc := &testStatDayAccumulator{}
	var fetchedKeys []string
	fetcher := func(objectKey string) (*commonmodels.TestReport, error) {
		fetchedKeys = append(fetchedKeys, objectKey)
		return &commonmodels.TestReport{
			FunctionTestSuite: &commonmodels.TestSuite{Tests: 42},
		}, nil
	}

	acc.addTask(&commonmodels.WorkflowTask{
		Stages: []*commonmodels.StageTask{
			{
				Jobs: []*commonmodels.JobTask{
					{
						JobType:   string(config.JobZadigTesting),
						Status:    config.StatusPassed,
						StartTime: 10,
						EndTime:   50,
						Spec: commonmodels.JobTaskFreestyleSpec{
							Steps: []*commonmodels.StepTask{
								{
									Name:     config.TestJobJunitReportStepName,
									StepType: config.StepJunitReport,
									Spec: step.StepJunitReportSpec{
										S3DestDir: "reports",
										FileName:  "junit.xml",
									},
								},
							},
						},
					},
					{
						JobType: string(config.JobZadigDeploy),
						Status:  config.StatusPassed,
					},
				},
			},
		},
	}, fetcher, logger)

	require.Equal(t, 1, acc.totalSuccess)
	require.Equal(t, 1, acc.totalTestCount)
	require.Equal(t, 1, acc.totalDeployCount)
	require.Equal(t, int64(40), acc.totalDuration)
	require.Equal(t, 42, acc.totalTestCase)
	require.Equal(t, []string{"reports/junit.xml"}, fetchedKeys)
}

func TestDeployStatDayAccumulator(t *testing.T) {
	acc := &deployStatDayAccumulator{}
	acc.addTask(&commonmodels.WorkflowTask{
		Stages: []*commonmodels.StageTask{
			{
				Jobs: []*commonmodels.JobTask{
					{
						JobType: string(config.JobZadigDeploy),
						Status:  config.StatusPassed,
						Spec:    commonmodels.JobTaskDeploySpec{ServiceName: "svc-a"},
					},
					{
						JobType: string(config.JobZadigDeploy),
						Status:  config.StatusPassed,
						Spec:    commonmodels.JobTaskDeploySpec{ServiceName: "svc-a"},
					},
					{
						JobType: string(config.JobZadigHelmDeploy),
						Status:  config.StatusFailed,
						Spec:    commonmodels.JobTaskHelmDeploySpec{ServiceName: "svc-b"},
					},
				},
			},
		},
	})

	require.Equal(t, 2, acc.totalDeploySuccess)
	require.Equal(t, 1, acc.totalDeployFailure)
	require.Equal(t, 2, acc.serviceStats["svc-a"].DeployTotal)
	require.Equal(t, 0, acc.serviceStats["svc-a"].DeployTotalFailure)
	require.Equal(t, 1, acc.serviceStats["svc-b"].DeployTotal)
	require.Equal(t, 1, acc.serviceStats["svc-b"].DeployTotalFailure)
}
