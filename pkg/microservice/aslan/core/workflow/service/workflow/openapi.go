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

package workflow

import (
	"errors"
	"fmt"
	"reflect"
	"time"

	"go.mongodb.org/mongo-driver/mongo"
	"go.uber.org/zap"
	"gorm.io/gorm/utils"
	"k8s.io/apimachinery/pkg/util/sets"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	commonservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service"
	runtimeJobController "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/workflowcontroller/jobcontroller"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/workflow/service/workflow/controller"
	"github.com/koderover/zadig/v2/pkg/microservice/systemconfig/core/codehost/repository/mongodb"
	"github.com/koderover/zadig/v2/pkg/setting"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/types"
	"github.com/koderover/zadig/v2/pkg/util"
)

// CreateCustomWorkflowTask creates a task for custom workflow with user-friendly inputs, this is currently
// used for openAPI
func CreateCustomWorkflowTask(username, userID string, args *OpenAPICreateCustomWorkflowTaskArgs, log *zap.SugaredLogger) (*CreateTaskV4Resp, error) {
	// first we generate a detailed workflow.
	workflow, err := FindWorkflowV4RenderedForExecution(args.WorkflowName, log)
	if err != nil {
		log.Errorf("cannot find workflow %s, the error is: %v", args.WorkflowName, err)
		return nil, e.ErrFindWorkflow.AddDesc(err.Error())
	}
	if workflow.Project != args.ProjectName {
		return nil, e.ErrInvalidParam.AddDesc("workflow does not belong to the specified project")
	}

	if workflow.EnableApprovalTicket {
		return nil, e.ErrCreateTask.AddDesc("workflow need approval ticket to run, which is not supported by openAPI right now.")
	}

	workflowController := controller.CreateWorkflowController(workflow)
	if err := workflowController.SetPreset(nil); err != nil {
		return nil, e.ErrPresetWorkflow.AddErr(err)
	}
	if err := ensureWorkflowV4Resp("", workflow, log); err != nil {
		return nil, err
	}
	workflow.Remark = args.Remark

	err = UpdateProjectWorkflowParam(workflow.Params, args.Params, args.ProjectName)
	if err != nil {
		return nil, e.ErrInvalidParam.AddErr(err)
	}
	if err := workflowController.RenderWorkflowDynamicParams(0, username, username, userID, nil); err != nil {
		return nil, e.ErrPresetWorkflow.AddErr(err)
	}
	if err := validateOpenAPIWorkflowChoices(workflow.Params); err != nil {
		return nil, e.ErrInvalidParam.AddErr(err)
	}

	if err := updateOpenAPIWorkflowJobs(workflow, args.Inputs); err != nil {
		return nil, e.ErrInvalidParam.AddErr(err)
	}
	if err := validateOpenAPIDeploySources(workflow); err != nil {
		return nil, e.ErrInvalidParam.AddErr(err)
	}
	if err := ValidateWorkflowControllerWithLatestRenderedWorkflow(workflowController, log); err != nil {
		return nil, e.ErrCreateTask.AddErr(err)
	}

	return CreateWorkflowTaskV4(&CreateWorkflowTaskV4Args{
		Name:               username,
		UserID:             userID,
		SkipWorkflowUpdate: true,
		NotifyInput:        args.NotifyInputs,
	}, workflow, log)
}

func updateOpenAPIWorkflowJobs(workflow *commonmodels.WorkflowV4, inputs []*CreateCustomTaskJobInput) error {
	inputMap := make(map[string]interface{}, len(inputs))
	for _, input := range inputs {
		if input == nil || input.JobName == "" {
			return errors.New("job_name is required")
		}
		if _, exists := inputMap[input.JobName]; exists {
			return fmt.Errorf("duplicate job input: %s", input.JobName)
		}
		inputMap[input.JobName] = input.Parameters
	}

	for _, stage := range workflow.Stages {
		for i, job := range stage.Jobs {
			if inputParam, ok := inputMap[job.Name]; ok {
				updater, err := getInputUpdater(job, inputParam, workflow, true)
				if err != nil {
					return err
				}

				newJob, err := updater.UpdateJobSpec(job)
				if err != nil {
					return fmt.Errorf("failed to update jobspec for job: %s, err: %w", job.Name, err)
				}

				newJob.Skipped = false
				stage.Jobs[i] = newJob
				delete(inputMap, job.Name)
			} else {
				job.Skipped = true
			}
		}
	}
	for name := range inputMap {
		return fmt.Errorf("job not found in workflow: %s", name)
	}
	return nil
}

