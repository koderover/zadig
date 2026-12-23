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
	"errors"
	"fmt"
	"strings"

	"go.mongodb.org/mongo-driver/mongo"
	"go.uber.org/zap"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	commonservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/webhook"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/workflowcontroller"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/util"
	commonutil "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/util"
	workflowservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/workflow/service/workflow"
	jobctrl "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/workflow/service/workflow/controller/job"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/client/systemconfig"
	internalhandler "github.com/koderover/zadig/v2/pkg/shared/handler"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/tool/sonar"
	"github.com/koderover/zadig/v2/pkg/types"
	jobspec "github.com/koderover/zadig/v2/pkg/types/job"
	stepspec "github.com/koderover/zadig/v2/pkg/types/step"
)

func CreateScanningModule(username string, args *Scanning, log *zap.SugaredLogger) error {
	if len(args.Name) == 0 {
		return e.ErrCreateScanningModule.AddDesc("empty Name")
	}
	if err := commonutil.ValidateGeneratedWorkflowJobName(args.Name, commonutil.GenerateScanningModuleJobName); err != nil {
		return e.ErrCreateScanningModule.AddDesc(err.Error())
	}
	if args.AdvancedSetting == nil {
		return e.ErrCreateScanningModule.AddDesc("advanced settings cannot be empty")
	}
	if args.ScannerType == types.ScannerTypeAIReview {
		if err := validateAIReviewScanningConfig(args); err != nil {
			return e.ErrCreateScanningModule.AddErr(err)
		}
	}

	err := util.CheckDefineResourceParam(args.AdvancedSetting.ResReq, args.AdvancedSetting.ResReqSpec)
	if err != nil {
		return e.ErrCreateScanningModule.AddErr(err)
	}

	updatedHooks, err := scanningWebhookItems(args)
	if err != nil {
		return err
	}
	err = commonservice.ProcessWebhook(updatedHooks, nil, webhook.ScannerPrefix+args.Name, log, args.ScannerType == types.ScannerTypeAIReview && len(updatedHooks) > 0)
	if err != nil {
		return e.ErrCreateScanningModule.AddErr(err)
	}

	scanningModule := ConvertToDBScanningModule(args)
	scanningModule.UpdatedBy = username

	err = commonrepo.NewScanningColl().Create(scanningModule)

	if err != nil {
		log.Errorf("Create scanning module %s error: %s", args.Name, err)
		return e.ErrCreateScanningModule.AddErr(err)
	}

	return nil
}

func UpdateScanningModule(id, username string, args *Scanning, log *zap.SugaredLogger) error {
	if len(args.Name) == 0 {
		return e.ErrUpdateScanningModule.AddDesc("empty Name")
	}
	if err := commonutil.ValidateGeneratedWorkflowJobName(args.Name, commonutil.GenerateScanningModuleJobName); err != nil {
		return e.ErrUpdateScanningModule.AddDesc(err.Error())
	}
	if args.AdvancedSetting == nil {
		return e.ErrUpdateScanningModule.AddDesc("advanced settings cannot be empty")
	}
	if args.ScannerType == types.ScannerTypeAIReview {
		if err := validateAIReviewScanningConfig(args); err != nil {
			return e.ErrUpdateScanningModule.AddErr(err)
		}
	}

	scanning, err := commonrepo.NewScanningColl().GetByID(id)
	if err != nil {
		log.Errorf("failed to get scanning information to update webhook, err: %s", err)
		return err
	}

	err = util.CheckDefineResourceParam(args.AdvancedSetting.ResReq, args.AdvancedSetting.ResReqSpec)
	if err != nil {
		return e.ErrUpdateScanningModule.AddErr(err)
	}

	updatedHooks, err := scanningWebhookItems(args)
	if err != nil {
		return err
	}
	currentHooks, err := scanningWebhookItems(&Scanning{ScannerType: scanning.ScannerType, Repos: scanning.Repos, AdvancedSetting: scanning.AdvancedSetting})
	if err != nil {
		return err
	}
	err = commonservice.ProcessWebhook(updatedHooks, currentHooks, webhook.ScannerPrefix+args.Name, log, args.ScannerType == types.ScannerTypeAIReview && len(updatedHooks) > 0)
	if err != nil {
		log.Errorf("failed to process webhook for scanning: %s, the error is: %s", args.Name, err)
		return e.ErrUpdateScanningModule.AddErr(err)
	}

	scanningModule := ConvertToDBScanningModule(args)
	scanningModule.UpdatedBy = username

	err = commonrepo.NewScanningColl().Update(id, scanningModule)

	if err != nil {
		log.Errorf("update scanning module %s error: %s", args.Name, err)
		return e.ErrUpdateScanningModule.AddErr(err)
	}

	return nil
}

