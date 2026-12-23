/*
Copyright 2025 The KodeRover Authors.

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

package job

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"golang.org/x/exp/slices"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	templatemodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models/template"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	templaterepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb/template"
	commonservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/kube"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/repository"
	commontypes "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/types"
	aslanUtil "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/util"
	commonutil "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/util"
	"github.com/koderover/zadig/v2/pkg/setting"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	helmtool "github.com/koderover/zadig/v2/pkg/tool/helmclient"
	"github.com/koderover/zadig/v2/pkg/tool/log"
	"github.com/koderover/zadig/v2/pkg/types"
	"github.com/koderover/zadig/v2/pkg/types/job"
	"github.com/koderover/zadig/v2/pkg/util"
	"github.com/koderover/zadig/v2/pkg/util/boolptr"
)

type DeployJobController struct {
	*BasicInfo

	jobSpec       *commonmodels.ZadigDeployJobSpec
	presetContext *deployPresetContext
}

type deployPresetServiceRevision struct {
	serviceName string
	revision    int64
}

// deployPresetContext caches Mongo data for one preset request.
type deployPresetContext struct {
	loaded            bool
	environments      []*commonmodels.Product
	environmentByName map[string]*commonmodels.Product
	projectInfo       *templatemodels.Product
	latestServices    []*commonmodels.Service
	serviceByRevision map[deployPresetServiceRevision]*commonmodels.Service
	serviceModules    *repository.ServiceModuleSnapshot
	defaultRegistryID string
}

func (c *deployPresetContext) loadProjectInfo(project string) error {
	if c.projectInfo != nil {
		return nil
	}
	projectInfo, err := templaterepo.NewProductColl().Find(project)
	if err != nil {
		return fmt.Errorf("failed to find project %s: %w", project, err)
	}
	c.projectInfo = projectInfo
	return nil
}

func (c *deployPresetContext) load(project string, production bool, envSource config.ParamSourceType, currentEnv string, ticket *commonmodels.ApprovalTicket) error {
	if c.loaded {
		return nil
	}

	started := time.Now()
	environments, err := commonrepo.NewProductColl().List(&commonrepo.ProductListOptions{Name: project, Production: util.GetBoolPointer(production)})
	if err != nil {
		return fmt.Errorf("failed to list environments for project %s: %w", project, err)
	}

	shouldLoadEnv := func(environment *commonmodels.Product) bool {
		if !ticket.IsAllowedEnv(project, environment.EnvName) {
			return false
		}
		return envSource != config.ParamSourceFixed || environment.EnvName == currentEnv
	}

	environmentByName := make(map[string]*commonmodels.Product, len(environments))
	requestedRevisions := make(map[deployPresetServiceRevision]struct{})
	for _, environment := range environments {
		environment.LintServices()
		environmentByName[environment.EnvName] = environment
		if !shouldLoadEnv(environment) {
			continue
		}
		for _, service := range environment.GetServiceMap() {
			requestedRevisions[deployPresetServiceRevision{service.ServiceName, service.Revision}] = struct{}{}
		}
	}

	if err := c.loadProjectInfo(project); err != nil {
		return err
	}
	latestServices, err := repository.ListMaxRevisionsServices(project, production, false)
	if err != nil {
		return fmt.Errorf("failed to list latest services for project %s: %w", project, err)
	}
	revisionOptions := make([]*commonrepo.ServiceRevision, 0, len(requestedRevisions))
	for revision := range requestedRevisions {
		revisionOptions = append(revisionOptions, &commonrepo.ServiceRevision{ServiceName: revision.serviceName, Revision: revision.revision})
	}
	environmentServices, err := repository.ListServicesWithSRevision(&commonrepo.SvcRevisionListOption{ProductName: project, ServiceRevisions: revisionOptions}, production)
	if err != nil {
		return fmt.Errorf("failed to list environment service revisions for project %s: %w", project, err)
	}
	serviceByRevision := make(map[deployPresetServiceRevision]*commonmodels.Service, len(environmentServices))
	for _, service := range environmentServices {
		serviceByRevision[deployPresetServiceRevision{service.ServiceName, service.Revision}] = service
	}
	moduleRevisions := make(map[string][]int64, len(latestServices))
	for _, service := range latestServices {
		moduleRevisions[service.ServiceName] = []int64{service.Revision}
	}
	serviceModules, err := repository.LoadServiceModuleSnapshot(context.Background(), project, production, moduleRevisions)
	if err != nil {
		return fmt.Errorf("failed to load service modules for project %s: %w", project, err)
	}

	registry, err := commonrepo.NewRegistryNamespaceColl().Find(&commonrepo.FindRegOps{IsDefault: true})
	if err != nil {
		return fmt.Errorf("failed to find default registry for project %s: %w", project, err)
	}

	c.loaded, c.environments, c.environmentByName = true, environments, environmentByName
	c.latestServices, c.serviceByRevision = latestServices, serviceByRevision
	c.serviceModules, c.defaultRegistryID = serviceModules, registry.ID.Hex()
	log.Debugf("loaded deploy preset context for project %s in %s: environments=%d service_revisions=%d module_records=%d",
		project, time.Since(started), len(environments), len(requestedRevisions), serviceModules.RecordCount)
	return nil
}

func (j DeployJobController) loadPresetContext(ticket *commonmodels.ApprovalTicket) (*deployPresetContext, error) {
	if err := j.presetContext.load(j.workflow.Project, j.jobSpec.Production, j.jobSpec.EnvSource, j.jobSpec.Env, ticket); err != nil {
		return nil, err
	}
	return j.presetContext, nil
}

func CreateDeployJobController(job *commonmodels.Job, workflow *commonmodels.WorkflowV4) (Job, error) {
	spec := new(commonmodels.ZadigDeployJobSpec)
	if err := commonmodels.IToi(job.Spec, spec); err != nil {
		return nil, fmt.Errorf("failed to create build job controller, error: %s", err)
	}

	basicInfo := &BasicInfo{
		name:          job.Name,
		jobType:       job.JobType,
		errorPolicy:   job.ErrorPolicy,
		executePolicy: job.ExecutePolicy,
		workflow:      workflow,
	}

	return DeployJobController{
		BasicInfo:     basicInfo,
		jobSpec:       spec,
		presetContext: &deployPresetContext{},
	}, nil
}

func (j DeployJobController) SetWorkflow(wf *commonmodels.WorkflowV4) {
	j.workflow = wf
}

func (j DeployJobController) GetSpec() interface{} {
	return j.jobSpec
}

func (j DeployJobController) Validate(isExecution bool) error {
	if err := aslanUtil.CheckZadigProfessionalLicense(); err != nil {
		if j.jobSpec.Production {
			return e.ErrLicenseInvalid.AddDesc("生产环境功能需要专业版才能使用")
		}

		for _, item := range j.jobSpec.DeployContents {
			if item == config.DeployVars || item == config.DeployConfig {
				return e.ErrLicenseInvalid.AddDesc("基础版仅能部署镜像")
			}
		}
	}

	if j.jobSpec.Source != config.SourceFromJob {
		return nil
	}
	jobRankMap := GetJobRankMap(j.workflow.Stages)
	buildJobRank, ok := jobRankMap[j.jobSpec.JobName]
	if !ok || buildJobRank >= jobRankMap[j.name] {
		return fmt.Errorf("can not quote job %s in job %s", j.jobSpec.JobName, j.name)
	}

	// TODO: if execution we need to check if the user choose to deploy a service with update config set to false
	// if it is this should not be allowed.
	if isExecution {
		latestJob, err := j.workflow.FindJob(j.name, j.jobType)
		if err != nil {
			return fmt.Errorf("failed to find job: %s in workflow %s's latest config, error: %s", j.name, j.workflow.Name, err)
		}

		currJobSpec := new(commonmodels.ZadigDeployJobSpec)
		if err := commonmodels.IToi(latestJob.Spec, currJobSpec); err != nil {
			return fmt.Errorf("failed to decode zadig deploy job spec, error: %s", err)
		}

		if j.jobSpec.Env != currJobSpec.Env && currJobSpec.EnvSource == config.ParamSourceFixed {
			return fmt.Errorf("job %s cannot deploy to env: %s, configured env is fixed to %s", j.name, j.jobSpec.Env, currJobSpec.Env)
		}
	}
	return nil
}

func (j DeployJobController) Update(useUserInput bool, ticket *commonmodels.ApprovalTicket) error {
	latestJob, err := j.workflow.FindJob(j.name, j.jobType)
	if err != nil {
		return err
	}

	latestSpec := new(commonmodels.ZadigDeployJobSpec)
	if err := commonmodels.IToi(latestJob.Spec, latestSpec); err != nil {
		return fmt.Errorf("failed to decode apollo job spec, error: %s", err)
	}

	j.errorPolicy = latestJob.ErrorPolicy
	j.executePolicy = latestJob.ExecutePolicy

	j.jobSpec.Production = latestSpec.Production
	if err := j.presetContext.loadProjectInfo(j.workflow.Project); err != nil {
		return err
	}

	project := j.presetContext.projectInfo
	if project.ProductFeature != nil {
		j.jobSpec.DeployType = project.ProductFeature.DeployType
	}

	if latestSpec.ValueSyncStrategy == "" {
		j.jobSpec.ValueSyncStrategy = config.ValueSyncStrategyManual
	} else {
		j.jobSpec.ValueSyncStrategy = latestSpec.ValueSyncStrategy
	}

	j.jobSpec.SkipCheckRunStatus = latestSpec.SkipCheckRunStatus
	j.jobSpec.SkipCheckHelmWorkloadStatus = latestSpec.SkipCheckHelmWorkloadStatus
	j.jobSpec.DeployContents = latestSpec.DeployContents
	j.jobSpec.ServiceVariableConfig = latestSpec.ServiceVariableConfig
	j.jobSpec.DefaultServices = latestSpec.DefaultServices
	j.jobSpec.EnvSource = latestSpec.EnvSource
	j.jobSpec.ValueMergeStrategy = latestSpec.ValueMergeStrategy
	j.jobSpec.MergeStrategySource = latestSpec.MergeStrategySource
	j.jobSpec.YAMLMergeStrategy = latestSpec.YAMLMergeStrategy

	// source is a bit tricky: if the saved args has a source of fromjob, but it has been change to runtime in the config
	// we need to not only update its source but also set services to empty slice.
	if j.jobSpec.Source == config.SourceFromJob && latestSpec.Source == config.SourceRuntime {
		j.jobSpec.Services = make([]*commonmodels.DeployServiceInfo, 0)
	}
	j.jobSpec.Source = latestSpec.Source

	if j.jobSpec.Source == config.SourceFromJob {
		j.jobSpec.JobName = latestSpec.JobName
	}

	if !useUserInput {
		j.jobSpec.Env = latestSpec.Env
		if !ticket.IsAllowedEnv(j.workflow.Project, j.jobSpec.Env) {
			j.jobSpec.Env = ""
		}

		// if unselected for some reason, we skip calculating default service
		if j.jobSpec.Env == "" {
			j.jobSpec.Services = make([]*commonmodels.DeployServiceInfo, 0)
			return nil
		}
		presetContext, err := j.loadPresetContext(ticket)
		if err != nil {
			return err
		}
		environment, ok := presetContext.environmentByName[j.jobSpec.Env]
		if !ok {
			j.jobSpec.Env = ""
			j.jobSpec.Services = make([]*commonmodels.DeployServiceInfo, 0)
			return nil
		}

		envDeployInfo, err := generateDeployInfoForEnvironment(environment, presetContext, j.jobSpec.ServiceVariableConfig, ticket)
		if err != nil {
			log.Errorf("failed to generate service deployment info for env: %s, error: %s", j.jobSpec.Env, err)
			return err
		}

		userConfiguredService := make(map[string]*commonmodels.ServiceAndImage)
		for _, service := range j.jobSpec.DefaultServices {
			userConfiguredService[service.ServiceName] = service
		}

		availableSvcOption := make([]*commonmodels.ServiceAndImage, 0)
		for _, service := range envDeployInfo.Services {
			if userSvcOption, ok := userConfiguredService[service.ServiceName]; ok {
				availableSvcOption = append(availableSvcOption, userSvcOption)
			}
		}

		j.jobSpec.DefaultServices = availableSvcOption
		return nil
	}

	if !ticket.IsAllowedEnv(j.workflow.Project, j.jobSpec.Env) {
		return fmt.Errorf("update workflow spec is denied: approvalTicket: [%s] does not allow deploying to env [%s]", ticket.ApprovalID, j.jobSpec.Env)
	}

	if j.jobSpec.Env != latestSpec.Env && latestSpec.EnvSource == config.ParamSourceFixed {
		j.jobSpec.Env = latestSpec.Env
		j.jobSpec.Services = make([]*commonmodels.DeployServiceInfo, 0)
		return nil
	}

	presetContext, err := j.loadPresetContext(ticket)
	if err != nil {
		return err
	}
	var envDeployInfo *commonmodels.ZadigDeployEnvInformation
	environment, ok := presetContext.environmentByName[j.jobSpec.Env]
	if !ok {
		err = fmt.Errorf("failed to find env: %s in environments", j.jobSpec.Env)
	} else {
		envDeployInfo, err = generateDeployInfoForEnvironment(environment, presetContext, j.jobSpec.ServiceVariableConfig, ticket)
	}
	if err != nil {
		log.Errorf("failed to generate service deployment info for env: %s, error: %s", j.jobSpec.Env, err)
		if latestSpec.EnvSource == config.ParamSourceFixed {
			return err
		} else {
			// if the source is not fixed, then we don't return error if we can't find env information for deployment, just remove the configured default env.
			j.jobSpec.Env = ""
			j.jobSpec.Services = make([]*commonmodels.DeployServiceInfo, 0)
			return nil
		}
	}

	envDeployableServiceMap := make(map[string]*commonmodels.DeployOptionInfo)
	for _, service := range envDeployInfo.Services {
		envDeployableServiceMap[service.ServiceName] = service
	}

	mergedService := make([]*commonmodels.DeployServiceInfo, 0)

	for _, service := range j.jobSpec.Services {
		if j.jobSpec.MergeStrategySource == config.ParamSourceFixed {
			service.ValueMergeStrategy = j.jobSpec.ValueMergeStrategy
		}

		if envSvc, ok := envDeployableServiceMap[service.ServiceName]; ok {
			// if the user wants to update config/variables do the merge variables logic, otherwise do nothing just add it to the user's selection
			if !(slices.Contains(j.jobSpec.DeployContents, config.DeployImage) && len(j.jobSpec.DeployContents) == 1) {
				// merge the kv based on user's selection weather config should be updated
				userKVMap := make(map[string]*commontypes.RenderVariableKV)
				for _, userKV := range service.VariableKVs {
					userKVMap[userKV.Key] = userKV
				}

				newUserKV := make([]*commontypes.RenderVariableKV, 0)

				var variableInfo *commonmodels.DeployVariableInfo
				if service.UpdateConfig {
					variableInfo = envSvc.ServiceVariable
				} else {
					variableInfo = envSvc.EnvVariable
				}

				// there is a case where the service is not yet deployed into the env
				if variableInfo != nil {
					for _, kv := range variableInfo.VariableKVs {
						updatedKV := &commontypes.RenderVariableKV{
							ServiceVariableKV: kv.ServiceVariableKV,
							UseGlobalVariable: kv.UseGlobalVariable,
						}
						if userKV, ok := userKVMap[kv.Key]; ok {
							if !kv.UseGlobalVariable {
								updatedKV.Value = userKV.Value
							}
						}
						newUserKV = append(newUserKV, updatedKV)
					}

					service.VariableKVs = newUserKV
				}
			}
			mergedService = append(mergedService, service)
		}
	}
	j.jobSpec.Services = mergedService
	return nil
}

// SetOptions sets options for all the possible envs, there is a special case:
// it will update the env's option/ service's option based on the user's setting on whether they update the config
func (j DeployJobController) SetOptions(ticket *commonmodels.ApprovalTicket) error {
	envOptions := make([]*commonmodels.ZadigDeployEnvInformation, 0)
	if j.jobSpec.EnvSource == config.ParamSourceFixed && !ticket.IsAllowedEnv(j.workflow.Project, j.jobSpec.Env) {
		j.jobSpec.EnvOptions = envOptions
		return nil
	}
	presetContext, err := j.loadPresetContext(ticket)
	if err != nil {
		return err
	}
	generationStarted := time.Now()

	if j.jobSpec.EnvSource == config.ParamSourceFixed {
		environment, ok := presetContext.environmentByName[j.jobSpec.Env]
		if !ok {
			return fmt.Errorf("failed to find env: %s in environments", j.jobSpec.Env)
		}
		envInfo, err := generateDeployInfoForEnvironment(environment, presetContext, j.jobSpec.ServiceVariableConfig, ticket)
		if err != nil {
			log.Errorf("failed to generate service deployment info for env: %s, error: %s", j.jobSpec.Env, err)
			return err
		}

		envOptions = append(envOptions, envInfo)
	} else {
		for _, env := range presetContext.environments {
			// skip the sleeping envs
			if env.IsSleeping() {
				continue
			}

			if !ticket.IsAllowedEnv(j.workflow.Project, env.EnvName) {
				continue
			}

			envInfo, err := generateDeployInfoForEnvironment(env, presetContext, j.jobSpec.ServiceVariableConfig, ticket)
			if err != nil {
				log.Errorf("failed to generate service deployment info for env: %s, error: %s", j.jobSpec.Env, err)
				return err
			}

			envOptions = append(envOptions, envInfo)
		}
	}

	for _, env := range envOptions {
		if env.Env == j.jobSpec.Env {
			userConfiguredSvc := make(map[string]*commonmodels.DeployServiceInfo)
			for _, svc := range j.jobSpec.Services {
				userConfiguredSvc[svc.ServiceName] = svc
			}

			for _, svc := range env.Services {
				if inputSvc, ok := userConfiguredSvc[svc.ServiceName]; ok {
					// if the user wants to update config/variables do the merge variables logic, otherwise do nothing just add it to the user's selection
					if !(slices.Contains(j.jobSpec.DeployContents, config.DeployImage) && len(j.jobSpec.DeployContents) == 1) {
						// merge the kv based on user's selection weather config should be updated
						userKVMap := make(map[string]*commontypes.RenderVariableKV)
						for _, userKV := range inputSvc.VariableKVs {
							userKVMap[userKV.Key] = userKV
						}
						newUserKV := make([]*commontypes.RenderVariableKV, 0)

						var variableInfo *commonmodels.DeployVariableInfo
						if inputSvc.UpdateConfig {
							variableInfo = svc.ServiceVariable
						} else {
							variableInfo = svc.EnvVariable
						}

						// there is a case where the service is not yet deployed into the env
						if variableInfo != nil {
							for _, kv := range variableInfo.VariableKVs {
								updatedKV := &commontypes.RenderVariableKV{
									ServiceVariableKV: kv.ServiceVariableKV,
									UseGlobalVariable: kv.UseGlobalVariable,
								}
								if userKV, ok := userKVMap[kv.Key]; ok {
									if !kv.UseGlobalVariable {
										updatedKV.Value = userKV.Value
									}
								}
								newUserKV = append(newUserKV, updatedKV)
							}

							mergedValues, err := helmtool.MergeOverrideValues("", variableInfo.VariableYaml, inputSvc.VariableYaml, "", make([]*helmtool.KV, 0))
							if err != nil {
								return fmt.Errorf("failed to merge helm values, error: %s", err)
							}

							if inputSvc.UpdateConfig {
								svc.ServiceVariable.VariableKVs = newUserKV
								svc.ServiceVariable.VariableYaml = mergedValues
							} else {
								svc.EnvVariable.VariableKVs = newUserKV
								svc.EnvVariable.VariableYaml = mergedValues
							}
						}
					}
				}
			}
		}
	}

	j.jobSpec.EnvOptions = envOptions
	log.Debugf("generated deploy preset options for project %s in %s: environments=%d", j.workflow.Project, time.Since(generationStarted), len(envOptions))
	return nil
}

func (j DeployJobController) ClearOptions() {
	j.jobSpec.EnvOptions = nil
}

func (j DeployJobController) ClearSelection() {
	j.jobSpec.Services = make([]*commonmodels.DeployServiceInfo, 0)
}

func (j DeployJobController) ToTask(taskID int64) ([]*commonmodels.JobTask, error) {
	resp := make([]*commonmodels.JobTask, 0)

	product, err := commonrepo.NewProductColl().Find(&commonrepo.ProductFindOptions{Name: j.workflow.Project, EnvName: j.jobSpec.Env})
	if err != nil {
		return nil, fmt.Errorf("env %s not exists", j.jobSpec.Env)
	}

	project, err := templaterepo.NewProductColl().Find(j.workflow.Project)
	if err != nil {
		return nil, fmt.Errorf("failed to find project %s, err: %v", j.workflow.Project, err)
	}

	productServiceMap := product.GetServiceMap()

	if len(j.jobSpec.Services) == 0 {
		return nil, fmt.Errorf("deploy service is empty for env %s, source: %s, env source: %s, from job name: %s", j.jobSpec.Env, j.jobSpec.Source, j.jobSpec.EnvSource, j.jobSpec.JobName)
	}

	// get deploy info from previous build job
	if j.jobSpec.Source == config.SourceFromJob {
		// adapt to the front end, use the direct quoted job name
		if j.jobSpec.OriginJobName != "" {
			j.jobSpec.JobName = j.jobSpec.OriginJobName
		}

		serviceReferredJob := getOriginJobName(j.workflow, j.jobSpec.JobName)
		deployOrder, err := j.getReferredJobOrder(serviceReferredJob, j.jobSpec.JobName)
		if err != nil {
			return resp, fmt.Errorf("get origin refered job: %s targets failed, err: %v", serviceReferredJob, err)
		}

		configurationServiceMap := make(map[string]*commonmodels.DeployServiceInfo)
		for _, svc := range j.jobSpec.Services {
			configurationServiceMap[svc.ServiceName] = svc
		}

		deployServiceMap := make(map[string]*commonmodels.ServiceWithModuleAndImage)
		deployModuleMap := make(map[string]int)
		for _, svc := range deployOrder {
			deployServiceMap[svc.ServiceName] = svc
			for _, module := range svc.ServiceModules {
				key := fmt.Sprintf("%s++%s", svc.ServiceName, module.ServiceModule)
				deployModuleMap[key] = 1
			}
		}

		for _, service := range j.jobSpec.Services {
			moduleList := make([]*commonmodels.DeployModuleInfo, 0)

			deployService, ok := deployServiceMap[service.ServiceName]
			if !ok {
				continue
			}

			for _, module := range deployService.ServiceModules {
				key := fmt.Sprintf("%s++%s", service.ServiceName, module.ServiceModule)
				if _, ok := deployModuleMap[key]; ok {
					moduleList = append(moduleList, module)
				}
			}
			service.Modules = moduleList
		}
	}

	serviceMap := map[string]*commonmodels.DeployServiceInfo{}
	for _, service := range j.jobSpec.Services {
		serviceMap[service.ServiceName] = service
	}

	templateProduct, err := templaterepo.NewProductColl().Find(j.workflow.Project)
	if err != nil {
		return nil, fmt.Errorf("cannot find product %s: %w", j.workflow.Project, err)
	}
	timeout := templateProduct.Timeout * 60

	if j.jobSpec.DeployType == setting.K8SDeployType {
		for jobSubTaskID, svc := range j.jobSpec.Services {
			serviceName := svc.ServiceName
			jobTaskSpec := &commonmodels.JobTaskDeploySpec{
				Env:                j.jobSpec.Env,
				SkipCheckRunStatus: j.jobSpec.SkipCheckRunStatus,
				ServiceName:        serviceName,
				ServiceType:        setting.K8SDeployType,
				CreateEnvType:      project.ProductFeature.CreateEnvType,
				ClusterID:          product.ClusterID,
				Production:         j.jobSpec.Production,
				VersionName:        j.jobSpec.VersionName,
				DeployContents:     j.jobSpec.DeployContents,
				Timeout:            timeout,
				OverrideResource:   svc.YAMLMergeStrategy == config.YAMLMergeStrategyOverride,
			}

			if len(jobTaskSpec.DeployContents) == 1 && slices.Contains(jobTaskSpec.DeployContents, config.DeployImage) &&
				product.ServiceDeployStrategy[serviceName] == setting.ServiceDeployStrategyDraft {
				return nil, fmt.Errorf("service %s is in draft, cannot deploy image only", serviceName)
			}

			for _, module := range svc.Modules {
				// if external env, check service exists
				if project.IsHostProduct() {
					if err := checkServiceExistsInEnv(productServiceMap, serviceName, j.jobSpec.Env); err != nil {
						return nil, err
					}
				}
				jobTaskSpec.ServiceAndImages = append(jobTaskSpec.ServiceAndImages, &commonmodels.DeployServiceModule{
					Image:         module.Image,
					ImageName:     module.ImageName,
					ServiceModule: module.ServiceModule,
				})
			}
			if !project.IsHostProduct() {
				jobTaskSpec.DeployContents = j.jobSpec.DeployContents
				jobTaskSpec.Production = j.jobSpec.Production
				service := serviceMap[serviceName]
				if service != nil {
					jobTaskSpec.UpdateConfig = service.UpdateConfig
					jobTaskSpec.VariableKVs = service.VariableKVs

					serviceRender := product.GetSvcRender(serviceName)
					svcRenderVarMap := map[string]*commontypes.RenderVariableKV{}
					for _, varKV := range serviceRender.OverrideYaml.RenderVariableKVs {
						svcRenderVarMap[varKV.Key] = varKV
					}

					// filter variables that used global variable
					filteredKV := []*commontypes.RenderVariableKV{}
					for _, jobKV := range jobTaskSpec.VariableKVs {
						svcKV, ok := svcRenderVarMap[jobKV.Key]
						if !ok {
							// deploy new variable
							filteredKV = append(filteredKV, jobKV)
							continue
						}
						// deploy existed variable
						if svcKV.UseGlobalVariable {
							continue
						}
						filteredKV = append(filteredKV, jobKV)
					}
					jobTaskSpec.VariableKVs = filteredKV
				}
				// if only deploy images, clear keyvals
				if slices.Contains(j.jobSpec.DeployContents, config.DeployImage) && len(j.jobSpec.DeployContents) == 1 {
					jobTaskSpec.VariableKVs = []*commontypes.RenderVariableKV{}
				}
			}
			jobTask := &commonmodels.JobTask{
				Key:         genJobKey(j.name, serviceName),
				Name:        GenJobName(j.workflow, j.name, jobSubTaskID),
				DisplayName: genJobDisplayName(j.name, serviceName),
				OriginName:  j.name,
				JobInfo: map[string]string{
					JobNameKey:     j.name,
					"service_name": serviceName,
				},
				JobType:       string(config.JobZadigDeploy),
				Spec:          jobTaskSpec,
				ErrorPolicy:   j.errorPolicy,
				ExecutePolicy: j.executePolicy,
			}
			if jobTaskSpec.CreateEnvType == "system" {
				var updateRevision bool
				if slices.Contains(jobTaskSpec.DeployContents, config.DeployConfig) && jobTaskSpec.UpdateConfig {
					updateRevision = true
				}

				varsYaml := ""
				varKVs := []*commontypes.RenderVariableKV{}
				if slices.Contains(jobTaskSpec.DeployContents, config.DeployVars) {
					varsYaml, err = commontypes.RenderVariableKVToYaml(jobTaskSpec.VariableKVs, true)
					if err != nil {
						return nil, fmt.Errorf("generate vars yaml error: %v", err)
					}
					varKVs = jobTaskSpec.VariableKVs
				}
				containers := []*commonmodels.Container{}
				if slices.Contains(jobTaskSpec.DeployContents, config.DeployImage) {
					if j.jobSpec.Source == config.SourceFromJob {
						for _, serviceImage := range jobTaskSpec.ServiceAndImages {
							containers = append(containers, &commonmodels.Container{
								Name:      serviceImage.ServiceModule,
								Image:     "{{ NOT BE RENDERED }}",
								ImageName: "{{ NOT BE RENDERED }}",
							})
						}
					} else {
						for _, serviceImage := range jobTaskSpec.ServiceAndImages {
							containers = append(containers, &commonmodels.Container{
								Name:      serviceImage.ServiceModule,
								Image:     serviceImage.Image,
								ImageName: util.ExtractImageName(serviceImage.Image),
							})
						}
					}
				}

				option := &kube.GeneSvcYamlOption{
					ProductName:           j.workflow.Project,
					EnvName:               jobTaskSpec.Env,
					ServiceName:           jobTaskSpec.ServiceName,
					UpdateServiceRevision: updateRevision,
					VariableYaml:          varsYaml,
					VariableKVs:           varKVs,
					Containers:            containers,
					// Workflow task creation may run before the build that
					// produces a module's image — `containers` then carries
					// "{{ NOT BE RENDERED }}" sentinel images. For
					// $<name>-image$ placeholders targeting such modules,
					// substitution is intentionally skipped (see parse.go),
					// so the rendered yaml retains the literal placeholder.
					// Tolerate that here; the real image is filled in at task
					// execution time.
					AllowUnresolvedModuleImages: true,
				}

				updatedYaml, _, _, _, err := kube.GenerateRenderedYaml(option)
				if err != nil {
					return nil, fmt.Errorf("generate service yaml error: %v", err)
				}
				jobTaskSpec.YamlContent = updatedYaml
			}

			for _, image := range jobTaskSpec.ServiceAndImages {
				log.Infof("DeployJob ToJobs %d: workflow %s service %s, module %s, image %s",
					taskID, j.workflow.Name, serviceName, image.ServiceModule, image.Image)
			}
			resp = append(resp, jobTask)
		}
	}

	if j.jobSpec.DeployType == setting.HelmDeployType {
		serviceVariableConfigMap := make(map[string][]*commonmodels.DeployVariableConfig)
		skipUpgradeCRDsMap := make(map[string]bool)
		for _, serviceConfig := range j.jobSpec.ServiceVariableConfig {
			serviceVariableConfigMap[serviceConfig.ServiceName] = serviceConfig.VariableConfigs
			skipUpgradeCRDsMap[serviceConfig.ServiceName] = boolptr.IsFalse(serviceConfig.UpgradeCRD)
		}

		for jobSubTaskID, svc := range j.jobSpec.Services {
			var serviceRevision int64
			var autoSyncFlag bool
			var serviceRender *templatemodels.ServiceRender
			pSvc, ok := productServiceMap[svc.ServiceName]
			if ok && pSvc != nil {
				serviceRevision = pSvc.Revision
				serviceRender = pSvc.GetServiceRender()
				// if the service is deployed in the env, and the variable is set to auto sync, ignore user input.
				// sync the values from codehost and set the value merge strategy to override
				if serviceRender.OverrideYaml.AutoSync {
					autoSyncFlag = true
				}

				if len(j.jobSpec.DeployContents) == 1 && slices.Contains(j.jobSpec.DeployContents, config.DeployImage) &&
					commonutil.GetChartDeployed(serviceRender, product.ServiceDeployStrategy) == setting.ServiceDeployStrategyDraft {
					return nil, fmt.Errorf("service %s is in draft, cannot deploy image only", svc.ServiceName)
				}
			}

			revisionSvc, err := repository.QueryTemplateService(&commonrepo.ServiceFindOption{
				ServiceName: svc.ServiceName,
				Revision:    serviceRevision,
				ProductName: product.ProductName,
			}, product.Production)
			if err != nil {
				return nil, fmt.Errorf("failed to find service: %s with revision: %d, err: %s", svc.ServiceName, serviceRevision, err)
			}
			releaseName := util.GeneReleaseName(revisionSvc.GetReleaseNaming(), product.ProductName, product.Namespace, product.EnvName, svc.ServiceName)

			jobTaskSpec := &commonmodels.JobTaskHelmDeploySpec{
				Env:                          j.jobSpec.Env,
				Source:                       j.jobSpec.Source,
				ServiceName:                  svc.ServiceName,
				DeployContents:               j.jobSpec.DeployContents,
				SkipCheckRunStatus:           j.jobSpec.SkipCheckRunStatus,
				SkipCheckHelmWorkfloadStatus: j.jobSpec.SkipCheckHelmWorkloadStatus,
				ServiceType:                  setting.HelmDeployType,
				ClusterID:                    product.ClusterID,
				ReleaseName:                  releaseName,
				VersionName:                  j.jobSpec.VersionName,
				Timeout:                      timeout,
				IsProduction:                 j.jobSpec.Production,
				ValueMergeStrategy:           svc.ValueMergeStrategy,
				MaxHistory:                   templateProduct.ReleaseMaxHistory,
				SkipUpgradeCRDs:              skipUpgradeCRDsMap[svc.ServiceName],
			}
			if slices.Contains(j.jobSpec.DeployContents, config.DeployVars) {
				// The environment render is the source of truth for existing Helm
				// override values. The workflow payload may omit values that are not
				// exposed as configurable variables, so merge it on top of the
				// environment values before applying `other` references.
				envOverrideKVs := ""
				if envSvc := productServiceMap[svc.ServiceName]; envSvc != nil {
					envOverrideKVs = envSvc.GetServiceRender().OverrideValues
				}
				jobTaskSpec.OverrideKVs, err = mergeHelmOverrideKVsWithEnvironment(
					envOverrideKVs,
					svc.OverrideKVs,
					serviceVariableConfigMap[svc.ServiceName],
				)
				if err != nil {
					return nil, fmt.Errorf("failed to merge override values for service %s: %w", svc.ServiceName, err)
				}
			}

			for _, module := range svc.Modules {
				service := serviceMap[svc.ServiceName]
				if service != nil {
					if !autoSyncFlag {
						jobTaskSpec.UpdateConfig = service.UpdateConfig
						jobTaskSpec.VariableYaml = service.VariableYaml
						jobTaskSpec.UserSuppliedValue = jobTaskSpec.VariableYaml
					}
				}

				jobTaskSpec.ImageAndModules = append(jobTaskSpec.ImageAndModules, &commonmodels.ImageAndServiceModule{
					ServiceModule: module.ServiceModule,
					Image:         module.Image,
				})
			}

			if serviceRender != nil && (autoSyncFlag || j.jobSpec.ValueSyncStrategy == config.ValueSyncStrategyAuto) {
				serviceRender.SetAutoSync(true)
				_, values, err := commonservice.SyncYamlFromSource(serviceRender.OverrideYaml, serviceRender.OverrideYaml.YamlContent, serviceRender.OverrideYaml.AutoSyncYaml)
				if err != nil {
					return nil, fmt.Errorf("failed to sync values for service: %s, error: %s", svc.ServiceName, err)
				}
				serviceRender.SetAutoSync(autoSyncFlag)
				jobTaskSpec.UpdateConfig = svc.UpdateConfig
				jobTaskSpec.VariableYaml = values
				jobTaskSpec.UserSuppliedValue = values
			}

			jobTask := &commonmodels.JobTask{
				Key:         genJobKey(j.name, svc.ServiceName),
				Name:        GenJobName(j.workflow, j.name, jobSubTaskID),
				DisplayName: genJobDisplayName(j.name, svc.ServiceName),
				OriginName:  j.name,
				JobInfo: map[string]string{
					JobNameKey:     j.name,
					"service_name": svc.ServiceName,
				},
				JobType:       string(config.JobZadigHelmDeploy),
				Spec:          jobTaskSpec,
				ErrorPolicy:   j.errorPolicy,
				ExecutePolicy: j.executePolicy,
			}
			resp = append(resp, jobTask)
		}
	}

	return resp, nil
}

func (j DeployJobController) SetRepo(repo *types.Repository) error {
	return nil
}

func (j DeployJobController) SetRepoCommitInfo() error {
	return nil
}

func (j DeployJobController) GetVariableList(jobName string, getAggregatedVariables, getRuntimeVariables, getPlaceHolderVariables, getServiceSpecificVariables, useUserInputValue bool) ([]*commonmodels.KeyVal, error) {
	resp := make([]*commonmodels.KeyVal, 0)

	resp = append(resp, &commonmodels.KeyVal{
		Key:          strings.Join([]string{"job", j.name, "envName"}, "."),
		Value:        j.jobSpec.Env,
		Type:         "string",
		IsCredential: false,
	})

	envNamespace, envAlias := "", ""
	if j.jobSpec.Env != "" {
		production := j.jobSpec.Production
		product, err := commonrepo.NewProductColl().Find(&commonrepo.ProductFindOptions{
			Name:       j.workflow.Project,
			EnvName:    j.jobSpec.Env,
			Production: &production,
		})
		if err != nil {
			log.Warnf("failed to find env %s in project %s for job %s variables: %s", j.jobSpec.Env, j.workflow.Project, j.name, err)
		} else {
			envNamespace, envAlias = product.Namespace, product.Alias
		}
	}

	resp = append(resp, &commonmodels.KeyVal{
		Key:          strings.Join([]string{"job", j.name, "envNamespace"}, "."),
		Value:        envNamespace,
		Type:         "string",
		IsCredential: false,
	})

	resp = append(resp, &commonmodels.KeyVal{
		Key:          strings.Join([]string{"job", j.name, "envAlias"}, "."),
		Value:        envAlias,
		Type:         "string",
		IsCredential: false,
	})

	if getAggregatedVariables {
		images := make([]string, 0)
		for _, svc := range j.jobSpec.Services {
			for _, module := range svc.Modules {
				images = append(images, module.Image)
			}
		}

		resp = append(resp, &commonmodels.KeyVal{
			Key:          strings.Join([]string{"job", j.name, "IMAGES"}, "."),
			Value:        strings.Join(images, ","),
			Type:         "string",
			IsCredential: false,
		})
	}

	// 2025/04/27 PM says it is ok even if the image refers to an output parameter, making it renderred as empty.
	svcs := make([]string, 0)
	for _, target := range j.jobSpec.Services {
		for _, targetModule := range target.Modules {
			svcs = append(svcs, fmt.Sprintf("%s/%s", targetModule.ServiceModule, target.ServiceName))

			targetKey := strings.Join([]string{j.name, target.ServiceName, targetModule.ServiceModule}, ".")
			resp = append(resp, &commonmodels.KeyVal{
				Key:          strings.Join([]string{"job", targetKey, "IMAGE"}, "."),
				Value:        targetModule.Image,
				Type:         "string",
				IsCredential: false,
			})
		}
	}

	resp = append(resp, &commonmodels.KeyVal{
		Key:          strings.Join([]string{"job", j.name, "VERSION_NAME"}, "."),
		Value:        j.jobSpec.VersionName,
		Type:         "string",
		IsCredential: false,
	})

	resp = append(resp, &commonmodels.KeyVal{
		Key:          strings.Join([]string{"job", j.name, "SERVICES"}, "."),
		Value:        strings.Join(svcs, ","),
		Type:         "string",
		IsCredential: false,
	})

	if getRuntimeVariables {
		for _, target := range j.jobSpec.Services {
			for _, targetModule := range target.Modules {
				targetKey := strings.Join([]string{j.name, target.ServiceName, targetModule.ServiceModule}, ".")
				resp = append(resp, &commonmodels.KeyVal{
					Key:          strings.Join([]string{"job", targetKey, "status"}, "."),
					Value:        "",
					Type:         "string",
					IsCredential: false,
				})
			}
		}
	}

	if getPlaceHolderVariables {
		resp = append(resp, &commonmodels.KeyVal{
			Key:          strings.Join([]string{"job", j.name, "<SERVICE>", "<MODULE>", "IMAGE"}, "."),
			Value:        "",
			Type:         "string",
			IsCredential: false,
		})
		resp = append(resp, &commonmodels.KeyVal{
			Key:          strings.Join([]string{"job", j.name, "<SERVICE>", "<MODULE>", "status"}, "."),
			Value:        "",
			Type:         "string",
			IsCredential: false,
		})
	}

	return resp, nil
}

func (j DeployJobController) GetUsedRepos() ([]*types.Repository, error) {
	return make([]*types.Repository, 0), nil
}

func (j DeployJobController) RenderDynamicVariableOptions(key string, option *RenderDynamicVariableValue) ([]string, error) {
	return nil, fmt.Errorf("invalid job type: %s to render dynamic variable", j.name)
}

func (j DeployJobController) IsServiceTypeJob() bool {
	return true
}

func (j DeployJobController) getReferredJobOrder(serviceReferredJob, imageReferredJob string) ([]*commonmodels.ServiceWithModuleAndImage, error) {
	resp := make([]*commonmodels.ServiceWithModuleAndImage, 0)
	found := false

	// first determine the services with order
ServiceOrderLoop:
	for _, stage := range j.workflow.Stages {
		for _, job := range stage.Jobs {
			if job.Name != serviceReferredJob {
				continue
			}
			if job.JobType == config.JobZadigBuild {
				buildSpec := &commonmodels.ZadigBuildJobSpec{}
				if err := commonmodels.IToi(job.Spec, buildSpec); err != nil {
					return nil, err
				}

				order := make([]string, 0)
				buildModuleMap := make(map[string][]*commonmodels.DeployModuleInfo)
				for _, build := range buildSpec.ServiceAndBuilds {
					if _, ok := buildModuleMap[build.ServiceName]; !ok {
						buildModuleMap[build.ServiceName] = make([]*commonmodels.DeployModuleInfo, 0)
						order = append(order, build.ServiceName)
					}

					buildModuleMap[build.ServiceName] = append(buildModuleMap[build.ServiceName], &commonmodels.DeployModuleInfo{
						ServiceModule: build.ServiceModule,
						//Image:         build.Image,
						//ImageName:     util.ExtractImageName(build.ImageName),
					})
				}

				for _, serviceName := range order {
					resp = append(resp, &commonmodels.ServiceWithModuleAndImage{
						ServiceName:    serviceName,
						ServiceModules: buildModuleMap[serviceName],
					})
				}
				found = true
				break ServiceOrderLoop
			}

			if job.JobType == config.JobZadigDistributeImage {
				distributeSpec := &commonmodels.ZadigDistributeImageJobSpec{}
				if err := commonmodels.IToi(job.Spec, distributeSpec); err != nil {
					return nil, err
				}
				order := make([]string, 0)
				distributeModuleMap := make(map[string][]*commonmodels.DeployModuleInfo)
				for _, distribute := range distributeSpec.Targets {
					if _, ok := distributeModuleMap[distribute.ServiceName]; !ok {
						distributeModuleMap[distribute.ServiceName] = make([]*commonmodels.DeployModuleInfo, 0)
						order = append(order, distribute.ServiceName)
					}

					distributeModuleMap[distribute.ServiceName] = append(distributeModuleMap[distribute.ServiceName], &commonmodels.DeployModuleInfo{
						ServiceModule: distribute.ServiceModule,
						//Image:         distribute.TargetImage,
						//ImageName:     util.ExtractImageName(distribute.ImageName),
					})
				}

				for _, serviceName := range order {
					resp = append(resp, &commonmodels.ServiceWithModuleAndImage{
						ServiceName:    serviceName,
						ServiceModules: distributeModuleMap[serviceName],
					})
				}
				found = true
				break ServiceOrderLoop
			}

			if job.JobType == config.JobZadigDeploy {
				deploySpec := &commonmodels.ZadigDeployJobSpec{}
				if err := commonmodels.IToi(job.Spec, deploySpec); err != nil {
					return nil, err
				}
				for _, service := range deploySpec.Services {
					resp = append(resp, &commonmodels.ServiceWithModuleAndImage{
						ServiceName:    service.ServiceName,
						ServiceModules: service.Modules,
					})
				}
				found = true
				break ServiceOrderLoop
			}
		}
	}

	if !found {
		return nil, fmt.Errorf("qutoed service referrece of job %s not found", serviceReferredJob)
	}

	// then we determine the image for the selected job, use the output for each module is enough
	for _, svc := range resp {
		for _, module := range svc.ServiceModules {
			// generate real job keys
			key := job.GetJobOutputKey(fmt.Sprintf("%s.%s.%s", imageReferredJob, svc.ServiceName, module.ServiceModule), IMAGEKEY)

			module.Image = key
		}
	}

	return resp, nil
}

// generateDeployInfoForEnvironment generates deployment information from a
// request-scoped, preloaded data set. It contains:
// 1. basic environment information
// 2. ALL service information that is either in the environment or the service definition
// 3. 2 versions of variable list (filtered by the user's variable configuration) showing the service variable definition and the env variables (if applicable)
func generateDeployInfoForEnvironment(envInfo *commonmodels.Product, presetContext *deployPresetContext, configuredServiceVariableList commonmodels.DeployServiceVariableConfigList, approvalTicket *commonmodels.ApprovalTicket) (*commonmodels.ZadigDeployEnvInformation, error) {
	env := envInfo.EnvName
	project := envInfo.ProductName
	production := envInfo.Production
	registryID := envInfo.RegistryID
	if registryID == "" {
		registryID = presetContext.defaultRegistryID
	}
	serviceOption := make([]*commonmodels.DeployOptionInfo, 0)

	projectInfo := presetContext.projectInfo

	envServiceMap := envInfo.GetServiceMap()

	if projectInfo.IsHostProduct() {
		for _, service := range envServiceMap {
			modules := make([]*commonmodels.DeployModuleInfo, 0)
			modulesMap := make(map[string]struct{})
			for _, module := range service.Containers {
				modulesMap[module.Name] = struct{}{}
				if approvalTicket.IsAllowedService(project, service.ServiceName, module.Name) {
					modules = append(modules, &commonmodels.DeployModuleInfo{
						ServiceModule: module.Name,
						Image:         module.Image,
						ImageName:     util.ExtractImageName(module.Image),
					})
				}
			}

			// Phase 4: append manual modules for host-product env case.
			manualMods := presetContext.serviceModules.Manual[service.ServiceName]
			for _, m := range manualMods {
				if _, exists := modulesMap[m.Name]; exists {
					continue
				}
				if approvalTicket.IsAllowedService(project, service.ServiceName, m.Name) {
					modules = append(modules, &commonmodels.DeployModuleInfo{
						ServiceModule: m.Name,
						Image:         m.Image,
						ImageName:     util.ExtractImageName(m.Image),
					})
				}
			}

			svcBasicInfo := commonmodels.DeployBasicInfo{
				ServiceName:  service.ServiceName,
				Modules:      modules,
				Deployed:     true,
				AutoSync:     false,
				UpdateConfig: false,
				Updatable:    false,
			}

			// for hosting project, config and variable is forbidden to use, so we give no variable info
			serviceOption = append(serviceOption, &commonmodels.DeployOptionInfo{
				DeployBasicInfo: svcBasicInfo,

				EnvVariable:     nil,
				ServiceVariable: nil,
			})
		}
		return &commonmodels.ZadigDeployEnvInformation{
			Env:        envInfo.EnvName,
			EnvAlias:   envInfo.Alias,
			Production: production,
			RegistryID: registryID,
			Services:   serviceOption,
		}, nil
	}

	serviceDefinitionMap := make(map[string]*commonmodels.Service)
	serviceDefinitions := presetContext.latestServices

	for _, service := range serviceDefinitions {
		serviceDefinitionMap[service.ServiceName] = service
	}

	productTemplateServices := make([]*commonmodels.Service, 0, len(envServiceMap))
	for _, service := range envServiceMap {
		if definition := presetContext.serviceByRevision[deployPresetServiceRevision{serviceName: service.ServiceName, revision: service.Revision}]; definition != nil {
			productTemplateServices = append(productTemplateServices, definition)
		}
	}
	serviceGeneralInfo, err := commonservice.BuildServiceInfoInEnv(envInfo, serviceDefinitions, nil, log.SugaredLogger(), &commonservice.BuildServiceInfoOptions{
		Project: projectInfo, ProductTemplateServices: productTemplateServices, Modules: presetContext.serviceModules,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to generate service info, error: %s", err)
	}

	serviceGeneralInfoMap := make(map[string]*commonservice.EnvService)
	for _, service := range serviceGeneralInfo.Services {
		serviceGeneralInfoMap[service.ServiceName] = service
	}

	/*
	   1. Throw everything in the envs into the response
	   2. Comparing the service list in the envs with the service list in service definition to find extra (if not found just do nothing)
	   3. Do a scan for the services that is newly created in the service list

	   Additional logics:
	   1. If a new service is about to be added into the env, it bypasses the VariableConfig settings. Users should always see it.
	*/
	for _, service := range envServiceMap {
		modules := make([]*commonmodels.DeployModuleInfo, 0)
		modulesMap := make(map[string]string)
		for _, module := range service.Containers {
			modulesMap[module.Name] = module.Image
			if approvalTicket.IsAllowedService(project, service.ServiceName, module.Name) {
				modules = append(modules, &commonmodels.DeployModuleInfo{
					ServiceModule: module.Name,
					Image:         module.Image,
					ImageName:     util.ExtractImageName(module.Image),
				})
			}
		}

		// Phase 4: append manual modules (user-declared at the service level
		// for CRD/DaemonSet workloads) and dedup against modulesMap so we
		// don't double-count when a manual record shares a name with a
		// container already pulled from ProductService via the env reconcile.
		manualMods := presetContext.serviceModules.Manual[service.ServiceName]
		for _, m := range manualMods {
			if _, exists := modulesMap[m.Name]; exists {
				continue
			}
			modulesMap[m.Name] = m.Image
			if approvalTicket.IsAllowedService(project, service.ServiceName, m.Name) {
				modules = append(modules, &commonmodels.DeployModuleInfo{
					ServiceModule: m.Name,
					Image:         m.Image,
					ImageName:     util.ExtractImageName(m.Image),
				})
			}
		}

		currentReleaseName := ""
		if service.Type == setting.HelmDeployType {
			envService, ok := presetContext.serviceByRevision[deployPresetServiceRevision{serviceName: service.ServiceName, revision: service.Revision}]
			if !ok {
				return nil, fmt.Errorf("failed to query template service %s/%s/%d", project, service.ServiceName, service.Revision)
			}

			currentReleaseName = util.GeneReleaseName(envService.GetReleaseNaming(), project, envInfo.Namespace, env, service.ServiceName)
		}

		latestReleaseName := ""
		if serviceDef, ok := serviceDefinitionMap[service.ServiceName]; ok {
			// Service.Containers no longer persisted — pull merged modules
			// for the latest template revision.
			defContainers := presetContext.serviceModules.Resolved[serviceDef.ServiceName][serviceDef.Revision]
			for _, module := range defContainers {
				// if a container is newly created in the service, add it to the module list
				if _, ok := modulesMap[module.Name]; !ok {
					modules = append(modules, &commonmodels.DeployModuleInfo{
						ServiceModule: module.Name,
						Image:         module.Image,
						ImageName:     util.ExtractImageName(module.Image),
					})
				}
			}

			if service.Type == setting.HelmDeployType {
				latestReleaseName = util.GeneReleaseName(serviceDef.GetReleaseNaming(), project, envInfo.Namespace, env, service.ServiceName)
			}
		}

		serviceVariableConfigMap := make(map[string][]*commonmodels.DeployVariableConfig)
		for _, svc := range configuredServiceVariableList {
			serviceVariableConfigMap[svc.ServiceName] = svc.VariableConfigs
		}

		svcBasicInfo := commonmodels.DeployBasicInfo{
			ServiceName:    service.ServiceName,
			DeployStrategy: envInfo.ServiceDeployStrategy[service.ServiceName],
			Modules:        modules,
			Deployed:       true,
			AutoSync:       service.GetServiceRender().GetAutoSync(),
			Updatable:      serviceGeneralInfoMap[service.ServiceName].Updatable,
		}

		serviceVariableInfo := &commonmodels.DeployVariableInfo{
			VariableKVs:  filterKVsByConfig(service.ServiceName, serviceGeneralInfoMap[service.ServiceName].LatestVariableKVs, configuredServiceVariableList),
			OverrideKVs:  serviceGeneralInfoMap[service.ServiceName].OverrideKVs,
			VariableYaml: serviceGeneralInfoMap[service.ServiceName].VariableYaml,
		}

		envVariableInfo := &commonmodels.DeployVariableInfo{
			VariableKVs:  filterKVsByConfig(service.ServiceName, serviceGeneralInfoMap[service.ServiceName].VariableKVs, configuredServiceVariableList),
			OverrideKVs:  serviceGeneralInfoMap[service.ServiceName].OverrideKVs,
			VariableYaml: serviceGeneralInfoMap[service.ServiceName].VariableYaml,
		}

		if projectInfo.IsHelmProduct() {
			sourceGitRepo, err := commonservice.UnMarshalSourceDetail(envServiceMap[service.ServiceName].GetServiceRender().OverrideYaml.SourceDetail)
			if err != nil {
				return nil, fmt.Errorf("failed to unmarshal source detail, error: %s", err)
			}
			envVariableInfo.SourceGitRepo = sourceGitRepo
		}

		serviceOption = append(serviceOption, &commonmodels.DeployOptionInfo{
			DeployBasicInfo: svcBasicInfo,

			CurrentReleaseName: currentReleaseName,
			LatestReleaseName:  latestReleaseName,

			EnvVariable:     envVariableInfo,
			ServiceVariable: serviceVariableInfo,
		})
	}

	for serviceName, service := range serviceDefinitionMap {
		if _, ok := envServiceMap[serviceName]; ok {
			continue
		}

		modules := make([]*commonmodels.DeployModuleInfo, 0)
		modulesMap := make(map[string]struct{})
		// Service.Containers is no longer persisted; read modules from the
		// normalized module store so services not deployed in the env still
		// expose their selectable modules in workflow presets.
		containers := presetContext.serviceModules.Resolved[service.ServiceName][service.Revision]
		for _, module := range containers {
			modulesMap[module.Name] = struct{}{}
			if approvalTicket.IsAllowedService(project, service.ServiceName, module.Name) {
				modules = append(modules, &commonmodels.DeployModuleInfo{
					ServiceModule: module.Name,
					Image:         module.Image,
					ImageName:     util.ExtractImageName(module.Image),
				})
			}
		}

		// Phase 4: append manual modules for services not yet deployed in env.
		manualMods := presetContext.serviceModules.Manual[service.ServiceName]
		for _, m := range manualMods {
			if _, exists := modulesMap[m.Name]; exists {
				continue
			}
			if approvalTicket.IsAllowedService(project, service.ServiceName, m.Name) {
				modules = append(modules, &commonmodels.DeployModuleInfo{
					ServiceModule: m.Name,
					Image:         m.Image,
					ImageName:     util.ExtractImageName(m.Image),
				})
			}
		}

		svcBasicInfo := commonmodels.DeployBasicInfo{
			ServiceName: service.ServiceName,
			Modules:     modules,
			Deployed:    false,
			AutoSync:    false,
			Updatable:   serviceGeneralInfoMap[service.ServiceName].Updatable,
		}

		kvs := make([]*commontypes.RenderVariableKV, 0)
		for _, kv := range service.ServiceVariableKVs {
			kvs = append(kvs, &commontypes.RenderVariableKV{
				ServiceVariableKV: *kv,
				UseGlobalVariable: false,
			})
		}

		serviceVariableInfo := &commonmodels.DeployVariableInfo{
			VariableKVs:  filterKVsByConfig(service.ServiceName, kvs, configuredServiceVariableList),
			OverrideKVs:  serviceGeneralInfoMap[service.ServiceName].OverrideKVs,
			VariableYaml: serviceGeneralInfoMap[service.ServiceName].LatestVariableYaml,
		}

		currentReleaseName := ""
		latestReleaseName := ""
		if service.Type == setting.HelmDeployType {
			currentReleaseName = util.GeneReleaseName(service.GetReleaseNaming(), project, envInfo.Namespace, env, service.ServiceName)
			latestReleaseName = currentReleaseName
		}

		serviceOption = append(serviceOption, &commonmodels.DeployOptionInfo{
			DeployBasicInfo: svcBasicInfo,

			CurrentReleaseName: currentReleaseName,
			LatestReleaseName:  latestReleaseName,

			EnvVariable:     nil,
			ServiceVariable: serviceVariableInfo,
		})
	}

	return &commonmodels.ZadigDeployEnvInformation{
		Env:        envInfo.EnvName,
		EnvAlias:   envInfo.Alias,
		Production: production,
		RegistryID: registryID,
		Services:   serviceOption,
	}, nil
}