func validateOpenAPIDeploySources(workflow *commonmodels.WorkflowV4) error {
	type sourceRef struct {
		Source        config.DeploySourceType `json:"source"`
		JobName       string                  `json:"job_name"`
		OriginJobName string                  `json:"origin_job_name"`
	}
	jobs := make(map[string]*commonmodels.Job)
	for _, stage := range workflow.Stages {
		for _, job := range stage.Jobs {
			jobs[job.Name] = job
		}
	}

	for _, job := range jobs {
		if job.Skipped || job.JobType != config.JobZadigDeploy {
			continue
		}
		var spec sourceRef
		if err := commonmodels.IToi(job.Spec, &spec); err != nil {
			return fmt.Errorf("decode deploy job %s source: %w", job.Name, err)
		}
		seen := make(map[string]bool)
		for spec.Source == config.SourceFromJob {
			sourceName := spec.JobName
			if spec.OriginJobName != "" {
				sourceName = spec.OriginJobName
			}
			if seen[sourceName] {
				return fmt.Errorf("deploy job %s has a cyclic source job reference to %s", job.Name, sourceName)
			}
			seen[sourceName] = true
			sourceJob, ok := jobs[sourceName]
			if !ok || sourceJob.Skipped {
				return fmt.Errorf("deploy job %s references source job %s that is not selected", job.Name, sourceName)
			}
			spec = sourceRef{}
			if err := commonmodels.IToi(sourceJob.Spec, &spec); err != nil {
				return fmt.Errorf("decode source job %s: %w", sourceName, err)
			}
		}
	}
	return nil
}

func UpdateWorkflowParam(workflowParams []*commonmodels.Param, inputParams []*CreateCustomTaskParam) error {
	workflowParamMap := make(map[string]*commonmodels.Param)
	for _, param := range workflowParams {
		workflowParamMap[param.Name] = param
	}

	for _, argParam := range inputParams {
		if workflowParam, ok := workflowParamMap[argParam.Name]; ok {
			switch workflowParam.ParamsType {
			case "string", "text":
				workflowParam.Value = argParam.Value
			case "choice":
				choiceOptionSet := sets.NewString(workflowParam.ChoiceOption...)
				if !choiceOptionSet.Has(argParam.Value) {
					return fmt.Errorf("invalid choice value %s for param %s", argParam.Value, argParam.Name)
				}
				workflowParam.Value = argParam.Value
			case "repo":
				repoInfo, err := mongodb.NewCodehostColl().GetSystemCodeHostByAlias(argParam.Repo.CodeHostName)
				if err != nil {
					return errors.New("failed to find code host with name:" + argParam.Repo.CodeHostName)
				}

				if workflowParam.Repo.CodehostID == repoInfo.ID {
					if workflowParam.Repo.RepoNamespace == argParam.Repo.RepoNamespace && workflowParam.Repo.RepoName == argParam.Repo.RepoName {
						workflowParam.Repo.Branch = argParam.Repo.Branch
						workflowParam.Repo.PRs = argParam.Repo.PRs
					}
				} else {
					return fmt.Errorf("codehost %s (ID %d) not found in workflow", argParam.Repo.CodeHostName, repoInfo.ID)
				}
			}
		} else {
			return fmt.Errorf("param %s not found in workflow", argParam.Name)
		}
	}

	return nil
}