func scanningWebhookItems(args *Scanning) ([]*commonmodels.ScanningHook, error) {
	var hooks []*commonmodels.ScanningHook
	if args.AdvancedSetting != nil && args.AdvancedSetting.HookCtl != nil && args.AdvancedSetting.HookCtl.Enabled {
		hooks = append(hooks, args.AdvancedSetting.HookCtl.Items...)
	}
	if args.ScannerType != types.ScannerTypeAIReview {
		return hooks, nil
	}
	// Feedback events are needed for manual reviews too. Select the repository
	// independently of the automatic task trigger configuration.
	for _, repo := range args.Repos {
		if repo == nil {
			continue
		}
		source := repo.Source
		if source == "" {
			host, err := systemconfig.New().GetRawCodeHost(repo.CodehostID)
			if err != nil {
				return nil, fmt.Errorf("resolve AI review repository provider: %w", err)
			}
			source = host.Type
		}
		if !strings.EqualFold(source, types.ProviderGitlab) && !strings.EqualFold(source, types.ProviderGithub) {
			continue
		}
		owner := repo.GetRepoNamespace()
		found := false
		for _, hook := range hooks {
			if hook != nil && hook.CodehostID == repo.CodehostID && hook.RepoOwner == owner && hook.RepoName == repo.RepoName {
				found = true
				break
			}
		}
		if !found {
			hooks = append(hooks, &commonmodels.ScanningHook{CodehostID: repo.CodehostID, Source: source, RepoOwner: owner, RepoName: repo.RepoName})
		}
	}
	return hooks, nil
}

func validateAIReviewScanningConfig(args *Scanning) error {
	if args.CheckQualityGate {
		if err := commonservice.ValidateReviewFailOn(args.ReviewFailOn); err != nil {
			return err
		}
	}
	if args.Infrastructure != "" && args.Infrastructure != setting.JobK8sInfrastructure {
		return fmt.Errorf("AI review scanning only supports Kubernetes infrastructure")
	}
	if len(args.Repos) != 1 || args.Repos[0] == nil {
		return fmt.Errorf("AI review scanning requires exactly one Git repository")
	}
	repo := args.Repos[0]
	if repo.Source == types.ProviderPerforce {
		return fmt.Errorf("AI review scanning does not support Perforce repositories")
	}
	if repo.Tag != "" {
		return fmt.Errorf("AI review scanning does not support tag review")
	}
	return nil
}

type ListCodeRepoScanningRespItem struct {
	CodehostID        int                 `json:"codehost_id"`
	Source            string              `json:"source"`
	RepoNamespace     string              `json:"repo_namespace"`
	RepoName          string              `json:"repo_name"`
	CodeRepoScannings []*CodeRepoScanning `json:"code_repo_scannings"`
}

type CodeRepoScanning struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	ScannerType    string `json:"scanner_type"`
	Description    string `json:"description"`
	TimesRun       int64  `json:"times_run"`
	AverageRuntime int64  `json:"run_time_average"`
	CreatedAt      int64  `json:"created_at"`
	UpdatedAt      int64  `json:"updated_at"`
	UpdateBy       string `json:"update_by"`
	// Repos          []*types.Repository `json:"repos"`
	// ClusterID   string                 `json:"cluster_id"`
	// Envs        []*commonmodels.KeyVal `json:"key_vals"`
}

func listScanningStatistics(projectName string, scannings []*commonmodels.Scanning) (map[string]ScanningStatistic, error) {
	names := make([]string, 0, len(scannings))
	for _, scanning := range scannings {
		names = append(names, commonutil.GenScanningWorkflowName(scanning.ID.Hex()))
	}
	rows, err := commonrepo.NewworkflowTaskv4Coll().GetScanningTaskStatistics(projectName, names)
	if err != nil {
		return nil, fmt.Errorf("failed to get scanning task statistics: %w", err)
	}
	stats := make(map[string]ScanningStatistic, len(rows))
	for _, row := range rows {
		stats[row.WorkflowName] = ScanningStatistic{
			TimesRun:       row.TimesRun,
			AverageRuntime: row.TotalRuntime / row.TimesRun,
		}
	}
	return stats, nil
}

