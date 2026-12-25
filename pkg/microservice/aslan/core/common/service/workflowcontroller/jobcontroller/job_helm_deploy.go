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

package jobcontroller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	helmclient "github.com/mittwald/go-helm-client"
	"go.uber.org/zap"
	"golang.org/x/exp/slices"
	"gopkg.in/yaml.v3"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/rest"
	crClient "sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	helmservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/helm"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/joblog"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/kube"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/repository"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/tool/clientmanager"
	helmtool "github.com/koderover/zadig/v2/pkg/tool/helmclient"
	"github.com/koderover/zadig/v2/pkg/types/job"
	"github.com/koderover/zadig/v2/pkg/util"
)

var helmVariableRegexp = regexp.MustCompile(config.VariableRegEx)

type HelmDeployJobCtl struct {
	job         *commonmodels.JobTask
	namespace   string
	workflowCtx *commonmodels.WorkflowTaskCtx
	logger      *zap.SugaredLogger
	kubeClient  crClient.Client
	restConfig  *rest.Config
	jobTaskSpec *commonmodels.JobTaskHelmDeploySpec
	ack         func()
}

func NewHelmDeployJobCtl(job *commonmodels.JobTask, workflowCtx *commonmodels.WorkflowTaskCtx, ack func(), logger *zap.SugaredLogger) *HelmDeployJobCtl {
	jobTaskSpec := &commonmodels.JobTaskHelmDeploySpec{}
	if err := commonmodels.IToi(job.Spec, jobTaskSpec); err != nil {
		logger.Error(err)
	}
	job.Spec = jobTaskSpec
	return &HelmDeployJobCtl{
		job:         job,
		workflowCtx: workflowCtx,
		logger:      logger,
		ack:         ack,
		jobTaskSpec: jobTaskSpec,
	}
}

func (c *HelmDeployJobCtl) Clean(ctx context.Context) {}