func UpdateProjectWorkflowParam(workflowParams []*commonmodels.Param, inputParams []*CreateCustomTaskParam, projectKey string) error {
	workflowParamMap := make(map[string]*commonmodels.Param)
	for _, param := range workflowParams {
		workflowParamMap[param.Name] = param
	}

	for _, argParam := range inputParams {
		if argParam == nil {
			return errors.New("workflow parameter cannot be empty")
		}
		if workflowParam, ok := workflowParamMap[argParam.Name]; ok {
			switch workflowParam.ParamsType {
			case "string", "text", "choice":
				workflowParam.Value = argParam.Value
			case "multi-select":
				workflowParam.ChoiceValue = argParam.ChoiceValue
			case "file":
				workflowParam.FileID, workflowParam.FileName, workflowParam.FilePath = argParam.FileID, argParam.FileName, argParam.FilePath
			case "repo":
				if argParam.Repo == nil || workflowParam.Repo == nil {
					return fmt.Errorf("repo value is required for param %s", argParam.Name)
				}
				if err := validateOpenAPIRepositoryRef(argParam.Repo.Branch, argParam.Repo.Tag, 0, argParam.Repo.PRs, argParam.Repo.EnableCommit, argParam.Repo.CommitID); err != nil {
					return fmt.Errorf("invalid repo value for param %s: %w", argParam.Name, err)
				}
				codehosts, err := getCodeHostInfoMapByNames([]string{argParam.Repo.CodeHostName}, projectKey)
				if err != nil {
					return err
				}
				repoInfo := codehosts[argParam.Repo.CodeHostName]
				if workflowParam.Repo.CodehostID != repoInfo.ID || workflowParam.Repo.GetRepoNamespace() != argParam.Repo.RepoNamespace || workflowParam.Repo.RepoName != argParam.Repo.RepoName {
					return fmt.Errorf("repository %s/%s from codehost %s not found in workflow", argParam.Repo.RepoNamespace, argParam.Repo.RepoName, argParam.Repo.CodeHostName)
				}
				updateOpenAPIRepositoryRef(workflowParam.Repo, argParam.Repo.Branch, argParam.Repo.Tag, 0, argParam.Repo.PRs, argParam.Repo.EnableCommit, argParam.Repo.CommitID)
			}
		} else {
			return fmt.Errorf("param %s not found in workflow", argParam.Name)
		}
	}

	return nil
}

func validateOpenAPIWorkflowChoices(params []*commonmodels.Param) error {
	for _, param := range params {
		var values []string
		switch param.ParamsType {
		case "choice":
			if param.Value != "" {
				values = []string{param.Value}
			}
		case "multi-select":
			values = param.ChoiceValue
		default:
			continue
		}
		options := sets.NewString(param.ChoiceOption...)
		for _, value := range values {
			if !options.Has(value) {
				return fmt.Errorf("invalid choice value for param %s", param.Name)
			}
		}
	}
	return nil
}

func OpenAPIGetCustomWorkflowTaskPreset(encryptedKey, projectKey, workflowKey, userID, username string, log *zap.SugaredLogger) (map[string]interface{}, error) {
	workflow, err := commonrepo.NewWorkflowV4Coll().Find(workflowKey)
	if err != nil {
		return nil, e.ErrFindWorkflow.AddDesc(err.Error())
	}
	if workflow.Project != projectKey {
		return nil, e.ErrInvalidParam.AddDesc("workflow does not belong to the specified project")
	}
	if workflow.EnableApprovalTicket {
		return nil, e.ErrCreateTask.AddDesc("workflow need approval ticket to run, which is not supported by openAPI right now.")
	}
	workflow, err = GetWorkflowV4Preset(encryptedKey, workflowKey, userID, username, "", log)
	if err != nil {
		return nil, err
	}
	if err := filterOpenAPINacosOptions(workflow); err != nil {
		return nil, err
	}
	codehosts, err := mongodb.NewCodehostColl().AvailableCodeHost(projectKey)
	if err != nil {
		return nil, err
	}
	codehostNames := make(map[int]string, len(codehosts))
	codehostNameCount := make(map[string]int, len(codehosts))
	for _, codehost := range codehosts {
		codehostNames[codehost.ID] = codehost.Alias
		codehostNameCount[codehost.Alias]++
	}
	ambiguousCodehostNames := make(map[string]struct{})
	for name, count := range codehostNameCount {
		if count > 1 {
			ambiguousCodehostNames[name] = struct{}{}
		}
	}

	resp := make(map[string]interface{})
	if err := commonmodels.IToi(workflow, &resp); err != nil {
		return nil, err
	}
	if err := normalizeOpenAPIWorkflowPreset(resp, codehostNames, ambiguousCodehostNames); err != nil {
		return nil, e.ErrInvalidParam.AddDesc(err.Error())
	}
	return resp, nil
}