func ListCodeRepoScannings(ctx *internalhandler.Context, projectName string) ([]*ListCodeRepoScanningRespItem, int64, error) {
	scanningList, _, err := commonrepo.NewScanningColl().List(&commonrepo.ScanningListOption{ProjectName: projectName}, 0, 0)
	if err != nil {
		ctx.Logger.Errorf("failed to list scanning list from mongodb, the error is: %s", err)
		return nil, 0, err
	}

	repoItemMap := make(map[string]*ListCodeRepoScanningRespItem)
	repoKeys := make([]string, 0)
	// scannings that have no repo configured, they are grouped into a single item at the end of the response
	noRepoScannings := make([]*CodeRepoScanning, 0)

	stats, err := listScanningStatistics(projectName, scanningList)
	if err != nil {
		return nil, 0, err
	}
	for _, scanning := range scanningList {
		stat := stats[commonutil.GenScanningWorkflowName(scanning.ID.Hex())]
		item := &CodeRepoScanning{
			ID:             scanning.ID.Hex(),
			Name:           scanning.Name,
			ScannerType:    string(scanning.ScannerType),
			Description:    scanning.Description,
			TimesRun:       stat.TimesRun,
			AverageRuntime: stat.AverageRuntime,
			CreatedAt:      scanning.CreatedAt,
			UpdatedAt:      scanning.GetUpdatedAt(),
			UpdateBy:       scanning.UpdatedBy,
		}

		if len(scanning.Repos) == 0 || scanning.Repos[0] == nil {
			noRepoScannings = append(noRepoScannings, item)
			continue
		}

		repo := scanning.Repos[0]
		namespace := repo.GetRepoNamespace()
		key := fmt.Sprintf("%d/%s/%s", repo.CodehostID, namespace, repo.RepoName)
		if _, ok := repoItemMap[key]; !ok {
			repoItemMap[key] = &ListCodeRepoScanningRespItem{
				CodehostID:        repo.CodehostID,
				Source:            repo.Source,
				RepoNamespace:     namespace,
				RepoName:          repo.RepoName,
				CodeRepoScannings: make([]*CodeRepoScanning, 0),
			}
			repoKeys = append(repoKeys, key)
		}
		repoItemMap[key].CodeRepoScannings = append(repoItemMap[key].CodeRepoScannings, item)
	}

	resp := make([]*ListCodeRepoScanningRespItem, 0, len(repoKeys))
	for _, key := range repoKeys {
		resp = append(resp, repoItemMap[key])
	}

	if len(noRepoScannings) > 0 {
		resp = append(resp, &ListCodeRepoScanningRespItem{
			CodeRepoScannings: noRepoScannings,
		})
	}

	return resp, int64(len(resp)), nil
}

func ListScanningModule(projectName string, log *zap.SugaredLogger) ([]*ListScanningRespItem, int64, error) {
	scanningList, total, err := commonrepo.NewScanningColl().List(&commonrepo.ScanningListOption{ProjectName: projectName}, 0, 0)
	if err != nil {
		log.Errorf("failed to list scanning list from mongodb, the error is: %s", err)
		return nil, 0, err
	}
	resp := make([]*ListScanningRespItem, 0)
	stats, err := listScanningStatistics(projectName, scanningList)
	if err != nil {
		return nil, 0, err
	}
	for _, scanning := range scanningList {
		stat := stats[commonutil.GenScanningWorkflowName(scanning.ID.Hex())]
		item := &ListScanningRespItem{
			ID:          scanning.ID.Hex(),
			Name:        scanning.Name,
			Description: scanning.Description,
			Type:        scanning.ScannerType,
			Statistics:  &stat,
			Repos:       scanning.Repos,
			CreatedAt:   scanning.CreatedAt,
			UpdatedAt:   scanning.GetUpdatedAt(),
			ClusterID:   scanning.AdvancedSetting.ClusterID,
			Envs:        scanning.Envs,
		}

		if scanning.TemplateID != "" {
			tmpl, err := commonrepo.NewScanningTemplateColl().Find(&commonrepo.ScanningTemplateQueryOption{ID: scanning.TemplateID})
			if err != nil {
				// we print error in logger but we don't block the listing
				log.Errorf("failed to find scanning of id: %s, error: %s", scanning.TemplateID, err)
			} else {
				item.Envs = renderKeyVals(scanning.Envs, tmpl.Envs)
			}
		}

		resp = append(resp, item)
	}
	return resp, total, nil
}

