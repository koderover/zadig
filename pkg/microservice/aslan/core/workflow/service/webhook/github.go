/*
Copyright 2021 The KodeRover Authors.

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

package webhook

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/google/go-github/v35/github"
	"github.com/hashicorp/go-multierror"
	"go.uber.org/zap"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/reviewfeedback"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/template"
	templateservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/templatestore/service"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/client/systemconfig"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	githubtool "github.com/koderover/zadig/v2/pkg/tool/git/github"
	"github.com/koderover/zadig/v2/pkg/types"
	"github.com/koderover/zadig/v2/pkg/util"
)

const (
	signatureHeader  = "X-Hub-Signature"
	payloadFormParam = "payload"
)

func validateSecret(payload, secretKey []byte, r *http.Request) error {
	sig := r.Header.Get(signatureHeader)
	if len(secretKey) > 0 {
		return github.ValidateSignature(sig, payload, secretKey)
	}

	return nil
}

func prEventToPipelineTasks(event *github.PullRequestEvent, requestID string, log *zap.SugaredLogger) ([]*commonmodels.TaskArgs, error) {
	tasks := make([]*commonmodels.TaskArgs, 0)

	var (
		owner         = *event.Repo.Owner.Login
		repo          = *event.Repo.Name
		prNum         = *event.PullRequest.Number
		branch        = *event.PullRequest.Base.Ref
		commitID      = *event.PullRequest.Head.SHA
		commitMessage = *event.PullRequest.Title
	)

	address, err := util.GetAddress(event.Repo.GetHTMLURL())
	if err != nil {
		log.Errorf("GetAddress failed, url: %s, err: %s", event.Repo.GetURL(), err)
		return nil, err
	}
	ch, err := systemconfig.GetCodeHostInfo(
		&systemconfig.Option{CodeHostType: systemconfig.GitHubProvider, Address: address, Namespace: owner})
	if err != nil {
		log.Errorf("GetCodeHostInfo failed, err: %v", err)
		return nil, err
	}
	gc := githubtool.NewClient(&githubtool.Config{AccessToken: ch.AccessToken, Proxy: config.ProxyHTTPSAddr()})
	commitFiles, _ := gc.ListFiles(context.Background(), owner, repo, prNum, &githubtool.ListOptions{PerPage: 100})

	var files []string
	for _, cf := range commitFiles {
		files = append(files, *cf.Filename)
	}

	pipelineNames := listPipelinesByHook("pull_request", repo, branch, files, log)
	if len(pipelineNames) == 0 {
		log.Infof("no pipeline found by event %s %d", "pr", event.PullRequest.ID)
		return tasks, nil
	}

	eventRepo := &types.Repository{
		RepoOwner:     owner,
		RepoNamespace: owner,
		RepoName:      repo,
		Branch:        branch,
		PR:            prNum,
		CommitID:      commitID,
		CommitMessage: commitMessage,
		IsPrimary:     true,
	}

	for _, pName := range pipelineNames {

		ptargs := &commonmodels.TaskArgs{
			PipelineName: pName,
			TaskCreator:  setting.WebhookTaskCreator,
			ReqID:        requestID,
			HookPayload: &commonmodels.HookPayload{
				Owner:  owner,
				Repo:   repo,
				Ref:    commitID,
				IsPr:   true,
				Branch: branch,
			},
			Builds: []*types.Repository{eventRepo},
			Test: commonmodels.TestArgs{
				Builds: []*types.Repository{eventRepo},
			},
			CodeHostID: ch.ID,
		}
		tasks = append(tasks, ptargs)
	}

	return tasks, nil
}

// listPipelinesByHook 根据 repo,branch,event, folder来查找对应的pipelines
func listPipelinesByHook(event, repo, branch string, files []string, log *zap.SugaredLogger) []string {
	names := []string{}

	// 去掉重复的pipeline
	piplines := make(map[string]bool)
	pHookMap := buildPipelineSearchMap(log)
	key := fmt.Sprintf("%s:%s:%s", repo, branch, event)

	if _, ok := pHookMap[key]; ok {
		for _, ph := range pHookMap[key] {
			found := false
			for _, file := range files {
				if ContainsFile(&ph.GitHook, file) {
					found = true
					break
				}
			}
			if found {
				piplines[ph.PipelineName] = true
			}
		}
	}

	for key := range piplines {
		names = append(names, key)
	}

	return names
}

type PipelineHook struct {
	PipelineName string
	GitHook      commonmodels.GitHook
}

func buildPipelineSearchMap(log *zap.SugaredLogger) map[string][]PipelineHook {
	searchMap := make(map[string][]PipelineHook)

	list, err := commonrepo.NewPipelineColl().List(&commonrepo.PipelineListOption{})
	if err != nil {
		log.Errorf("PipelineV2.List error: %v", err)
		return searchMap
	}

	for _, p := range list {
		if p.Hook == nil || !p.Hook.Enabled {
			continue
		}

		// 查找激活的 webhook
		for _, hook := range p.Hook.GitHooks {
			for _, event := range hook.Events {
				key := fmt.Sprintf("%s:%s:%s", hook.Repo, hook.Branch, event)
				value := PipelineHook{
					PipelineName: p.Name,
					GitHook:      hook,
				}

				searchMap[key] = append(searchMap[key], value)
			}
		}
	}

	return searchMap
}

func pushEventToPipelineTasks(event *github.PushEvent, requestID string, log *zap.SugaredLogger) ([]*commonmodels.TaskArgs, error) {
	tasks := make([]*commonmodels.TaskArgs, 0)

	var (
		owner         = *event.Repo.Owner.Name
		repo          = *event.Repo.Name
		branch        = pushEventBranch(event)
		ref           = *event.Ref
		commitID      = *event.HeadCommit.ID
		commitMessage = *event.HeadCommit.Message
	)

	address, err := util.GetAddress(event.Repo.GetURL())
	if err != nil {
		log.Errorf("GetAddress failed, url: %s, err: %s", event.Repo.GetURL(), err)
		return nil, err
	}
	ch, err := systemconfig.GetCodeHostInfo(
		&systemconfig.Option{CodeHostType: systemconfig.GitHubProvider, Address: address, Namespace: owner})
	if err != nil {
		log.Errorf("GetCodeHostInfo failed, err: %v", err)
		return nil, err
	}

	pipelineNames := listPipelinesByHook("push", repo, branch, pushEventCommitsFiles(event), log)
	if len(pipelineNames) == 0 {
		log.Infof("no pipeline found by event %s %d", "push", event.PushID)
		return tasks, nil
	}

	eventRepo := &types.Repository{
		RepoOwner:     owner,
		RepoNamespace: owner,
		RepoName:      repo,
		Branch:        branch,
		CommitID:      commitID,
		CommitMessage: commitMessage,
		IsPrimary:     true,
	}

	for _, pName := range pipelineNames {
		ptargs := &commonmodels.TaskArgs{
			PipelineName: pName,
			TaskCreator:  setting.WebhookTaskCreator,
			ReqID:        requestID,
			HookPayload: &commonmodels.HookPayload{
				Owner:  owner,
				Repo:   repo,
				Branch: branch,
				Ref:    ref,
				IsPr:   false,
			},
			Builds: []*types.Repository{eventRepo},
			Test: commonmodels.TestArgs{
				Builds: []*types.Repository{eventRepo},
			},
			CodeHostID: ch.ID,
		}
		tasks = append(tasks, ptargs)
	}

	return tasks, nil
}

func pushEventBranch(e *github.PushEvent) string {
	list := strings.Split(*e.Ref, "/")
	if len(list) != 3 {
		return "unknown"
	}
	return list[2]
}

func pushEventCommitsFiles(e *github.PushEvent) []string {
	var files []string
	for _, commit := range e.Commits {
		files = append(files, commit.Added...)
		files = append(files, commit.Removed...)
		files = append(files, commit.Modified...)
	}
	return files
}

func ProcessGithubWebHook(payload []byte, req *http.Request, requestID string, log *zap.SugaredLogger) error {
	// forwardedProto := req.Header.Get("X-Forwarded-Proto")
	// forwardedHost := req.Header.Get("X-Forwarded-Host")
	// baseURI := fmt.Sprintf("%s://%s", forwardedProto, forwardedHost)

	hookType := github.WebHookType(req)
	if hookType == "integration_installation" || hookType == "installation" || hookType == "ping" {
		return nil
	}

	err := validateSecret(payload, []byte(util.GetGitHookSecret()), req)
	if err != nil {
		return err
	}

	event, err := github.ParseWebHook(github.WebHookType(req), payload)
	if err != nil {
		return err
	}

	deliveryID := github.DeliveryID(req)
	log.Infof("[Webhook] event: %s delivery id: %s received", hookType, deliveryID)

	switch et := event.(type) {
	case *github.PullRequestEvent:
		if *et.Action != "opened" && *et.Action != "synchronize" {
			return nil
		}
	case *github.PushEvent:
		if isGithubBranchDeletionPushEvent(et) {
			log.Infof("github webhook ignoring branch deletion push event: repo=%s ref=%s after=%s",
				et.GetRepo().GetFullName(), et.GetRef(), et.GetAfter())
			return nil
		}
		// sync service template
		if err = updateServiceTemplateByGithubPush(et, log); err != nil {
			log.Errorf("updateServiceTemplateByGithubPush failed, error:%v", err)
		}

		// sync yaml template
		if err = updateYamlTemplateByGithubPush(et, log); err != nil {
			log.Errorf("updateYamlTemplateByGithubPush failed, error:%v", err)
		}

		// sync service template helm values
		if err = updateServiceTemplateHelmValuesByGithubPush(et, log); err != nil {
			log.Errorf("updateServiceTemplateHelmValuesByGithubPush failed, error:%v", err)
		}

		//add webhook user
		if et.Pusher != nil {
			webhookUser := &commonmodels.WebHookUser{
				Domain:    req.Header.Get("X-Forwarded-Host"),
				UserName:  et.Pusher.GetName(),
				Email:     et.Pusher.GetEmail(),
				Source:    setting.SourceFromGithub,
				CreatedAt: time.Now().Unix(),
			}
			commonrepo.NewWebHookUserColl().Upsert(webhookUser)
		}
	case *github.CreateEvent:
	}
	return nil
}

func ProcessGithubWebHookForTest(payload []byte, req *http.Request, requestID string, log *zap.SugaredLogger) error {
	hookType := github.WebHookType(req)
	if hookType == "integration_installation" || hookType == "installation" || hookType == "ping" {
		return nil
	}

	err := validateSecret(payload, []byte(util.GetGitHookSecret()), req)
	if err != nil {
		return err
	}

	event, err := github.ParseWebHook(github.WebHookType(req), payload)
	if err != nil {
		return err
	}

	switch et := event.(type) {
	case *github.PullRequestEvent:
		if !shouldTriggerByGithubPullRequestEvent(et) {
			return nil
		}
		if err = TriggerTestByGithubEvent(et, string(payload), requestID, log); err != nil {
			log.Errorf("TriggerTestByGithubEvent error: %s", err)
			return e.ErrGithubWebHook.AddErr(err)
		}
	case *github.PushEvent:
		if isGithubBranchDeletionPushEvent(et) {
			log.Infof("github test webhook ignoring branch deletion push event: repo=%s ref=%s", et.GetRepo().GetFullName(), et.GetRef())
			return nil
		}
		if err = TriggerTestByGithubEvent(et, string(payload), requestID, log); err != nil {
			log.Errorf("TriggerTestByGithubEvent error: %s", err)
			return e.ErrGithubWebHook.AddErr(err)
		}
	case *github.CreateEvent:
		if err = TriggerTestByGithubEvent(et, string(payload), requestID, log); err != nil {
			log.Errorf("TriggerTestByGithubEvent error: %s", err)
			return e.ErrGithubWebHook.AddErr(err)
		}
	default:
		log.Warn("Unsupported event type")
		return nil
	}
	return nil
}

func ProcessGithubWebhookForScanning(payload []byte, req *http.Request, requestID string, log *zap.SugaredLogger) error {
	hookType := github.WebHookType(req)
	if hookType == "integration_installation" || hookType == "installation" || hookType == "ping" {
		return nil
	}

	err := validateSecret(payload, []byte(util.GetGitHookSecret()), req)
	if err != nil {
		return err
	}

	event, err := github.ParseWebHook(github.WebHookType(req), payload)
	if err != nil {
		log.Errorf("Failed to parse webhook, err: %s", err)
		return err
	}

	deliveryID := github.DeliveryID(req)

	log.Infof("[Webhook] event: %s delivery id: %s received for scanning trigger", hookType, deliveryID)

	switch et := event.(type) {
	case *github.PullRequestEvent:
		if !shouldTriggerByGithubPullRequestEvent(et) {
			return nil
		}
		if err = TriggerScanningByGithubEvent(et, string(payload), requestID, log); err != nil {
			log.Errorf("TriggerScanningByGithubEvent error: %s", err)
			return e.ErrGithubWebHook.AddErr(err)
		}
	case *github.PushEvent:
		if isGithubBranchDeletionPushEvent(et) {
			log.Infof("github scanning webhook ignoring branch deletion push event: repo=%s ref=%s", et.GetRepo().GetFullName(), et.GetRef())
			return nil
		}
		if err = TriggerScanningByGithubEvent(et, string(payload), requestID, log); err != nil {
			log.Errorf("TriggerScanningByGithubEvent error: %s", err)
			return e.ErrGithubWebHook.AddErr(err)
		}
	case *github.CreateEvent:
		if err = TriggerScanningByGithubEvent(et, string(payload), requestID, log); err != nil {
			log.Errorf("TriggerScanningByGithubEvent error: %s", err)
			return e.ErrGithubWebHook.AddErr(err)
		}
	default:
		log.Warn("Unsupported event type")
		return nil
	}
	return nil
}

func ProcessGithubWebHookForWorkflowV4(payload []byte, req *http.Request, requestID string, log *zap.SugaredLogger) error {
	forwardedProto := req.Header.Get("X-Forwarded-Proto")
	forwardedHost := req.Header.Get("X-Forwarded-Host")
	baseURI := fmt.Sprintf("%s://%s", forwardedProto, forwardedHost)

	hookType := github.WebHookType(req)
	if hookType == "integration_installation" || hookType == "installation" || hookType == "ping" {
		return nil
	}

	err := validateSecret(payload, []byte(util.GetGitHookSecret()), req)
	if err != nil {
		return err
	}

	event, err := github.ParseWebHook(github.WebHookType(req), payload)
	if err != nil {
		return err
	}

	deliveryID := github.DeliveryID(req)
	log.Infof("[Webhook] event: %s delivery id: %s received", hookType, deliveryID)

	switch et := event.(type) {
	case *github.PullRequestEvent:
		if !shouldTriggerByGithubPullRequestEvent(et) {
			return nil
		}
		err = TriggerWorkflowV4ByGithubEvent(et, string(payload), baseURI, deliveryID, requestID, log)
		if err != nil {
			log.Errorf("prEventToPipelineTasks error: %v", err)
			return e.ErrGithubWebHook.AddErr(err)
		}
	case *github.PushEvent:
		if isGithubBranchDeletionPushEvent(et) {
			log.Infof("github workflowv4 webhook ignoring branch deletion push event: repo=%s ref=%s", et.GetRepo().GetFullName(), et.GetRef())
			return nil
		}
		err = TriggerWorkflowV4ByGithubEvent(et, string(payload), baseURI, deliveryID, requestID, log)
		if err != nil {
			log.Infof("pushEventToPipelineTasks error: %v", err)
			return e.ErrGithubWebHook.AddErr(err)
		}
	case *github.CreateEvent:
		err = TriggerWorkflowV4ByGithubEvent(et, string(payload), baseURI, deliveryID, requestID, log)
		if err != nil {
			log.Errorf("tagEventToPipelineTasks error: %s", err)
			return e.ErrGithubWebHook.AddErr(err)
		}
	}
	return nil
}

func shouldTriggerByGithubPullRequestEvent(event *github.PullRequestEvent) bool {
	if event == nil {
		return false
	}

	switch event.GetAction() {
	case "opened", "synchronize":
		return true
	default:
		return false
	}
}

const (
	EventTypePR   = "pr"
	EventTypePush = "push"
	EventTypeTag  = "tag"
)

type AutoCancelOpt struct {
	Type           string
	MergeRequestID string
	Ref            string
	CommitID       string
	TaskType       config.PipelineType
	MainRepo       *commonmodels.MainHookRepo
	WorkflowArgs   *commonmodels.WorkflowTaskArgs
	TestArgs       *commonmodels.TestTaskArgs
	IsYaml         bool
	AutoCancel     bool
	YamlHookPath   string
	WorkflowName   string
}

func isGithubBranchDeletionPushEvent(ev *github.PushEvent) bool {
	if ev == nil {
		return false
	}
	after := ev.GetAfter()
	return ev.GetDeleted() || (after != "" && strings.Trim(after, "0") == "")
}

func updateServiceTemplateByGithubPush(pushEvent *github.PushEvent, log *zap.SugaredLogger) error {
	if isGithubBranchDeletionPushEvent(pushEvent) {
		return nil
	}
	changeFiles := make([]string, 0)
	for _, commit := range pushEvent.Commits {
		changeFiles = append(changeFiles, commit.Added...)
		changeFiles = append(changeFiles, commit.Removed...)
		changeFiles = append(changeFiles, commit.Modified...)
	}
	if len(changeFiles) == 0 {
		return nil
	}

	latestCommitID := pushEvent.GetAfter()
	latestCommitMessage := ""
	for _, commit := range pushEvent.Commits {
		if commit.GetID() == latestCommitID {
			latestCommitMessage = commit.GetMessage()
			break
		}
	}

	_, repoName := splitNamespace(pushEvent.GetRepo().GetFullName())
	svcTmplsMap := map[bool][]*commonmodels.Service{}
	serviceTmpls, err := getGithubTestingServiceTemplatesByRepo(repoName)
	if err != nil {
		log.Errorf("Failed to get github testing service templates, error: %v", err)
		return err
	}
	svcTmplsMap[false] = serviceTmpls
	productionServiceTmpls, err := getGithubProductionServiceTemplatesByRepo(repoName)
	if err != nil {
		log.Errorf("Failed to get github proudction service templates, error: %v", err)
		return err
	}
	svcTmplsMap[true] = productionServiceTmpls

	errs := &multierror.Error{}
	for production, serviceTmpls := range svcTmplsMap {
		for _, service := range serviceTmpls {
			if service.GetRepoNamespace()+"/"+service.RepoName != pushEvent.GetRepo().GetFullName() {
				continue
			}

			if !checkBranchMatch(service, production, pushEvent.GetRef(), log) {
				continue
			}

			path, err := getServiceSrcPath(service)
			if err != nil {
				errs = multierror.Append(errs, err)
			}
			// 判断PushEvent的Diffs中是否包含该服务模板的src_path
			affected := false
			for _, changeFile := range changeFiles {
				if subElem(path, changeFile) {
					affected = true
					break
				}
			}
			if affected {
				log.Infof("Started to sync service template %s from github %s, production %v", service.ServiceName, service.SrcPath, production)
				//TODO: 异步处理
				service.CreateBy = "system"
				service.Production = production
				err := SyncServiceTemplateFromGithub(service, latestCommitID, latestCommitMessage, log)
				if err != nil {
					log.Errorf("SyncServiceTemplateFromGithub failed, error: %v", err)
					errs = multierror.Append(errs, err)
				}
			} else {
				log.Infof("Service template %s from github %s is not affected, no sync, production %v", service.ServiceName, service.SrcPath, production)
			}
		}
	}

	return errs.ErrorOrNil()
}

func updateServiceTemplateHelmValuesByGithubPush(pushEvent *github.PushEvent, log *zap.SugaredLogger) error {
	if isGithubBranchDeletionPushEvent(pushEvent) {
		return nil
	}
	changeFiles := make([]string, 0)
	for _, commit := range pushEvent.Commits {
		changeFiles = append(changeFiles, commit.Added...)
		changeFiles = append(changeFiles, commit.Removed...)
		changeFiles = append(changeFiles, commit.Modified...)
	}
	if len(changeFiles) == 0 {
		return nil
	}

	latestCommitID := pushEvent.GetAfter()
	latestCommitMessage := ""
	for _, commit := range pushEvent.Commits {
		if commit.GetID() == latestCommitID {
			latestCommitMessage = commit.GetMessage()
			break
		}
	}

	svcTmplsMap := map[bool][]*commonmodels.Service{}
	serviceTmpls, err := GetHelmChartTemplateServiceTemplates()
	if err != nil {
		log.Errorf("Failed to get github testing service templates, error: %v", err)
		return err
	}
	svcTmplsMap[false] = serviceTmpls
	productionServiceTmpls, err := GetHelmChartTemplateProductionServiceTemplates()
	if err != nil {
		log.Errorf("Failed to get github proudction service templates, error: %v", err)
		return err
	}
	svcTmplsMap[true] = productionServiceTmpls

	errs := &multierror.Error{}
	for production, serviceTmpls := range svcTmplsMap {
		for _, service := range serviceTmpls {
			if service.CreateFrom == nil {
				continue
			}

			createFrom, err := service.GetHelmCreateFrom()
			if err != nil {
				log.Errorf(
					"Failed to get helm create from for service, project: %s, service: %s, production: %v, error: %v",
					service.ProductName, service.ServiceName, production, err,
				)
				continue
			}

			if createFrom.YamlData == nil || createFrom.YamlData.SourceDetail == nil {
				continue
			}

			sourceRepo, err := createFrom.GetSourceDetail()
			if err != nil {
				log.Errorf(
					"Failed to get source detail for helm chart template service, project: %s, service: %s, template: %s, production: %v, error: %v",
					service.ProductName, service.ServiceName, createFrom.TemplateName, production, err,
				)
				continue
			}

			if sourceRepo.GitRepoConfig == nil {
				continue
			}

			if sourceRepo.GitRepoConfig.GetNamespace()+"/"+sourceRepo.GitRepoConfig.Repo != pushEvent.GetRepo().GetFullName() {
				continue
			}

			if !checkBranchMatch(service, production, pushEvent.GetRef(), log) {
				continue
			}

			// 判断PushEvent的Diffs中是否包含该服务模板的src_path
			affected := false
			path := sourceRepo.LoadPath
			for _, changeFile := range changeFiles {
				if subElem(path, changeFile) {
					affected = true
					break
				}
			}
			if affected {
				log.Infof("Started to sync service template %s's helm values from github %s, production %v", service.ServiceName, sourceRepo.LoadPath, production)
				//TODO: 异步处理
				service.CreateBy = "system"
				service.Production = production
				err := SyncServiceTemplateHelmValuesFromGithub(service, latestCommitID, latestCommitMessage, log)
				if err != nil {
					log.Errorf("SyncServiceTemplateHelmValuesFromGithub failed, error: %v", err)
					errs = multierror.Append(errs, err)
				}
			} else {
				log.Infof("Service template %s's helm values from github %s is not affected, no sync, production %v", service.ServiceName, sourceRepo.LoadPath, production)
			}
		}
	}

	return errs.ErrorOrNil()
}

func GetGithubTestingServiceTemplates() ([]*commonmodels.Service, error) {
	return getGithubTestingServiceTemplatesByRepo("")
}

func getGithubTestingServiceTemplatesByRepo(repoName string) ([]*commonmodels.Service, error) {
	opt := &commonrepo.ServiceListOption{
		Source:   setting.SourceFromGithub,
		RepoName: repoName,
	}
	return commonrepo.NewServiceColl().ListMaxRevisions(opt)
}

func GetGithubProductionServiceTemplates() ([]*commonmodels.Service, error) {
	return getGithubProductionServiceTemplatesByRepo("")
}

func getGithubProductionServiceTemplatesByRepo(repoName string) ([]*commonmodels.Service, error) {
	opt := &commonrepo.ServiceListOption{
		Source:   setting.SourceFromGithub,
		RepoName: repoName,
	}
	return commonrepo.NewProductionServiceColl().ListMaxRevisions(opt)
}

// GetOwnerRepoBranchPath 获取gitlab路径中的owner、repo、branch和path
// return address, owner, repo, branch, path, pathType
// Note this function needs be optimized badly!
func GetOwnerRepoBranchPath(URL string) (string, string, string, string, string, string, error) {
	if !strings.Contains(URL, "https") && !strings.Contains(URL, "http") {
		return "", "", "", "", "", "", fmt.Errorf("url is illegal")
	}
	//适配公网的gitlab
	if strings.Contains(URL, "-") {
		URL = strings.Replace(URL, "-/", "", -1)
	}

	pathType := "tree"
	if strings.Contains(URL, "blob") {
		pathType = "blob"
	}

	urlPathArray := strings.Split(URL, "/")
	if len(urlPathArray) < 8 {
		return "", "", "", "", "", "", fmt.Errorf("url is illegal")
	}

	address, err := GetAddress(URL)
	if err != nil {
		return "", "", "", "", "", "", err
	}
	// 如果是非根文件夹或文件
	if strings.Contains(URL, "tree") || strings.Contains(URL, "blob") {
		pathIndex := strings.Index(URL, urlPathArray[6]) + len(urlPathArray[6]) + 1
		return address, urlPathArray[3], urlPathArray[4], urlPathArray[6], URL[pathIndex:], pathType, nil
	}
	return address, urlPathArray[3], urlPathArray[4], "", "", pathType, nil
}

func GetAddress(URL string) (string, error) {
	if !strings.Contains(URL, "https") && !strings.Contains(URL, "http") {
		return "", fmt.Errorf("url is illegal")
	}
	uri, err := url.Parse(URL)
	if err != nil {
		return "", fmt.Errorf("url prase failed")
	}
	return fmt.Sprintf("%s://%s", uri.Scheme, uri.Host), nil
}

// SyncServiceTemplateFromGithub Force to sync Service Template to latest commit and content,
// Notes: if remains the same, quit sync; if updates, revision +1
func SyncServiceTemplateFromGithub(service *commonmodels.Service, latestCommitID, latestCommitMessage string, log *zap.SugaredLogger) error {
	// 判断一下Source字段，如果Source字段不是github，直接返回
	if service.Source != setting.SourceFromGithub {
		log.Error("Service template is not from github")
		return errors.New("service template is not from github")
	}
	// 获取当前Commit的SHA
	var before string
	if service.Commit != nil {
		before = service.Commit.SHA
	}

	// 更新commit信息
	service.Commit = &commonmodels.Commit{
		SHA:     latestCommitID,
		Message: latestCommitMessage,
	}

	if before == latestCommitID {
		log.Infof("Before and after SHA: %s remains the same, no need to sync, source:%s", before, service.Source)
		// 无需更新
		return nil
	}
	// 在Ensure过程中会检查source，如果source为github，则同步github内容到service中
	if err := fillServiceTmpl(setting.WebhookTaskCreator, service, log); err != nil {
		log.Errorf("ensure github serviceTmpl failed, error: %+v", err)
		return e.ErrValidateTemplate.AddDesc(err.Error())
	}

	log.Infof("End of sync service template %s from github path %s", service.ServiceName, service.SrcPath)
	return nil
}

func SyncServiceTemplateHelmValuesFromGithub(service *commonmodels.Service, latestCommitID, latestCommitMessage string, log *zap.SugaredLogger) error {
	sourceFrom, err := service.GetHelmValuesSourceRepo()
	if err != nil {
		return fmt.Errorf("service %s's helm values create_from is invalid", service.ServiceName)
	}
	err = checkCodeHostIsGithub(sourceFrom.GitRepoConfig.CodehostID)
	if err != nil {
		return err
	}

	// 获取当前Commit的SHA
	var before string
	if service.Commit != nil {
		before = service.Commit.SHA
	}

	// 更新commit信息
	service.Commit = &commonmodels.Commit{
		SHA:     latestCommitID,
		Message: latestCommitMessage,
	}

	if before == latestCommitID {
		log.Infof("Before and after SHA: %s remains the same, no need to sync, source:%s", before, service.Source)
		// 无需更新
		return nil
	}
	// 在Ensure过程中会检查source，如果source为github，则同步github内容到service中
	if err := fillServiceTmplValues(setting.WebhookTaskCreator, service, log); err != nil {
		log.Errorf("ensure github serviceTmpl failed, error: %+v", err)
		return e.ErrValidateTemplate.AddDesc(err.Error())
	}

	log.Infof("End of sync service template %s's helm values from github path %s", service.ServiceName, sourceFrom.LoadPath)
	return nil
}

func updateYamlTemplateByGithubPush(pushEvent *github.PushEvent, log *zap.SugaredLogger) error {

	changeFiles := make([]string, 0)
	for _, commit := range pushEvent.Commits {
		changeFiles = append(changeFiles, commit.Added...)
		changeFiles = append(changeFiles, commit.Removed...)
		changeFiles = append(changeFiles, commit.Modified...)
	}

	latestCommitID := *pushEvent.After
	latestCommitMessage := ""
	for _, commit := range pushEvent.Commits {
		if *commit.ID == latestCommitID {
			latestCommitMessage = *commit.Message
			break
		}
	}

	templates, err := commonrepo.NewYamlTemplateColl().ListBySource(setting.SourceFromGithub)
	if err != nil {
		log.Errorf("Failed to get github yaml templates, error: %v", err)
		return fmt.Errorf("failed to get github yaml templates: %w", err)
	}

	errs := &multierror.Error{}
	for _, tmpl := range templates {

		namespace := tmpl.Namespace
		if namespace == "" {
			namespace = tmpl.RepoOwner
		}

		// 判断 PushEvent 的 Repo 和 Branch 是否匹配该 yaml 模板
		if namespace+"/"+tmpl.RepoName != pushEvent.GetRepo().GetFullName() {
			continue
		}
		if strings.TrimPrefix(pushEvent.GetRef(), "refs/heads/") != tmpl.BranchName {
			continue
		}

		affected := false
		for _, changeFile := range changeFiles {
			if subElem(tmpl.Path, changeFile) {
				affected = true
				break
			}
		}
		if affected {
			log.Infof("Started to sync yaml template %s from github %s", tmpl.Name, tmpl.Path)
			if err := SyncYamlTemplateFromGithub(tmpl, latestCommitID, latestCommitMessage, log); err != nil {
				log.Errorf("SyncYamlTemplateFromGithub failed, error: %v", err)
				errs = multierror.Append(errs, err)
			}
		} else {
			log.Infof("Yaml template %s from github %s is not affected, no sync", tmpl.Name, tmpl.Path)
		}
	}

	return errs.ErrorOrNil()
}

func SyncYamlTemplateFromGithub(tmpl *commonmodels.YamlTemplate, latestCommitID, latestCommitMessage string, log *zap.SugaredLogger) error {
	if tmpl.Source != setting.SourceFromGithub {
		log.Error("YAML template is not from github")
		return errors.New("yaml template is not from github")
	}

	var before string
	if tmpl.Commit != nil {
		before = tmpl.Commit.SHA
	}

	tmpl.Commit = &commonmodels.Commit{
		SHA:     latestCommitID,
		Message: latestCommitMessage,
	}

	if before == latestCommitID {
		log.Infof("Before and after SHA: %s remains the same, no need to sync, source:%s", before, tmpl.Source)
		return nil
	}

	ch, err := systemconfig.New().GetCodeHost(tmpl.CodeHostID)
	if err != nil {
		log.Errorf("failed to get codehost %d, err: %s", tmpl.CodeHostID, err)
		return err
	}

	namespace := tmpl.Namespace
	if namespace == "" {
		namespace = tmpl.RepoOwner
	}

	gc := githubtool.NewClient(&githubtool.Config{AccessToken: ch.AccessToken, Proxy: config.ProxyHTTPSAddr()})
	fileContent, directoryContent, err := gc.GetContents(context.TODO(), namespace, tmpl.RepoName, tmpl.Path, &github.RepositoryContentGetOptions{Ref: tmpl.BranchName})
	if err != nil {
		return err
	}

	content := ""
	if fileContent != nil {
		content, err = fileContent.GetContent()
		if err != nil {
			return err
		}
	} else {
		files := make([]string, 0)
		for _, f := range directoryContent {
			if f.GetType() != "file" {
				continue
			}
			fileName := strings.ToLower(f.GetPath())
			if !strings.HasSuffix(fileName, ".yaml") && !strings.HasSuffix(fileName, ".yml") {
				continue
			}

			file, err := syncSingleFileFromGithub(namespace, tmpl.RepoName, tmpl.BranchName, f.GetPath(), ch.AccessToken)
			if err != nil {
				log.Errorf("syncSingleFileFromGithub failed, path: %s, err: %v", f.GetPath(), err)
				continue
			}
			files = append(files, file)
		}
		if len(files) == 0 {
			return fmt.Errorf("no yaml file is found under directory %s", tmpl.Path)
		}
		content = util.JoinYamls(files)
	}

	if err := templateservice.UpdateYamlTemplate(tmpl.ID.Hex(), &template.YamlTemplate{
		Name:        tmpl.Name,
		Content:     content,
		Source:      tmpl.Source,
		CodehostID:  tmpl.CodeHostID,
		RepoOwner:   tmpl.RepoOwner,
		Namespace:   tmpl.Namespace,
		RepoName:    tmpl.RepoName,
		Path:        tmpl.Path,
		BranchName:  tmpl.BranchName,
		RemoteName:  tmpl.RemoteName,
		LoadFromDir: tmpl.LoadFromDir,
		Commit:      tmpl.Commit,
	}, log); err != nil {
		log.Errorf("update yaml template error: %s", err)
		return err
	}

	log.Infof("End of sync yaml template %s from github path %s", tmpl.Name, tmpl.Path)
	return nil
}

// ProcessGithubFeedbackHook handles lifecycle events independently of workflow trigger filters.
func ProcessGithubFeedbackHook(payload []byte, req *http.Request, logger *zap.SugaredLogger) error {
	if github.WebHookType(req) == "pull_request_review_thread" {
		if err := validateSecret(payload, []byte(util.GetGitHookSecret()), req); err != nil {
			return err
		}
		return processGitHubReviewThread(payload, req, logger)
	}
	if github.WebHookType(req) != "pull_request" {
		return nil
	}
	if err := validateSecret(payload, []byte(util.GetGitHookSecret()), req); err != nil {
		return err
	}
	parsed, err := github.ParseWebHook("pull_request", payload)
	if err != nil {
		return err
	}
	event, ok := parsed.(*github.PullRequestEvent)
	if !ok {
		return nil
	}
	if event.GetAction() != "closed" && event.GetAction() != "reopened" {
		return nil
	}
	repository := event.GetRepo()
	return reviewfeedback.SchedulePR(req.Context(), setting.SourceFromGithub, reviewfeedback.Host(repository.GetHTMLURL()), repository.GetOwner().GetLogin(), repository.GetName(), event.GetNumber(), event.GetAction())
}