func normalizeOpenAPIWorkflowPreset(value interface{}, codehostNames map[int]string, ambiguousCodehostNames map[string]struct{}) error {
	switch value := value.(type) {
	case []interface{}:
		for _, item := range value {
			if err := normalizeOpenAPIWorkflowPreset(item, codehostNames, ambiguousCodehostNames); err != nil {
				return err
			}
		}
	case map[string]interface{}:
		credential, _ := value["is_credential"].(bool)
		for key, current := range value {
			switch key {
			case "value", "default", "choice_value":
				if credential {
					if text, ok := current.(string); ok && text != "" {
						value["has_value"] = true
					}
					if choices, ok := current.([]interface{}); ok && len(choices) > 0 {
						value["has_value"] = true
					}
					if key == "choice_value" {
						value[key] = []interface{}{}
					} else {
						value[key] = ""
					}
				}
			}
		}
		if _, repository := value["repo_name"]; repository {
			for _, key := range []string{"oauth_token", "username", "password", "ssh_key", "private_access_token"} {
				if _, ok := value[key]; ok {
					value[key] = ""
				}
			}
		}
		if namespace, ok := value["repo_namespace"].(string); ok && namespace == "" {
			if owner, _ := value["repo_owner"].(string); owner != "" {
				value["repo_namespace"] = owner
			}
		}
		if rawCodehostID, ok := value["codehost_id"].(float64); ok && rawCodehostID != 0 {
			codehostID := int(rawCodehostID)
			codehostName, ok := codehostNames[codehostID]
			if !ok {
				return fmt.Errorf("code host with ID %d is not available in project", codehostID)
			}
			if _, ambiguous := ambiguousCodehostNames[codehostName]; ambiguous {
				return fmt.Errorf("multiple code hosts named %s are available in project", codehostName)
			}
			value["codehost_name"] = codehostName
		}
		for _, item := range value {
			if err := normalizeOpenAPIWorkflowPreset(item, codehostNames, ambiguousCodehostNames); err != nil {
				return err
			}
		}
	}
	return nil
}

func CreateWorkflowViewOpenAPI(name, projectName string, workflowList []*OpenAPIWorkflowViewDetail, username string, logger *zap.SugaredLogger) error {
	// the list we got in openAPI is slightly different from the normal version, adding the missing field for workflowList
	for _, workflowInfo := range workflowList {
		workflowInfo.Enabled = true
	}

	// change the type of the workflow
	for _, workflowInfo := range workflowList {
		switch workflowInfo.WorkflowType {
		case "custom":
			workflowInfo.WorkflowType = setting.CustomWorkflowType
		case "product":
			workflowInfo.WorkflowType = setting.ProductWorkflowType
		}
	}

	list := make([]*commonmodels.WorkflowViewDetail, 0)
	for _, workflowInfo := range workflowList {
		list = append(list, &commonmodels.WorkflowViewDetail{
			WorkflowName:        workflowInfo.WorkflowName,
			WorkflowDisplayName: workflowInfo.WorkflowDisplayName,
			WorkflowType:        workflowInfo.WorkflowType,
			Enabled:             workflowInfo.Enabled,
		})
	}

	return CreateWorkflowView(name, projectName, list, username, logger)
}

func UpdateWorkflowViewOpenAPI(name, projectName string, workflowList []*commonmodels.WorkflowViewDetail, username string, logger *zap.SugaredLogger) error {
	view, err := commonrepo.NewWorkflowViewColl().Find(projectName, name)
	if err != nil {
		logger.Errorf("Failed to find workflow view %s for project %s, error: %s", name, projectName, err)
		return fmt.Errorf("failed to find workflow view %s for project %s", name, projectName)
	}

	for i := 0; i < len(workflowList); i++ {
		for j := i + 1; j < len(workflowList); j++ {
			if workflowList[i].WorkflowName == workflowList[j].WorkflowName {
				logger.Errorf("workflow name duplicated")
				return errors.New("workflow name duplicated")
			}
		}
	}

	workflowNames := make([]string, 0)
	for _, workflow := range view.Workflows {
		workflowNames = append(workflowNames, workflow.WorkflowName)
	}

	for _, w := range workflowList {
		if !utils.Contains(workflowNames, w.WorkflowName) && w.Enabled {
			switch w.WorkflowType {
			case "custom":
				w.WorkflowType = setting.CustomWorkflowType
			case "product":
				w.WorkflowType = setting.ProductWorkflowType
			default:
				return fmt.Errorf("invalid workflow type %s", w.WorkflowType)
			}

			view.Workflows = append(view.Workflows, w)
			continue
		}
	}

	for _, wdb := range view.Workflows {
		for _, wuser := range workflowList {
			if wdb.WorkflowName == wuser.WorkflowName {
				wdb.Enabled = wuser.Enabled
			}
		}
	}

	input := &commonmodels.WorkflowView{
		ID:          view.ID,
		Name:        view.Name,
		ProjectName: projectName,
		Workflows:   view.Workflows,
	}
	return UpdateWorkflowView(input, username, logger)
}