func GetScanningModuleByID(id string, log *zap.SugaredLogger) (*Scanning, error) {
	scanning, err := commonrepo.NewScanningColl().GetByID(id)
	if err != nil {
		log.Errorf("failed to get scanning from mongodb, the error is: %s", err)
		return nil, err
	}

	if scanning.AdvancedSetting != nil {
		if scanning.AdvancedSetting.StrategyID == "" {
			clusterID := scanning.AdvancedSetting.ClusterID
			if clusterID == "" {
				clusterID = setting.LocalClusterID
			}
			cluster, err := commonrepo.NewK8SClusterColl().FindByID(clusterID)
			if err != nil {
				if err != mongo.ErrNoDocuments {
					return nil, fmt.Errorf("failed to find cluster %s, error: %v", scanning.AdvancedSetting.ClusterID, err)
				}
			} else if cluster.AdvancedConfig != nil {
				strategies := cluster.AdvancedConfig.ScheduleStrategy
				for _, strategy := range strategies {
					if strategy.Default {
						scanning.AdvancedSetting.StrategyID = strategy.StrategyID
						break
					}
				}
			}
		}

		if scanning.AdvancedSetting.Cache == nil {
			scanning.AdvancedSetting.Cache = &commonmodels.ScanningCacheSetting{
				CacheEnable:  false,
				CacheDirType: "",
				CacheUserDir: "",
			}
		}

		if scanning.AdvancedSetting.ConcurrencyLimit == 0 {
			scanning.AdvancedSetting.ConcurrencyLimit = -1
		}
	}

	for _, notify := range scanning.AdvancedSetting.NotifyCtls {
		err := notify.GenerateNewNotifyConfigWithOldData()
		if err != nil {
			log.Errorf(err.Error())
			return nil, err
		}
	}

	if scanning.TemplateID != "" {
		tmpl, err := commonrepo.NewScanningTemplateColl().Find(&commonrepo.ScanningTemplateQueryOption{ID: scanning.TemplateID})
		if err != nil {
			// we print error in logger but we don't block the listing
			log.Errorf("failed to find scanning of id: %s, error: %s", scanning.TemplateID, err)
			return nil, err
		}
		scanning.Envs = renderKeyVals(scanning.Envs, tmpl.Envs)
	}

	return ConvertDBScanningModule(scanning), nil
}

func DeleteScanningModuleByID(id string, log *zap.SugaredLogger) error {
	scanning, err := commonrepo.NewScanningColl().GetByID(id)
	if err != nil {
		log.Errorf("failed to get scanning from mongodb, the error is: %s", err)
		return err
	}

	hooks, err := scanningWebhookItems(&Scanning{ScannerType: scanning.ScannerType, Repos: scanning.Repos, AdvancedSetting: scanning.AdvancedSetting})
	if err != nil {
		return err
	}
	err = commonservice.ProcessWebhook(nil, hooks, webhook.ScannerPrefix+scanning.Name, log)
	if err != nil {
		log.Errorf("failed to process webhook for scanning module: %s, the error is: %s", id, err)
		return err
	}

	err = commonrepo.NewScanningColl().DeleteByID(id)
	if err != nil {
		log.Errorf("failed to delete scanning from mongodb, the error is: %s", err)
	}
	return err
}

// CreateScanningTaskV2 uses notificationID if the task is triggered by webhook, otherwise it should be empty
func CreateScanningTaskV2(id, username, account, userID string, req *CreateScanningTaskReq, notificationID string, log *zap.SugaredLogger) (int64, error) {

	scanningInfo, err := commonrepo.NewScanningColl().GetByID(id)
	if err != nil {
		log.Errorf("failed to get scanning from mongodb, the error is: %s", err)
		return 0, err
	}

	scanningWorkflow, err := generateCustomWorkflowFromScanningModule(scanningInfo, req, notificationID, log)
	if err != nil {
		log.Errorf("failed to getenerate custom workflow from mongodb, the error is: %s", err)
		return 0, err
	}
	scanningWorkflow.HookPayload = req.HookPayload

	createResp, err := workflowservice.CreateWorkflowTaskV4(&workflowservice.CreateWorkflowTaskV4Args{
		Name:    username,
		Account: account,
		UserID:  userID,
		Type:    config.WorkflowTaskTypeScanning,
	}, scanningWorkflow, log)

	if createResp != nil {
		return createResp.TaskID, err
	}

	return 0, err
}