func (c *HelmDeployJobCtl) Run(ctx context.Context) {
	c.job.Status = config.StatusRunning
	c.ack()

	// set IMAGE job output
	for _, svc := range c.jobTaskSpec.ImageAndModules {
		// helm deploy job key is jobName.serviceName
		c.workflowCtx.GlobalContextSet(job.GetJobOutputKey(c.job.Key+"."+svc.ServiceModule, IMAGEKEY), svc.Image)
	}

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

	// calc update service revision
	updateServiceRevision := false
	if slices.Contains(c.jobTaskSpec.DeployContents, config.DeployConfig) && c.jobTaskSpec.UpdateConfig {
		updateServiceRevision = true
	}

	helmDeploySvc := helmservice.NewHelmDeployService()
	helmClient, err := helmtool.NewClientFromNamespace(productInfo.ClusterID, productInfo.Namespace)
	if err != nil {
		msg := fmt.Sprintf("failed to new helm client, err %s", err)
		logError(c.job, msg, c.logger)
		return
	}

	// current service info
	var currentResourceMap map[string]*kube.Resource
	currentEnvSvc := productInfo.GetServiceMap()[c.jobTaskSpec.ServiceName]
	if currentEnvSvc != nil {
		currentTmplSvc, err := repository.QueryTemplateService(&commonrepo.ServiceFindOption{
			ServiceName: c.jobTaskSpec.ServiceName,
			ProductName: productInfo.ProductName,
			Type:        setting.HelmDeployType,
			Revision:    currentEnvSvc.Revision,
		}, productInfo.Production)
		if err != nil {
			msg := fmt.Sprintf("failed to query template service, projectName: %s, service name: %s, revision: %d, error: %v", productInfo.ProductName, c.jobTaskSpec.ServiceName, currentEnvSvc.Revision, err)
			logError(c.job, msg, c.logger)
			return
		}
		currentChartValues, err := currentTmplSvc.GetHelmChartValues()
		if err != nil {
			logError(c.job, err.Error(), c.logger)
			return
		}

		currentResourceMap, err = genHelmResourceMap(helmDeploySvc, productInfo, currentEnvSvc, currentTmplSvc, currentChartValues, helmClient)
		if err != nil {
			msg := fmt.Sprintf("failed to generate unstructured list, err: %s", err)
			logError(c.job, msg, c.logger)
			return
		}
	}

	// latest/new service info
	newEnvService, latestTmplSvc, err := helmDeploySvc.GenNewEnvService(productInfo, c.jobTaskSpec.ServiceName, updateServiceRevision)
	if err != nil {
		msg := fmt.Sprintf("failed to generate new env service, error: %v", err)
		logError(c.job, msg, c.logger)
		return
	}
	chartValues, err := latestTmplSvc.GetHelmChartValues()
	if err != nil {
		logError(c.job, err.Error(), c.logger)
		return
	}
	newEnvService.DeployStrategy = setting.ServiceDeployStrategyDeploy
	productInfo.ServiceDeployStrategy[c.jobTaskSpec.ServiceName] = setting.ServiceDeployStrategyDeploy
	if slices.Contains(c.jobTaskSpec.DeployContents, config.DeployVars) && c.jobTaskSpec.OverrideKVs != "" {
		overrideKVs, err := renderHelmOverrideKVs(c.jobTaskSpec.OverrideKVs, c.workflowCtx.GlobalContextGetAll())
		if err != nil {
			logError(c.job, err.Error(), c.logger)
			return
		}
		c.jobTaskSpec.OverrideKVs = overrideKVs
		newEnvService.GetServiceRender().OverrideValues = overrideKVs
	}

	// calc final values yaml
	finalValuesYaml := ""
	if len(c.jobTaskSpec.DeployContents) == 1 && slices.Contains(c.jobTaskSpec.DeployContents, config.DeployImage) {
		// only deploy image
		finalValuesYaml, err = helmDeploySvc.GenMergedValues(newEnvService, chartValues, productInfo.DefaultValues, c.jobTaskSpec.GetDeployImages())
		if err != nil {
			msg := fmt.Sprintf("failed to generate merged values yaml, err: %s", err)
			logError(c.job, msg, c.logger)
			return
		}
	} else if len(c.jobTaskSpec.DeployContents) == 1 && slices.Contains(c.jobTaskSpec.DeployContents, config.DeployConfig) {
		// only deploy config
		finalValuesYaml, err = helmDeploySvc.GenMergedValues(newEnvService, chartValues, productInfo.DefaultValues, nil)
		if err != nil {
			msg := fmt.Sprintf("failed to generate merged values yaml, err: %s", err)
			logError(c.job, msg, c.logger)
			return
		}
	} else {
		images := []string{}
		if slices.Contains(c.jobTaskSpec.DeployContents, config.DeployImage) {
			images = c.jobTaskSpec.GetDeployImages()
		}
		if slices.Contains(c.jobTaskSpec.DeployContents, config.DeployVars) {
			finalValuesYaml = c.jobTaskSpec.VariableYaml
			// if the user sets the reuse values flag, we get information from the environment and merge the values with the user's input
			if c.jobTaskSpec.ValueMergeStrategy == config.ValueMergeStrategyReuseValue {
				currentSvc, ok := productInfo.GetServiceMap()[c.jobTaskSpec.ServiceName]
				// if the user sets the reuse value flag to true but it is a deploy not an upgrade
				if ok {
					userSuppliedValueMap, err := helmservice.GetValuesMapFromString(c.jobTaskSpec.VariableYaml)
					if err != nil {
						msg := fmt.Sprintf("failed to generate user supplied values map, err: %s", err)
						logError(c.job, msg, c.logger)
						return
					}
					envValueMap, err := helmservice.GetValuesMapFromString(currentSvc.GetServiceRender().GetOverrideYaml())
					if err != nil {
						msg := fmt.Sprintf("failed to generate env values map, err: %s", err)
						logError(c.job, msg, c.logger)
						return
					}
					finalValuesMap := helmservice.MergeHelmValues(envValueMap, userSuppliedValueMap)
					finalYamlBytes, err := yaml.Marshal(finalValuesMap)
					if err != nil {
						msg := fmt.Sprintf("failed to calculate final values string, err: %s", err)
						logError(c.job, msg, c.logger)
						return
					}
					finalValuesYaml = string(finalYamlBytes)
				}
			}
			newEnvService.GetServiceRender().SetOverrideYaml(finalValuesYaml)
		}

		finalValuesYaml, err = helmDeploySvc.GenMergedValues(newEnvService, chartValues, productInfo.DefaultValues, images)
		if err != nil {
			msg := fmt.Sprintf("failed to generate merged values yaml, err: %s", err)
			logError(c.job, msg, c.logger)
			return
		}
	}

	newResourceMap, err := genHelmResourceMap(helmDeploySvc, productInfo, newEnvService, latestTmplSvc, chartValues, helmClient)
	if err != nil {
		msg := fmt.Sprintf("failed to generate unstructured list, err: %s", err)
		logError(c.job, msg, c.logger)
		return
	}

	c.jobTaskSpec.YamlContent = finalValuesYaml
	c.jobTaskSpec.UserSuppliedValue = newEnvService.GetServiceRender().GetOverrideYaml()

	latestRevision, err := commonrepo.NewEnvServiceVersionColl().GetLatestRevision(productInfo.ProductName, productInfo.EnvName, c.jobTaskSpec.ServiceName, false, productInfo.Production)
	if err != nil {
		msg := fmt.Sprintf("get service revision error: %v", err)
		logError(c.job, msg, c.logger)
		return
	}

	c.jobTaskSpec.OriginRevision = latestRevision

	c.ack()

	jobLogManager := joblog.NewJobLogManager(&joblog.JobLogContext{WorkflowCtx: c.workflowCtx, JobTask: c.job})
	jobKey := jobLogManager.GetJobKey()
	jobLogManager.SetJobStatusRunning(jobKey, time.Duration(c.jobTaskSpec.Timeout)*time.Second)

	deployTime := time.Now()
	logContent := "====================== Deploy Job Start ======================"
	jobLogManager.SaveJobLogNoTime(logContent)
	defer func() {
		logContent := fmt.Sprintf("====================== Deploy Job End. Duration: %.2f seconds ======================", time.Since(deployTime).Seconds())
		jobLogManager.SaveJobLogNoTime(logContent)
		jobLogManager.FinishJob()
	}()

	deployContentStr := ""
	for _, deployContent := range c.jobTaskSpec.DeployContents {
		contentStr := ""
		if deployContent == config.DeployImage {
			contentStr = "image"
		} else if deployContent == config.DeployVars {
			contentStr = "variables"
		} else if deployContent == config.DeployConfig {
			contentStr = "configuration"
		}
		if contentStr != "" {
			deployContentStr += contentStr + ", "
		}
	}
	deployContentStr = strings.TrimSuffix(deployContentStr, ", ")

	logContent = fmt.Sprintf("Start to deploy helm service %s, env: %s, namespace: %s, deploy contents: %s", c.jobTaskSpec.ServiceName, c.jobTaskSpec.Env, c.namespace, deployContentStr)
	jobLogManager.SaveJobLog(logContent)

	c.logger.Debugf("start helm deploy, productName %s serviceName %s namespace %s, values %s, overrideKVs: %s updateServiceRevision %v, revision %d",
		c.workflowCtx.ProjectName, c.jobTaskSpec.ServiceName, c.namespace, finalValuesYaml, newEnvService.GetServiceRender().OverrideValues, updateServiceRevision, newEnvService.Revision)

	timeOut := c.timeout()

	for key, resource := range currentResourceMap {
		if _, ok := newResourceMap[key]; !ok {
			jobLogManager.SaveJobLog(fmt.Sprintf("Deleting %s %s/%s", resource.Unstructured.GetKind(), c.namespace, resource.Unstructured.GetName()))
		}
	}

	for key, newManifest := range newResourceMap {
		currentManifest, ok := currentResourceMap[key]
		if !ok {
			jobLogManager.SaveJobLog(fmt.Sprintf("Applying %s %s/%s", newManifest.Unstructured.GetKind(), c.namespace, newManifest.Unstructured.GetName()))
		} else if newManifest.Manifest != currentManifest.Manifest {
			jobLogManager.SaveJobLog(fmt.Sprintf("Applying %s %s/%s", newManifest.Unstructured.GetKind(), c.namespace, newManifest.Unstructured.GetName()))
		}
	}

	deployTimeout := time.Duration(timeOut)*time.Second + time.Minute
	target := c.namespace + "/" + c.jobTaskSpec.ServiceName
	maxHistory := c.jobTaskSpec.MaxHistory
	user := c.workflowCtx.WorkflowTaskCreatorUsername
	skipCRDs := c.jobTaskSpec.SkipUpgradeCRDs

	if c.jobTaskSpec.SkipCheckRunStatus {
		if ctxErr := ctx.Err(); ctxErr != nil {
			msg := fmt.Sprintf("failed to upgrade helm chart %s: %v", target, ctxErr)
			jobLogManager.SaveJobLog(msg)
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
			if err := kube.DeploySingleHelmReleaseWithContext(deployCtx, productInfo, newEnvService, latestTmplSvc, nil, maxHistory, timeOut, user, skipCRDs); err != nil {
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
		done <- kube.DeploySingleHelmReleaseWithContext(deployCtx, productInfo, newEnvService, latestTmplSvc, nil, maxHistory, timeOut, user, skipCRDs)
	})

	jobLogManager.SaveJobLog("Checking helm release status ...")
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
		jobLogManager.SaveJobLog(msg)
		logError(c.job, msg, c.logger)
		switch {
		case errors.Is(err, context.Canceled):
			c.job.Status = config.StatusCancelled
		case errors.Is(err, context.DeadlineExceeded):
			c.job.Status = config.StatusTimeout
		}
		return
	}
	jobLogManager.SaveJobLog("Helm release is ready")
	if !c.jobTaskSpec.SkipCheckHelmWorkfloadStatus {
		jobLogManager.SaveJobLog("Checking helm release's workload status ...")
		timer := time.NewTimer(time.Until(deadline))
		defer timer.Stop()
		c.job.Status, err = c.checkWorkloadStatus(ctx, productInfo, newEnvService, latestTmplSvc, timer.C)
		if err != nil {
			logError(c.job, err.Error(), c.logger)
		}
		return
	}

	c.job.Status = config.StatusPassed
}