func OpenAPIGetWorkflowViews(projectName string, logger *zap.SugaredLogger) ([]*OpenAPIWorkflowViewBrief, error) {
	views, err := commonrepo.NewWorkflowViewColl().ListByProject(projectName)
	if err != nil {
		logger.Errorf("Failed to list workflow views for project %s, error: %s", projectName, err)
		return nil, err
	}

	resp := make([]*OpenAPIWorkflowViewBrief, 0)
	for _, v := range views {
		view := &OpenAPIWorkflowViewBrief{
			Name:        v.Name,
			UpdateTime:  v.UpdateTime,
			UpdateBy:    v.UpdateBy,
			ProjectName: projectName,
			Workflows:   make([]*ViewWorkflow, 0),
		}
		for _, w := range v.Workflows {
			if w.Enabled {
				wf := &ViewWorkflow{
					WorkflowName: w.WorkflowName,
				}
				if w.WorkflowType == setting.CustomWorkflowType {
					wf.WorkflowType = "custom"
				}
				if w.WorkflowType == setting.ProductWorkflowType {
					wf.WorkflowType = "product"
				}
				view.Workflows = append(view.Workflows, wf)
			}
		}
		resp = append(resp, view)
	}

	return resp, nil
}

func GetInputUpdater(job *commonmodels.Job, input interface{}, workflow *commonmodels.WorkflowV4) (CustomJobInput, error) {
	return getInputUpdater(job, input, workflow, false)
}

func getInputUpdater(job *commonmodels.Job, input interface{}, workflow *commonmodels.WorkflowV4, useProjectCodehosts bool) (CustomJobInput, error) {
	switch job.JobType {
	case config.JobPlugin:
		updater := new(PluginJobInput)
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobFreestyle:
		updater := new(FreestyleJobInput)
		updater.OpenAPIBasicInfo = &OpenAPIBasicInfo{
			workflow:            workflow,
			useProjectCodehosts: useProjectCodehosts,
		}
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobZadigBuild:
		updater := new(ZadigBuildJobInput)
		updater.OpenAPIBasicInfo = &OpenAPIBasicInfo{
			workflow:            workflow,
			useProjectCodehosts: useProjectCodehosts,
		}
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobZadigDeploy:
		updater := new(ZadigDeployJobInput)
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobK8sBlueGreenDeploy:
		updater := new(BlueGreenDeployJobInput)
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobK8sCanaryDeploy:
		updater := new(CanaryDeployJobInput)
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobCustomDeploy:
		updater := new(CustomDeployJobInput)
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobK8sBlueGreenRelease, config.JobK8sCanaryRelease:
		updater := new(EmptyInput)
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobZadigTesting:
		updater := new(ZadigTestingJobInput)
		updater.OpenAPIBasicInfo = &OpenAPIBasicInfo{
			workflow:            workflow,
			useProjectCodehosts: useProjectCodehosts,
		}
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobK8sGrayRelease:
		updater := new(GrayReleaseJobInput)
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobK8sGrayRollback:
		updater := new(GrayRollbackJobInput)
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobK8sPatch:
		updater := new(K8sPatchJobInput)
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobZadigScanning:
		updater := new(ZadigScanningJobInput)
		updater.OpenAPIBasicInfo = &OpenAPIBasicInfo{
			workflow:            workflow,
			useProjectCodehosts: useProjectCodehosts,
		}
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobZadigVMDeploy:
		updater := new(ZadigVMDeployJobInput)
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobApproval:
		updater := new(ApprovalJobInput)
		return updater, nil
	case config.JobAIReleaseSpecialist, config.JobAI:
		updater := new(EmptyInput)
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobSQL:
		updater := new(SQLJobInput)
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobTapd:
		updater := new(TapdJobInput)
		err := commonmodels.IToi(input, updater)
		return updater, err
	case config.JobNacos:
		updater := new(NacosJobInput)
		err := commonmodels.IToi(input, updater)
		return updater, err
	default:
		return nil, errors.New("undefined job type of type:" + string(job.JobType))
	}
}

func OpenAPIDeleteCustomWorkflowV4(workflowName, projectName string, logger *zap.SugaredLogger) error {
	return DeleteWorkflowV4(workflowName, logger)
}