func ListScanningTask(id string, pageNum, pageSize int, log *zap.SugaredLogger) (*ListScanningTaskResp, error) {
	scanningInfo, err := commonrepo.NewScanningColl().GetByID(id)
	if err != nil {
		log.Errorf("failed to get scanning from mongodb, the error is: %s", err)
		return nil, err
	}

	workflowName := commonutil.GenScanningWorkflowName(scanningInfo.ID.Hex())
	workflowTasks, total, err := commonrepo.NewworkflowTaskv4Coll().List(&commonrepo.ListWorkflowTaskV4Option{
		WorkflowName: workflowName,
		ProjectName:  scanningInfo.ProjectName,
		Skip:         (pageNum - 1) * pageSize,
		Limit:        pageSize,
	})

	if err != nil {
		log.Errorf("failed to find scanning module task of scanning: %s (common workflow name: %s), error: %s", scanningInfo.Name, workflowName, err)
		return nil, err
	}

	respList := make([]*ScanningTaskResp, 0)

	for _, workflowTask := range workflowTasks {
		status := workflowTask.Status
		if len(workflowTask.Stages) == 1 && len(workflowTask.Stages[0].Jobs) == 1 && workflowTask.Stages[0].Jobs[0].Status != "" {
			status = workflowTask.Stages[0].Jobs[0].Status
		}
		repoInfo, err := getScanningTaskRepoInfo(workflowTask)
		if err != nil {
			log.Warnf("failed to get repository info from scanning task %d: %s", workflowTask.TaskID, err)
			repoInfo = make([]*types.Repository, 0)
		}
		taskInfo := &ScanningTaskResp{
			ScanID:    workflowTask.TaskID,
			Status:    string(status),
			Creator:   workflowTask.TaskCreator,
			CreatedAt: workflowTask.CreateTime,
			StartTime: workflowTask.StartTime,
			RepoInfo:  repoInfo,
		}
		if status == config.StatusPassed || status == config.StatusCancelled || status == config.StatusFailed {
			taskInfo.RunTime = workflowTask.EndTime - workflowTask.StartTime
		}
		respList = append(respList, taskInfo)
	}

	return &ListScanningTaskResp{
		ScanInfo: &ScanningInfo{
			Editor:    scanningInfo.UpdatedBy,
			UpdatedAt: scanningInfo.GetUpdatedAt(),
		},
		ScanTasks:  respList,
		TotalTasks: total,
	}, nil
}

func getScanningTaskRepoInfo(workflowTask *commonmodels.WorkflowTask) ([]*types.Repository, error) {
	if workflowTask == nil || workflowTask.WorkflowArgs == nil {
		return nil, fmt.Errorf("scanning task workflow args cannot be empty")
	}
	if len(workflowTask.WorkflowArgs.Stages) != 1 ||
		workflowTask.WorkflowArgs.Stages[0] == nil ||
		len(workflowTask.WorkflowArgs.Stages[0].Jobs) != 1 ||
		workflowTask.WorkflowArgs.Stages[0].Jobs[0] == nil {
		return nil, fmt.Errorf("invalid scanning task workflow args")
	}

	spec := new(commonmodels.ZadigScanningJobSpec)
	if err := commonmodels.IToi(workflowTask.WorkflowArgs.Stages[0].Jobs[0].Spec, spec); err != nil {
		return nil, fmt.Errorf("decode scanning job spec: %w", err)
	}
	if len(spec.Scannings) != 1 || spec.Scannings[0] == nil {
		return nil, fmt.Errorf("invalid scanning task scan list: expect 1")
	}
	return spec.Scannings[0].GetReposWithoutCredentials(), nil
}