type ManifestStruct struct {
	Manifest     string
	Unstructured *unstructured.Unstructured
}

func genHelmResourceMap(helmDeploySvc *helmservice.HelmDeployService, env *commonmodels.Product, envSvc *commonmodels.ProductService, tmplSvc *commonmodels.Service, chartValues string, helmClient *helmtool.HelmClient) (map[string]*kube.Resource, error) {
	yamlContent, err := helmDeploySvc.GenMergedValues(envSvc, chartValues, env.DefaultValues, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to generate merged values yaml, err: %s", err)
	}

	valuesYaml, err := helmDeploySvc.GeneFullValues(chartValues, yamlContent)
	if err != nil {
		return nil, fmt.Errorf("failed to generate full values yaml, err: %s", err)
	}

	chartPath, err := kube.PreLoadHelmServiceChart(tmplSvc, env.Production, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to pre load helm service chart, serviceName: %s, err: %s", tmplSvc.ServiceName, err)
	}

	releaseName := util.GeneReleaseName(tmplSvc.GetReleaseNaming(), env.ProductName, env.Namespace, env.EnvName, tmplSvc.ServiceName)
	chartSpec := &helmclient.ChartSpec{
		ReleaseName: releaseName,
		ChartName:   chartPath,
		Version:     envSvc.GetServiceRender().ChartVersion,
		ValuesYaml:  valuesYaml,
	}

	var templateOptions *helmclient.HelmTemplateOptions
	if helmClient != nil && helmClient.KubeVersion != nil {
		templateOptions = &helmclient.HelmTemplateOptions{KubeVersion: helmClient.KubeVersion}
	}

	manifestBytes, err := helmClient.TemplateChart(chartSpec, templateOptions)
	if err != nil {
		return nil, fmt.Errorf("failed to template chart %s/%s, chartPath: %s, err: %s", tmplSvc.ServiceName, envSvc.GetServiceRender().ChartVersion, chartPath, err)
	}

	_, resourceMap, err := kube.ManifestToUnstructured(string(manifestBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to convert manifest to unstructured: %v", err)
	}

	return resourceMap, nil
}

type DeployResource struct {
	PodOwnerUID      types.UID
	Unstructured     *unstructured.Unstructured
	RelatedPodLabels []map[string]string
}

func (c *HelmDeployJobCtl) checkWorkloadStatus(ctx context.Context, productInfo *commonmodels.Product, newEnvService *commonmodels.ProductService, tmplSvc *commonmodels.Service, timeout <-chan time.Time) (config.Status, error) {
	var err error
	releaseName := newEnvService.ReleaseName
	if newEnvService.FromZadig() {
		releaseName = util.GeneReleaseName(tmplSvc.GetReleaseNaming(), tmplSvc.ProductName, productInfo.Namespace, productInfo.EnvName, tmplSvc.ServiceName)
	}

	c.kubeClient, err = clientmanager.NewKubeClientManager().GetControllerRuntimeClient(c.jobTaskSpec.ClusterID)
	if err != nil {
		return config.StatusFailed, fmt.Errorf("can't init k8s client: %v", err)
	}

	helmClient, err := helmtool.NewClientFromNamespace(productInfo.ClusterID, productInfo.Namespace)
	if err != nil {
		return config.StatusFailed, err
	}

	release, err := helmClient.GetRelease(releaseName)
	if err != nil {
		return config.StatusFailed, fmt.Errorf("failed to get release %s, err: %v", releaseName, err)
	}

	unstructuredList, _, err := kube.ManifestToUnstructured(release.Manifest)
	if err != nil {
		return config.StatusFailed, fmt.Errorf("failed to convert manifest to unstructured, err: %v", err)
	}

	relatedPodLabels := make([]map[string]string, 0)
	resources := []commonmodels.Resource{}
	selectedImages := make(map[string]struct{}, len(c.jobTaskSpec.ImageAndModules))
	for _, imageAndModule := range c.jobTaskSpec.ImageAndModules {
		selectedImages[imageAndModule.Image] = struct{}{}
	}
	filterReadyPods := len(c.jobTaskSpec.DeployContents) == 1 && c.jobTaskSpec.DeployContents[0] == config.DeployImage && len(selectedImages) > 0
	readyPodResourceKeys := make(map[string]struct{})

	for _, u := range unstructuredList {
		switch u.GetKind() {
		case setting.Deployment, setting.DaemonSet, setting.StatefulSet:
			if !filterReadyPods || workloadContainsImage(u, selectedImages) {
				readyPodResourceKeys[fmt.Sprintf("%s/%s", u.GetKind(), u.GetName())] = struct{}{}
			}
			resources = append(resources, commonmodels.Resource{
				Kind: u.GetKind(),
				Name: u.GetName(),
			})
			podLabels, _, err := unstructured.NestedStringMap(u.Object, "spec", "template", "metadata", "labels")
			if err == nil {
				relatedPodLabels = append(relatedPodLabels, podLabels)
			}
		}
	}

	jobLogCtx := &joblog.JobLogContext{WorkflowCtx: c.workflowCtx, JobTask: c.job}
	resources, err = GetResourcesPodOwnerUID(c.kubeClient, c.namespace, nil, c.jobTaskSpec.DeployContents, resources, jobLogCtx)
	if err != nil {
		return config.StatusFailed, fmt.Errorf("failed to get resources pod owner uid, err: %v", err)
	}
	readyPodResources := make([]commonmodels.Resource, 0, len(resources))
	for _, resource := range resources {
		if _, ok := readyPodResourceKeys[fmt.Sprintf("%s/%s", resource.Kind, resource.Name)]; ok {
			readyPodResources = append(readyPodResources, resource)
		}
	}

	status, err := checkDeployStatus(ctx, c.kubeClient, c.namespace, relatedPodLabels, resources, readyPodResources, jobLogCtx, timeout, c.logger)
	if err != nil {
		return status, fmt.Errorf("failed to check workload status, err: %v", err)
	}
	return status, nil
}

func workloadContainsImage(workload *unstructured.Unstructured, selectedImages map[string]struct{}) bool {
	for _, containerField := range []string{"containers", "initContainers"} {
		containers, found, err := unstructured.NestedSlice(workload.Object, "spec", "template", "spec", containerField)
		if err != nil || !found {
			continue
		}
		for _, container := range containers {
			containerMap, ok := container.(map[string]interface{})
			if !ok {
				continue
			}
			image, _, _ := unstructured.NestedString(containerMap, "image")
			if _, ok := selectedImages[image]; ok {
				return true
			}
		}
	}
	return false
}

func (c *HelmDeployJobCtl) timeout() int {
	if c.jobTaskSpec.Timeout == 0 {
		c.jobTaskSpec.Timeout = setting.DeployTimeout
	}
	return c.jobTaskSpec.Timeout
}

func (c *HelmDeployJobCtl) SaveInfo(ctx context.Context) error {
	modules := make([]string, 0)
	for _, module := range c.jobTaskSpec.ImageAndModules {
		modules = append(modules, module.ServiceModule)
	}
	moduleList := strings.Join(modules, ",")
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

		ServiceType:   c.jobTaskSpec.ServiceType,
		ServiceName:   c.jobTaskSpec.ServiceName,
		TargetEnv:     c.jobTaskSpec.Env,
		ServiceModule: moduleList,
		Production:    c.jobTaskSpec.IsProduction,
	})
}