func OpenAPIGetCustomWorkflowV4(workflowName, projectName string, logger *zap.SugaredLogger) (*OpenAPIWorkflowV4Detail, error) {
	workflow, err := commonrepo.NewWorkflowV4Coll().Find(workflowName)
	if err != nil {
		return nil, err
	}

	var templateBinding *commonmodels.WorkflowTemplateBinding
	if isTemplateBindingEnabled(workflow) {
		// the stored binding state is returned as saved; the definition is rendered on the base version
		binding := *workflow.TemplateBinding
		templateBinding = &binding
		if templateBinding.DeltaPatches == nil {
			templateBinding.DeltaPatches = make([]*commonmodels.JSONPatchOperation, 0)
		}
		workflow, err = renderTemplateBoundWorkflowOnBase(workflow)
		if err != nil {
			return nil, e.ErrFindWorkflow.AddErr(err)
		}
	}

	resp := &OpenAPIWorkflowV4Detail{
		Name:             workflow.Name,
		DisplayName:      workflow.DisplayName,
		ProjectName:      projectName,
		Description:      workflow.Description,
		CreatedBy:        workflow.CreatedBy,
		CreateTime:       workflow.CreateTime,
		UpdatedBy:        workflow.UpdatedBy,
		UpdateTime:       workflow.UpdateTime,
		TemplateBinding:  templateBinding,
		Params:           workflow.Params,
		NotifyCtls:       workflow.NotifyCtls,
		ShareStorages:    workflow.ShareStorages,
		ConcurrencyLimit: workflow.ConcurrencyLimit,
	}

	stages := make([]*OpenAPIStage, 0)
	for _, st := range workflow.Stages {
		stage := &OpenAPIStage{
			ID:       st.ID,
			Name:     st.Name,
			Parallel: st.Parallel,
			Jobs:     st.Jobs,
		}

		stages = append(stages, stage)
	}
	resp.Stages = stages
	return resp, nil
}

// OpenAPIUpdateWorkflowTemplateBinding replaces the complete delta set of a template bound workflow located by project and name.
// All instance fields are kept from the stored workflow; only the binding and the fields inherited from the template change.
func OpenAPIUpdateWorkflowTemplateBinding(workflow *commonmodels.WorkflowV4, user string, deltaPatches []*commonmodels.JSONPatchOperation, logger *zap.SugaredLogger) error {
	if !isTemplateBindingEnabled(workflow) {
		return e.ErrUpsertWorkflow.AddDesc(fmt.Sprintf("workflow %s is not template bound", workflow.Name))
	}

	updated := new(commonmodels.WorkflowV4)
	if err := util.DeepCopy(updated, workflow); err != nil {
		return e.ErrUpsertWorkflow.AddErr(err)
	}
	version, err := getTemplateVersion(workflow.TemplateBinding.TemplateID, workflow.TemplateBinding.BaseVersion)
	if err != nil {
		return e.ErrUpsertWorkflow.AddErr(err)
	}
	rendered, err := applyOpenAPIWorkflowTemplateBindingDelta(workflowFromTemplateSnapshot(version.Snapshot, workflow), deltaPatches)
	if err != nil {
		return e.ErrUpsertWorkflow.AddErr(err)
	}
	updated.TemplateBinding.DeltaPatches = deltaPatches
	// Discard diagnostics for the replaced delta; latest-template compatibility is computed by the status endpoint.
	updated.TemplateBinding.ConflictCount = 0
	updated.TemplateBinding.InvalidPatches = nil
	applyTemplateBindingInheritedFields(updated, rendered)

	if err := controller.CreateWorkflowController(updated).Validate(controller.ValidateDefinition, nil); err != nil {
		return e.ErrUpsertWorkflow.AddErr(err)
	}
	if err := runtimeJobController.PrepareAIReleaseSpecialistRulePlans(updated, workflow); err != nil {
		return e.ErrUpsertWorkflow.AddErr(err)
	}

	updated.UpdatedBy = user
	updated.UpdateTime = time.Now().Unix()
	if err := commonrepo.NewWorkflowV4Coll().Update(workflow.ID.Hex(), updated); err != nil {
		logger.Errorf("failed to update template binding of workflow %s: %s", workflow.Name, err)
		return e.ErrUpsertWorkflow.AddErr(err)
	}
	return nil
}