func GetScanningTaskInfo(scanningID string, taskID int64, log *zap.SugaredLogger) (*ScanningTaskDetail, error) {
	scanSvc := commonservice.NewScanningService()
	scanningInfo, err := scanSvc.GetByID(scanningID)
	if err != nil {
		log.Errorf("failed to get scanning from mongodb, the error is: %s", err)
		return nil, err
	}

	workflowName := commonutil.GenScanningWorkflowName(scanningInfo.ID.Hex())
	workflowTask, err := commonrepo.NewworkflowTaskv4Coll().Find(workflowName, taskID)
	if err != nil {
		log.Errorf("failed to find workflow task %d for scanning: %s, error: %s", taskID, scanningID, err)
		return nil, err
	}

	resultAddr := ""

	if len(workflowTask.Stages) != 1 || len(workflowTask.Stages[0].Jobs) != 1 {
		errMsg := "invalid test task!"
		log.Errorf(errMsg)
		return nil, errors.New(errMsg)
	}

	spec := new(commonmodels.ZadigScanningJobSpec)
	err = commonmodels.IToi(workflowTask.WorkflowArgs.Stages[0].Jobs[0].Spec, spec)
	if err != nil {
		log.Errorf("failed to decode testing job spec, err: %s", err)
		return nil, err
	}

	if len(spec.Scannings) != 1 {
		log.Errorf("invalid scanning custom workflow scan list length: expect 1")
		return nil, fmt.Errorf("invalid scanning custom workflow scan list length: expect 1")
	}

	jobTaskSpec := new(commonmodels.JobTaskFreestyleSpec)
	err = commonmodels.IToi(workflowTask.Stages[0].Jobs[0].Spec, jobTaskSpec)
	if err != nil {
		log.Errorf("failed to decode scanning job spec, err: %s", err)
		return nil, err
	}

	jobName := ""
	isHasArtifact := false
	htmlReport := false
	var aiReviewReport *AIReviewReportResult
	for _, step := range jobTaskSpec.Steps {
		if step.Name == config.TestJobArchiveResultStepName {
			if step.StepType != config.StepTarArchive {
				return nil, fmt.Errorf("step: %s was not a junit report step", step.Name)
			}
			if workflowTask.Stages[0].Jobs[0].Status == config.StatusPassed || workflowTask.Stages[0].Jobs[0].Status == config.StatusFailed {
				isHasArtifact = true
			}
			jobName = step.JobName
		}
		if step.Name == config.TestJobHTMLReportStepName {
			switch workflowTask.Stages[0].Jobs[0].Status {
			case config.StatusPassed, config.StatusFailed, config.StatusUnstable, config.StatusManualApproval:
				htmlReport = true
			}
			jobName = step.JobName
		}
		if step.StepType == config.StepAIReviewReport {
			reportSpec := new(stepspec.StepAIReviewReportSpec)
			if err := commonmodels.IToi(step.Spec, reportSpec); err != nil {
				return nil, fmt.Errorf("decode AI review report step: %w", err)
			}
			aiReviewReport = &AIReviewReportResult{
				Report:          reportSpec.Report,
				CollectionError: reportSpec.CollectionError,
			}
			jobName = step.JobName
		}
	}

	sonarMetrics := &stepspec.SonarMetrics{}
	if scanningInfo.ScannerType == types.ScannerTypeSonarQube {
		sonarInfo, err := commonrepo.NewSonarIntegrationColl().GetByID(context.TODO(), scanningInfo.SonarID)
		if err != nil {
			log.Errorf("failed to get sonar integration info, error: %s", err)
		} else {
			sonarURL := sonarInfo.ServerAddress
			jobKey := workflowTask.Stages[0].Jobs[0].Key

			projectScanningOutputKey := jobspec.GetJobOutputKey(jobKey, setting.WorkflowScanningJobOutputKeyProject)
			projectScanningOutputKey = workflowcontroller.GetContextKey(projectScanningOutputKey)
			projectKey := workflowTask.GlobalContext[projectScanningOutputKey]

			branchScanningOutputKey := jobspec.GetJobOutputKey(jobKey, setting.WorkflowScanningJobOutputKeyBranch)
			branchScanningOutputKey = workflowcontroller.GetContextKey(branchScanningOutputKey)
			branch := workflowTask.GlobalContext[branchScanningOutputKey]

			resultAddr, err = sonar.GetSonarAddress(sonarURL, projectKey, branch)
			if err != nil {
				resultAddr = sonarURL
				log.Errorf("failed to get sonar address, project key: %s, branch: %s, error: %v", projectKey, branch, err)
			}
		}

		for _, step := range jobTaskSpec.Steps {
			if step.StepType == config.StepSonarGetMetrics {
				stepSpec := &stepspec.StepSonarGetMetricsSpec{}
				commonmodels.IToi(step.Spec, &stepSpec)
				sonarMetrics = stepSpec.SonarMetrics
				break
			}
		}
	} else {
		sonarMetrics = nil
	}

	repoInfo := spec.Scannings[0].GetReposWithoutCredentials()

	status := workflowTask.Status
	if workflowTask.Stages[0].Jobs[0].Status != "" {
		status = workflowTask.Stages[0].Jobs[0].Status
	}
	errorMsg := workflowTask.Stages[0].Jobs[0].Error
	if errorMsg == "" {
		errorMsg = workflowTask.Stages[0].Error
	}
	if errorMsg == "" {
		errorMsg = workflowTask.Error
	}
	return &ScanningTaskDetail{
		Creator:        workflowTask.TaskCreator,
		Status:         string(status),
		Error:          errorMsg,
		CreateTime:     workflowTask.CreateTime,
		StartTime:      workflowTask.StartTime,
		EndTime:        workflowTask.EndTime,
		RepoInfo:       repoInfo,
		SonarMetrics:   sonarMetrics,
		ResultLink:     resultAddr,
		JobName:        jobName,
		IsHasArtifact:  isHasArtifact,
		HtmlReport:     htmlReport,
		JobDisplayName: workflowTask.Stages[0].Jobs[0].DisplayName,
		AIReviewReport: aiReviewReport,
	}, nil
}

