/*
Copyright 2023 The KodeRover Authors.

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

package jobcontroller

import (
	"context"
	"errors"
	"fmt"
	"time"

	"go.uber.org/zap"
	"k8s.io/client-go/rest"
	crClient "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models/template"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/kube"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/util"
)

type HelmChartDeployJobCtl struct {
	job         *commonmodels.JobTask
	namespace   string
	workflowCtx *commonmodels.WorkflowTaskCtx
	logger      *zap.SugaredLogger
	kubeClient  crClient.Client
	restConfig  *rest.Config
	jobTaskSpec *commonmodels.JobTaskHelmChartDeploySpec
	ack         func()
}

func NewHelmChartDeployJobCtl(job *commonmodels.JobTask, workflowCtx *commonmodels.WorkflowTaskCtx, ack func(), logger *zap.SugaredLogger) *HelmChartDeployJobCtl {
	jobTaskSpec := &commonmodels.JobTaskHelmChartDeploySpec{}
	if err := commonmodels.IToi(job.Spec, jobTaskSpec); err != nil {
		logger.Error(err)
	}
	job.Spec = jobTaskSpec
	return &HelmChartDeployJobCtl{
		job:         job,
		workflowCtx: workflowCtx,
		logger:      logger,
		ack:         ack,
		jobTaskSpec: jobTaskSpec,
	}
}

func (c *HelmChartDeployJobCtl) Clean(ctx context.Context) {}

func (c *HelmChartDeployJobCtl) Run(ctx context.Context) {
	c.job.Status = config.StatusRunning
	c.ack()

	productInfo, err := commonrepo.NewProductColl().Find(&commonrepo.ProductFindOptions{
		Name:    c.workflowCtx.ProjectName,
		EnvName: c.jobTaskSpec.Env,
	})
	if err != nil {
		msg := fmt.Sprintf("find project %s error: %v", c.workflowCtx.ProjectName, err)
		logError(c.job, msg, c.logger)
		return
	}
	if productInfo.IsSleeping() {
		msg := fmt.Sprintf("Environment %s/%s is sleeping", productInfo.ProductName, productInfo.EnvName)
		logError(c.job, msg, c.logger)
		return
	}

	c.namespace = productInfo.Namespace
	c.jobTaskSpec.ClusterID = productInfo.ClusterID

	deploy := c.jobTaskSpec.DeployHelmChart

	var productChartService *commonmodels.ProductService

	for _, svc := range productInfo.GetSvcList() {
		if svc.ReleaseName == deploy.ReleaseName {
			productChartService = svc
			productChartService.DeployStrategy = setting.ServiceDeployStrategyDeploy
			if svc.FromZadig() {
				svc.Type = setting.HelmChartDeployType
				svc.DeployStrategy = setting.ServiceDeployStrategyDeploy
			}
			break
		}
	}

	if productChartService == nil {
		productChartService = &commonmodels.ProductService{
			ReleaseName:    deploy.ReleaseName,
			ProductName:    c.workflowCtx.ProjectName,
			Type:           setting.HelmChartDeployType,
			DeployStrategy: setting.ServiceDeployStrategyDeploy,
		}
	}

	chartInfo, ok := productInfo.GetChartDeployRenderMap()[deploy.ReleaseName]
	if !ok {
		chartInfo = &template.ServiceRender{
			ReleaseName:       deploy.ReleaseName,
			IsHelmChartDeploy: true,
		}
		productChartService.Render = chartInfo
	}
	if chartInfo.OverrideYaml == nil {
		chartInfo.OverrideYaml = &template.CustomYaml{}
	}

	valuesYaml := deploy.ValuesYaml
	chartInfo.ChartRepo = deploy.ChartRepo
	chartInfo.ChartName = deploy.ChartName
	chartInfo.ChartVersion = deploy.ChartVersion
	chartInfo.OverrideYaml.YamlContent = valuesYaml
	c.ack()

	c.logger.Debugf("start helm chart deploy, productName %s, releaseName %s, namespace %s, valuesYaml %s, overrideValues: %s",
		c.workflowCtx.ProjectName, deploy.ReleaseName, c.namespace, valuesYaml, chartInfo.OverrideValues)

	timeOut := c.timeout()

	deployTimeout := time.Duration(timeOut)*time.Second + time.Minute
	target := c.namespace + "/" + deploy.ReleaseName
	maxHistory := c.jobTaskSpec.MaxHistory
	user := c.workflowCtx.WorkflowTaskCreatorUsername

	if c.jobTaskSpec.SkipCheckRunStatus {
		if ctxErr := ctx.Err(); ctxErr != nil {
			msg := fmt.Sprintf("failed to upgrade helm chart %s: %v", target, ctxErr)
			logError(c.job, msg, c.logger)
			if ctxErr == context.DeadlineExceeded {
				c.job.Status = config.StatusTimeout
			} else {
				c.job.Status = config.StatusCancelled
			}
			return
		}

		util.Go(func() {
			deployCtx, cancel := context.WithTimeout(context.Background(), deployTimeout)
			defer cancel()
			if err := kube.DeploySingleHelmReleaseWithContext(deployCtx, productInfo, productChartService, nil, nil, maxHistory, timeOut, user, false); err != nil {
				c.logger.Errorf("failed to upgrade helm chart %s: %v", target, err)
			}
		})
		c.job.Status = config.StatusPassed
		return
	}

	deadline := time.Now().Add(deployTimeout)
	deployCtx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	done := make(chan error, 1)
	util.Go(func() {
		done <- kube.DeploySingleHelmReleaseWithContext(deployCtx, productInfo, productChartService, nil, nil, maxHistory, timeOut, user, false)
	})

	select {
	case err = <-done:
		if err != nil && deployCtx.Err() != nil {
			err = deployCtx.Err()
		}
	case <-deployCtx.Done():
		err = deployCtx.Err()
	}
	if err != nil {
		msg := fmt.Sprintf("failed to upgrade helm chart %s: %v", target, err)
		logError(c.job, msg, c.logger)
		switch {
		case errors.Is(err, context.Canceled):
			c.job.Status = config.StatusCancelled
		case errors.Is(err, context.DeadlineExceeded):
			c.job.Status = config.StatusTimeout
		}
		return
	}

	c.job.Status = config.StatusPassed
}

func (c *HelmChartDeployJobCtl) timeout() int {
	if c.jobTaskSpec.Timeout == 0 {
		c.jobTaskSpec.Timeout = setting.DeployTimeout
	}
	return c.jobTaskSpec.Timeout
}

func (c *HelmChartDeployJobCtl) SaveInfo(ctx context.Context) error {
	return commonrepo.NewJobInfoColl().Create(context.TODO(), &commonmodels.JobInfo{
		Type:                c.job.JobType,
		WorkflowName:        c.workflowCtx.WorkflowName,
		WorkflowDisplayName: c.workflowCtx.WorkflowDisplayName,
		TaskID:              c.workflowCtx.TaskID,
		ProductName:         c.workflowCtx.ProjectName,
		StartTime:           c.job.StartTime,
		EndTime:             c.job.EndTime,
		Duration:            c.job.EndTime - c.job.StartTime,
		Status:              string(c.job.Status),

		ServiceType: setting.HelmDeployType,
		TargetEnv:   c.jobTaskSpec.Env,
		Production:  c.jobTaskSpec.Production,
	})
}