func applyOpenAPIWorkflowTemplateBindingDelta(base *commonmodels.WorkflowV4, patches []*commonmodels.JSONPatchOperation) (*commonmodels.WorkflowV4, error) {
	for _, patch := range patches {
		if patch == nil {
			return nil, fmt.Errorf("nil json patch operation")
		}
		if !isTemplateBindingInheritedPath(patch.Path) || (patch.From != "" && !isTemplateBindingInheritedPath(patch.From)) {
			return nil, fmt.Errorf("delta patch must stay within template inherited fields: path %q, from %q", patch.Path, patch.From)
		}
	}
	_, rendered, err := validateFrontendWorkflowDelta(base, patches)
	if err != nil {
		return nil, err
	}
	// Compare the result so replacing an entire stage or job cannot bypass the restrictions.
	if len(base.Stages) != len(rendered.Stages) {
		return nil, fmt.Errorf("stages cannot be added or removed from a template bound workflow")
	}
	for stageIndex, stage := range rendered.Stages {
		baseStage := base.Stages[stageIndex]
		if stage == nil || baseStage == nil || stage.ID != baseStage.ID || len(stage.Jobs) != len(baseStage.Jobs) {
			return nil, fmt.Errorf("stage %d must retain the template's ID and job structure", stageIndex)
		}
		for jobIndex, job := range stage.Jobs {
			baseJob := baseStage.Jobs[jobIndex]
			if job == nil || baseJob == nil || job.ID != baseJob.ID || job.JobType != baseJob.JobType {
				return nil, fmt.Errorf("stage %d job %d must retain the template's job ID and type", stageIndex, jobIndex)
			}
			if job.RunPolicy != baseJob.RunPolicy || !reflect.DeepEqual(job.ExecutePolicy, baseJob.ExecutePolicy) || !reflect.DeepEqual(job.ErrorPolicy, baseJob.ErrorPolicy) {
				return nil, fmt.Errorf("stage %d job %d must retain the template's run_policy, execute_policy and error_policy", stageIndex, jobIndex)
			}
		}
	}
	return rendered, nil
}