// filterKVsByConfig Filters the given originKVs by certain logic:
// 1. if the service is not in the kvConfig list, skip filtering
// 2. if the length of the variable config is 0, which still means there is not limit, skip filtering
// 3. otherwise filter the originKVs list by the kvConfig
func filterKVsByConfig(serviceName string, originKVs []*commontypes.RenderVariableKV, kvConfig commonmodels.DeployServiceVariableConfigList) []*commontypes.RenderVariableKV {
	serviceVariableConfigMap := make(map[string][]*commonmodels.DeployVariableConfig)
	for _, svc := range kvConfig {
		serviceVariableConfigMap[svc.ServiceName] = svc.VariableConfigs
	}

	cfg, ok := serviceVariableConfigMap[serviceName]
	if !ok {
		return originKVs
	}
	if len(cfg) == 0 {
		return originKVs
	}

	kvCfgMap := make(map[string]*commonmodels.DeployVariableConfig)
	for _, kv := range cfg {
		kvCfgMap[kv.VariableKey] = kv
	}

	resp := make([]*commontypes.RenderVariableKV, 0)
	for _, originKV := range originKVs {
		if kvCfg, ok := kvCfgMap[originKV.Key]; ok {
			newKV := &commontypes.RenderVariableKV{
				ServiceVariableKV: originKV.ServiceVariableKV,
				UseGlobalVariable: originKV.UseGlobalVariable,
			}

			if kvCfg.Source == "other" {
				newKV.Value = kvCfg.Value
			}

			resp = append(resp, newKV)
		}
	}

	return resp
}