func GetScanningTaskEvents(scanningID string, taskID int64, log *zap.SugaredLogger) (*commonmodels.Events, error) {
	scanSvc := commonservice.NewScanningService()
	scanningInfo, err := scanSvc.GetByID(scanningID)
	if err != nil {
		log.Errorf("failed to get scanning from mongodb, the error is: %s", err)
		return nil, err
	}

	workflowName := commonutil.GenScanningWorkflowName(scanningInfo.ID.Hex())
	workflowTask, err := commonrepo.NewworkflowTaskv4Coll().Find(workflowName, taskID)
	if err != nil {
		log.Errorf("failed to find workflow task %d for scanning: %s, error: %s", taskID, scanningID, err)
		return nil, err
	}

	if len(workflowTask.Stages) != 1 || len(workflowTask.Stages[0].Jobs) != 1 {
		errMsg := "invalid scan task!"
		log.Errorf(errMsg)
		return nil, errors.New(errMsg)
	}

	if events := workflowservice.ListRuntimeJobEventsFromKube(workflowTask.Stages[0].Jobs[0], log); events != nil {
		return events, nil
	}
	return &commonmodels.Events{}, nil
}

func generateCustomWorkflowFromScanningModule(scanInfo *commonmodels.Scanning, args *CreateScanningTaskReq, notificationID string, log *zap.SugaredLogger) (*commonmodels.WorkflowV4, error) {
	if scanInfo.ScannerType == types.ScannerTypeAIReview {
		if len(args.Repos) != 1 || args.Repos[0] == nil {
			return nil, fmt.Errorf("AI review scanning requires exactly one pull or merge request repository")
		}
		if err := args.Repos[0].NormalizeSinglePR(); err != nil {
			return nil, fmt.Errorf("invalid AI review scanning repository: %w", err)
		}
	}

	concurrencyLimit := 1
	if scanInfo.AdvancedSetting != nil {
		concurrencyLimit = scanInfo.AdvancedSetting.ConcurrencyLimit
	}
	// compatibility code
	if concurrencyLimit == 0 {
		concurrencyLimit = -1
	}

	for _, notify := range scanInfo.AdvancedSetting.NotifyCtls {
		err := notify.GenerateNewNotifyConfigWithOldData()
		if err != nil {
			log.Errorf(err.Error())
			return nil, err
		}
	}

	resp := &commonmodels.WorkflowV4{
		Name:             commonutil.GenScanningWorkflowName(scanInfo.ID.Hex()),
		DisplayName:      scanInfo.Name,
		Stages:           nil,
		Project:          scanInfo.ProjectName,
		CreatedBy:        "system",
		ConcurrencyLimit: concurrencyLimit,
		NotificationID:   notificationID,
		NotifyCtls:       scanInfo.AdvancedSetting.NotifyCtls,
	}

	stage := make([]*commonmodels.WorkflowStage, 0)

	repos := make([]*types.Repository, 0)
	scanInfoRepoMap := make(map[string]*types.Repository)
	for _, repo := range scanInfo.Repos {
		scanInfoRepoMap[repo.GetKey()] = repo
	}

	for _, arg := range args.Repos {
		scanInfoRepo, ok := scanInfoRepoMap[arg.GetKey()]
		if !ok {
			log.Errorf("failed to find scanning repo info for codehost: %d", arg.CodehostID)
			return nil, fmt.Errorf("failed to find scanning repo info for codehost: %d", arg.CodehostID)
		}

		rep, err := systemconfig.New().GetCodeHost(arg.CodehostID)
		if err != nil {
			log.Errorf("failed to get codehost info from mongodb, the error is: %s", err)
			return nil, err
		}

		repos = append(repos, &types.Repository{
			Source:             rep.Type,
			RepoOwner:          arg.RepoOwner,
			RepoName:           arg.RepoName,
			Branch:             arg.Branch,
			MergeBranches:      arg.MergeBranches,
			PR:                 arg.PR,
			PRs:                arg.PRs,
			CodehostID:         arg.CodehostID,
			OauthToken:         rep.AccessToken,
			Address:            rep.Address,
			Username:           rep.Username,
			Password:           rep.Password,
			EnableProxy:        rep.EnableProxy,
			RepoNamespace:      arg.RepoNamespace,
			Tag:                arg.Tag,
			AuthType:           rep.AuthType,
			SSHKey:             rep.SSHKey,
			PrivateAccessToken: rep.PrivateAccessToken,
			DepotType:          arg.DepotType,
			Stream:             arg.Stream,
			ViewMapping:        arg.ViewMapping,
			ChangeListID:       arg.ChangeListID,
			ShelveID:           arg.ShelveID,
			RemoteName:         scanInfoRepo.RemoteName,
			CheckoutPath:       scanInfoRepo.CheckoutPath,
			SubModules:         scanInfoRepo.SubModules,
		})
	}

	kvs := args.KeyVals

	if scanInfo.TemplateID != "" {
		template, err := commonrepo.NewScanningTemplateColl().Find(&commonrepo.ScanningTemplateQueryOption{ID: scanInfo.TemplateID})
		if err != nil {
			log.Errorf("failed to get scanning template, id: %s, error: %s", scanInfo.TemplateID, err)
			return nil, err
		}

		kvs = commonservice.MergeBuildEnvs(template.Envs.ToRuntimeList(), scanInfo.Envs.ToRuntimeList()).ToKVList()
	}

	scan := &commonmodels.ScanningModule{
		Name:        scanInfo.Name,
		ProjectName: scanInfo.ProjectName,
		Repos:       repos,
		KeyVals:     renderKeyVals(args.KeyVals, kvs).ToRuntimeList(),
	}

	// validate kv in the standalone scanning
	if err := jobctrl.ValidateRequiredRuntimeKeyVals(scan.KeyVals, fmt.Sprintf("scan %s", scanInfo.Name)); err != nil {
		return nil, err
	}

	job := make([]*commonmodels.Job, 0)
	job = append(job, &commonmodels.Job{
		Name:    commonutil.GenerateExecutionModuleJobName(scanInfo.Name),
		JobType: config.JobZadigScanning,
		Skipped: false,
		Spec: &commonmodels.ZadigScanningJobSpec{
			Scannings: []*commonmodels.ScanningModule{scan},
		},
	})

	stage = append(stage, &commonmodels.WorkflowStage{
		Name:     "scan",
		Parallel: false,
		Jobs:     job,
	})

	resp.Stages = stage

	return resp, nil
}

func renderKeyVals(input, origin commonmodels.KeyValList) commonmodels.KeyValList {
	for i, originKV := range origin {
		for _, inputKV := range input {
			if originKV.Key == inputKV.Key {
				// always use origin credential config.
				isCredential := originKV.IsCredential
				origin[i] = inputKV
				origin[i].IsCredential = isCredential
			}
		}
	}
	return origin
}