func (c *HelmDeployJobCtl) getVarsYaml() (string, error) {
	vars := []*commonmodels.VariableKV{}
	for _, v := range c.jobTaskSpec.KeyVals {
		vars = append(vars, &commonmodels.VariableKV{Key: v.Key, Value: v.Value})
	}
	return kube.GenerateYamlFromKV(vars)
}

func renderHelmOverrideKVs(origin string, variables map[string]string) (string, error) {
	var kvs []*helmtool.KV
	if err := json.Unmarshal([]byte(origin), &kvs); err != nil {
		return "", fmt.Errorf("failed to decode helm override values: %w", err)
	}

	for _, kv := range kvs {
		value, ok := kv.Value.(string)
		if !ok {
			continue
		}
		unresolved := ""
		rendered := helmVariableRegexp.ReplaceAllStringFunc(value, func(ref string) string {
			key := strings.TrimSuffix(strings.TrimPrefix(ref, "{{."), "}}")
			resolved, ok := variables[key]
			if !ok {
				unresolved = ref
				return ref
			}
			return resolved
		})
		if unresolved != "" {
			return "", fmt.Errorf("unresolved helm override variable %s", unresolved)
		}
		kv.Value = rendered
	}

	rendered, err := json.Marshal(kvs)
	if err != nil {
		return "", fmt.Errorf("failed to encode helm override values: %w", err)
	}
	return string(rendered), nil
}