func OpenAPIGetCustomWorkflowV4List(args *OpenAPIWorkflowV4ListReq, logger *zap.SugaredLogger) (*OpenAPIWorkflowListResp, error) {
	customWorkflowNames := make([]string, 0)
	productWorkflowNames := make([]string, 0)
	if args.ViewName != "" {
		view, err := commonrepo.NewWorkflowViewColl().Find(args.ProjectKey, args.ViewName)
		if err != nil {
			if err != mongo.ErrNoDocuments && err != mongo.ErrNilDocument {
				logger.Errorf("Failed to find workflow view %s in project %s, error: %s", args.ViewName, args.ProjectKey, err)
				return nil, fmt.Errorf("failed to find workflow view %s in project %s", args.ViewName, args.ProjectKey)
			}
		} else {
			for _, workflow := range view.Workflows {
				if workflow.WorkflowType == setting.CustomWorkflowType && workflow.Enabled {
					customWorkflowNames = append(customWorkflowNames, workflow.WorkflowName)
				}
				if workflow.WorkflowType == setting.ProductWorkflowType && workflow.Enabled {
					productWorkflowNames = append(productWorkflowNames, workflow.WorkflowName)
				}
			}
		}
	}

	customs, _, err := commonrepo.NewWorkflowV4Coll().List(&commonrepo.ListWorkflowV4Option{
		ProjectName: args.ProjectKey,
		Names:       customWorkflowNames,
	}, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("failed to list custom workflow from db, error: %v", err)
	}

	products, err := commonrepo.NewWorkflowColl().List(&commonrepo.ListWorkflowOption{
		Projects: []string{args.ProjectKey},
		Names:    productWorkflowNames,
		IsSort:   true,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list product workflow from db, error: %v", err)
	}

	resp := &OpenAPIWorkflowListResp{
		Workflows: make([]*WorkflowBrief, 0),
	}
	for _, workflow := range customs {
		resp.Workflows = append(resp.Workflows, &WorkflowBrief{
			WorkflowName: workflow.Name,
			DisplayName:  workflow.DisplayName,
			UpdateBy:     workflow.UpdatedBy,
			UpdateTime:   workflow.UpdateTime,
			Type:         "custom",
		})
	}
	for _, workflow := range products {
		resp.Workflows = append(resp.Workflows, &WorkflowBrief{
			WorkflowName: workflow.Name,
			DisplayName:  workflow.DisplayName,
			UpdateBy:     workflow.UpdateBy,
			UpdateTime:   workflow.UpdateTime,
			Type:         "product",
		})
	}
	return resp, nil
}

func OpenAPIRetryCustomWorkflowTaskV4(name, projectName string, taskID int64, logger *zap.SugaredLogger) error {
	return RetryWorkflowTaskV4(name, taskID, logger)
}

func OpenAPIGetCustomWorkflowTaskV4(name, projectName string, pageNum, pageSize int64, logger *zap.SugaredLogger) (*OpenAPIWorkflowV4TaskListResp, error) {
	filter := &TaskHistoryFilter{
		WorkflowName: name,
		ProjectName:  projectName,
		PageNum:      pageNum,
		PageSize:     pageSize,
	}

	tasks, total, err := ListWorkflowTaskV4ByFilter(filter, nil, logger)
	if err != nil {
		logger.Errorf("OpenAPI: ListWorkflowTaskV4ByFilter err:%v", err)
		return nil, err
	}

	resp := &OpenAPIWorkflowV4TaskListResp{
		Total:         total,
		WorkflowTasks: make([]*OpenAPIWorkflowV4Task, 0),
	}
	for _, task := range tasks {
		wt := &OpenAPIWorkflowV4Task{
			WorkflowName: task.WorkflowName,
			DisplayName:  task.WorkflowDisplayName,
			ProjectName:  projectName,
			TaskID:       task.TaskID,
			CreateTime:   task.CreateTime,
			StartTime:    task.StartTime,
			EndTime:      task.EndTime,
			TaskCreator:  task.TaskCreator,
			Status:       task.Status.ToLower(),
		}
		resp.WorkflowTasks = append(resp.WorkflowTasks, wt)
	}

	return resp, nil
}

// filterOpenAPINacosOptions keeps only the fixed configs as options when a Nacos job fixes them,
// because such a job runs exactly those configs. Content is read on demand by OpenAPIGetNacosJobConfig.
func filterOpenAPINacosOptions(workflow *commonmodels.WorkflowV4) error {
	for _, stage := range workflow.Stages {
		for _, job := range stage.Jobs {
			if job.JobType != config.JobNacos {
				continue
			}
			spec := new(commonmodels.NacosJobSpec)
			if err := commonmodels.IToi(job.Spec, spec); err != nil {
				return fmt.Errorf("failed to decode nacos job %s: %w", job.Name, err)
			}
			if !spec.DataFixed {
				continue
			}
			fixedSet := sets.NewString()
			for _, data := range spec.DefaultNacosDatas {
				fixedSet.Insert(data.Group + "/" + data.DataID)
			}
			options := make([]*types.NacosConfig, 0, len(spec.NacosDataOptions))
			for _, option := range spec.NacosDataOptions {
				if fixedSet.Has(option.Group + "/" + option.DataID) {
					options = append(options, option)
				}
			}
			spec.NacosDataOptions = options
			job.Spec = spec
		}
	}
	return nil
}

type OpenAPINacosJobConfig struct {
	NamespaceID string `json:"namespace_id"`
	Group       string `json:"group"`
	DataID      string `json:"data_id"`
	Format      string `json:"format"`
	Content     string `json:"content"`
}

// OpenAPIGetNacosJobConfig reads the current content of one config that the Nacos job lets users select.
func OpenAPIGetNacosJobConfig(projectKey, workflowKey, jobName, namespaceID, group, dataID string, log *zap.SugaredLogger) (*OpenAPINacosJobConfig, error) {
	// Render template-bound workflows, so the job matches what the preset shows and what runs.
	workflow, err := FindWorkflowV4RenderedForExecution(workflowKey, log)
	if err != nil {
		return nil, err
	}
	if workflow.Project != projectKey {
		return nil, e.ErrInvalidParam.AddDesc("workflow does not belong to the specified project")
	}

	job, err := workflow.FindJob(jobName, "")
	if err != nil {
		return nil, e.ErrNotFound.AddDesc(fmt.Sprintf("job %s not found in workflow %s", jobName, workflowKey))
	}
	if job.JobType != config.JobNacos {
		return nil, e.ErrInvalidParam.AddDesc(fmt.Sprintf("job %s is not a nacos job", jobName))
	}
	spec := new(commonmodels.NacosJobSpec)
	if err := commonmodels.IToi(job.Spec, spec); err != nil {
		return nil, fmt.Errorf("failed to decode nacos job %s: %w", jobName, err)
	}
	if err := setNacosJobNamespace(spec, namespaceID); err != nil {
		return nil, e.ErrInvalidParam.AddDesc(err.Error())
	}
	if err := checkNacosJobConfig(spec, group, dataID); err != nil {
		return nil, e.ErrInvalidParam.AddDesc(err.Error())
	}

	client, err := commonservice.GetNacosClient(spec.NacosID)
	if err != nil {
		return nil, e.ErrGetNacosInfo.AddErr(err)
	}
	current, err := client.GetConfig(dataID, group, spec.NamespaceID)
	if err != nil {
		return nil, e.ErrGetNacosInfo.AddErr(err)
	}
	return &OpenAPINacosJobConfig{
		NamespaceID: spec.NamespaceID,
		Group:       group,
		DataID:      dataID,
		Format:      current.Format,
		Content:     current.Content,
	}, nil
}