// mergeHelmOverrideKVsWithEnvironment builds the task override values in
// precedence order: environment values, workflow-supplied values, and then
// source=other variable references. This keeps environment-only keys when the
// frontend does not include them in the workflow payload.
func mergeHelmOverrideKVsWithEnvironment(environmentOrigin, taskOrigin string, configs []*commonmodels.DeployVariableConfig) (string, error) {
	kvs := make([]*commonservice.KVPair, 0)
	upsert := func(kv *commonservice.KVPair) {
		for i := len(kvs) - 1; i >= 0; i-- {
			if kvs[i].Key == kv.Key {
				kvs[i].Value = kv.Value
				return
			}
		}
		kvs = append(kvs, kv)
	}
	decodeAndUpsert := func(origin string) error {
		if origin == "" {
			return nil
		}
		originKVs := make([]*commonservice.KVPair, 0)
		if err := json.Unmarshal([]byte(origin), &originKVs); err != nil {
			return err
		}
		for _, kv := range originKVs {
			if kv != nil && kv.Key != "" {
				upsert(kv)
			}
		}
		return nil
	}

	if err := decodeAndUpsert(environmentOrigin); err != nil {
		return "", err
	}
	if err := decodeAndUpsert(taskOrigin); err != nil {
		return "", err
	}

	for _, config := range configs {
		if config.Source != "other" {
			continue
		}
		if config.VariableKey != "" {
			upsert(&commonservice.KVPair{Key: config.VariableKey, Value: config.Value})
		}
	}

	if len(kvs) == 0 && environmentOrigin == "" && taskOrigin == "" {
		return "", nil
	}
	data, err := json.Marshal(kvs)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

func checkServiceExistsInEnv(serviceMap map[string]*commonmodels.ProductService, serviceName, env string) error {
	if _, ok := serviceMap[serviceName]; !ok {
		return fmt.Errorf("service %s not exists in env %s", serviceName, env)
	}
	return nil
}
