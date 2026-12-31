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

package webhook

import (
	"errors"
	"fmt"
	giteesvc "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/gitee"
	"io/ioutil"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/go-multierror"
	"github.com/otiai10/copy"
	"go.uber.org/zap"

	microserviceConfig "github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	commonservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/command"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/repository"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/template"
	commonutil "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/util"
	environmentservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/environment/service"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/service/service"
	templateservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/templatestore/service"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/client/systemconfig"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/tool/gitee"
	"github.com/koderover/zadig/v2/pkg/util"
)

func ProcessGiteeHook(payload []byte, req *http.Request, requestID string, log *zap.SugaredLogger) (resultErr error) {
	id, err := privateHostID(req.URL.RawQuery)
	defer func() {
		if resultErr != nil {
			log.Errorw("failed to process Gitee webhook",
				"codehostID", id, "gitee_event", gitee.HookEventType(req),
				"token_present", req.Header.Get("X-Gitee-Token") != "", "error", resultErr)
		}
	}()
	if err != nil {
		return err
	}
	if id > 0 {
		return processPrivateGitee(id, payload, req, requestID, log)
	}
	token := req.Header.Get("X-Gitee-Token")
	secret := util.GetGitHookSecret()

	if secret != "" && token != secret {
		return errors.New("token is illegal")
	}

	eventType := gitee.HookEventType(req)
	event, err := gitee.ParseHook(eventType, payload)
	if err != nil {
		return err
	}

	baseURI, err := commonservice.GetSystemServerURL()
	if err != nil {
		return fmt.Errorf("failed to get system server URL: %w", err)
	}

	var errorList = &multierror.Error{}
	var wg sync.WaitGroup

	switch event := event.(type) {
	case *gitee.PushEvent:
		if event.Deleted || (event.After != "" && strings.Trim(event.After, "0") == "") {
			log.Infof("gitee webhook ignoring branch deletion push event: repo=%s ref=%s after=%s",
				event.Repository.PathWithNamespace, event.Ref, event.After)
			return nil
		}
		//add webhook user
		if len(event.Commits) > 0 {
			webhookUser := &commonmodels.WebHookUser{
				Domain:    req.Header.Get("X-Forwarded-Host"),
				UserName:  event.Commits[0].Author.Name,
				Email:     event.Commits[0].Author.Email,
				Source:    setting.SourceFromGitee,
				CreatedAt: time.Now().Unix(),
			}
			commonrepo.NewWebHookUserColl().Upsert(webhookUser)
		}

		// FIXME: this func maybe panic if any errors occurred, just like gitee token expired
		if err := updateServiceTemplateByGiteeEvent(event, 0, log); err != nil {
			errorList = multierror.Append(errorList, err)
		}
		if err := updateYamlTemplateByGiteePush(event, 0, log); err != nil {
			errorList = multierror.Append(errorList, err)
		}
		// build webhook
		//wg.Add(1)
		//go func() {
		//	defer wg.Done()
		//	if err = TriggerWorkflowByGiteeEvent(event, baseURI, requestID, log); err != nil {
		//		errorList = multierror.Append(errorList, err)
		//	}
		//}()

		//test webhook
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err = TriggerTestByGiteeEvent(event, string(payload), baseURI, requestID, log, nil); err != nil {
				errorList = multierror.Append(errorList, err)
			}
		}()

		//workflowv4 webhook
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err = TriggerWorkflowV4ByGiteeEvent(event, string(payload), baseURI, requestID, log, nil); err != nil {
				errorList = multierror.Append(errorList, err)
			}
		}()
	case *gitee.PullRequestEvent:
		if event.Action != "open" && event.Action != "update" {
			return fmt.Errorf("action %s is skipped", event.Action)
		}

		if event.Action == "update" && event.ActionDesc == "target_branch_changed" {
			return fmt.Errorf("action %s is skipped", event.Action)
		}

		// build webhook
		//wg.Add(1)
		//go func() {
		//	defer wg.Done()
		//	if err = TriggerWorkflowByGiteeEvent(event, baseURI, requestID, log); err != nil {
		//		errorList = multierror.Append(errorList, err)
		//	}
		//}()

		//test webhook
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err = TriggerTestByGiteeEvent(event, string(payload), baseURI, requestID, log, nil); err != nil {
				errorList = multierror.Append(errorList, err)
			}
		}()
		//workflowv4 webhook
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err = TriggerWorkflowV4ByGiteeEvent(event, string(payload), baseURI, requestID, log, nil); err != nil {
				errorList = multierror.Append(errorList, err)
			}
		}()
	case *gitee.TagPushEvent:
		// build webhook
		//wg.Add(1)
		//go func() {
		//	defer wg.Done()
		//	if err = TriggerWorkflowByGiteeEvent(event, baseURI, requestID, log); err != nil {
		//		errorList = multierror.Append(errorList, err)
		//	}
		//}()

		//test webhook
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err = TriggerTestByGiteeEvent(event, string(payload), baseURI, requestID, log, nil); err != nil {
				errorList = multierror.Append(errorList, err)
			}
		}()
		//workflowv4 webhook
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err = TriggerWorkflowV4ByGiteeEvent(event, string(payload), baseURI, requestID, log, nil); err != nil {
				errorList = multierror.Append(errorList, err)
			}
		}()
	}
	wg.Wait()
	return errorList.ErrorOrNil()
}

func buildGiteePayloadVariables(rawPayload string) []*commonmodels.KeyVal {
	variables := commonutil.BuildPayloadVariables(rawPayload)
	filtered := make([]*commonmodels.KeyVal, 0, len(variables))
	for _, variable := range variables {
		if variable.Key == "payload.password" || variable.Key == "payload.sign" {
			continue
		}
		filtered = append(filtered, variable)
	}
	return filtered
}

func updateServiceTemplateByGiteeEvent(push *gitee.PushEvent, hostID int, log *zap.SugaredLogger) error {
	svcTmplsMap := map[bool][]*commonmodels.Service{}
	source := setting.SourceFromGitee
	if hostID > 0 {
		source = setting.SourceFromGiteePrivate
	}
	opt := &commonrepo.ServiceListOption{Source: source}
	serviceTmpls, err := commonrepo.NewServiceColl().ListMaxRevisions(opt)
	if err != nil {
		log.Errorf("failed to get gitee testing service templates, err: %s", err)
		return err
	}
	svcTmplsMap[false] = serviceTmpls
	productionServiceTmpls, err := commonrepo.NewProductionServiceColl().ListMaxRevisions(opt)
	if err != nil {
		log.Errorf("failed to get gitee production service templates, err: %s", err)
		return err
	}
	svcTmplsMap[true] = productionServiceTmpls

	errs := &multierror.Error{}
	for production, serviceTmpls := range svcTmplsMap {
		for _, serviceTmpl := range serviceTmpls {
			if hostID > 0 && (serviceTmpl.CodehostID != hostID || serviceTmpl.GetRepoNamespace()+"/"+serviceTmpl.RepoName != push.Repository.FullName || serviceTmpl.BranchName != getBranchFromRef(push.Ref)) {
				continue
			}
			serviceTmpl.Production = production

			service, err := commonservice.GetServiceTemplate(serviceTmpl.ServiceName, serviceTmpl.Type, serviceTmpl.ProductName, setting.ProductStatusDeleting, serviceTmpl.Revision, production, log)
			if err != nil {
				log.Errorf("failed to get gitee service templates, err:%s", err)
				errs = multierror.Append(errs, err)
				continue
			}
			detail, err := systemconfig.New().GetCodeHost(service.CodehostID)
			if err != nil {
				log.Errorf("failed to get codehost detail err:%s", err)
				errs = multierror.Append(errs, err)
				continue
			}

			if hostID > 0 && service.Type == setting.HelmDeployType {
				if ultimateChartChanged(push, service.LoadPath) {
					service.CreateBy = "system"
					if err := reloadServiceTmplFromGitee(service, log); err != nil {
						errs = multierror.Append(errs, err)
					}
				}
				continue
			}
			if hostID > 0 && service.Type == setting.K8SDeployType {
				if err := syncUltimateYAMLService(detail, service, log); err != nil {
					errs = multierror.Append(errs, err)
				}
				continue
			}
			if hostID == 0 && (time.Now().Unix()-detail.UpdatedAt) >= 86000 {
				token, err := gitee.RefreshAccessToken(detail.Address, detail.RefreshToken)
				if err == nil {
					detail.AccessToken = token.AccessToken
					detail.RefreshToken = token.RefreshToken

					if err = systemconfig.New().UpdateCodeHostToken(detail.ID, detail); err != nil {
						log.Errorf("failed to updateCodeHost err:%s", err)
						errs = multierror.Append(errs, err)
						return errs.ErrorOrNil()
					}
				} else {
					log.Errorf("failed to refresh accessToken, err:%s", err)
					errs = multierror.Append(errs, err)
					return errs.ErrorOrNil()
				}
			}
			err = command.RunGitCheckout(detail, service.RepoOwner, service.GetRepoNamespace(), service.RepoName, service.BranchName, "origin", true)
			if err != nil {
				log.Errorf("failed to run git cmds err:%s", err)
				errs = multierror.Append(errs, err)
				continue
			}

			newBase, err := GetWorkspaceBasePath(command.CheckoutDir(detail.Type, detail.ID, service.GetRepoNamespace(), service.RepoName, service.BranchName) + "-new")
			if err != nil {
				errs = multierror.Append(errs, err)
			}

			oldBase, err := GetWorkspaceBasePath(command.CheckoutDir(detail.Type, detail.ID, service.GetRepoNamespace(), service.RepoName, service.BranchName))
			if err != nil {
				errs = multierror.Append(errs, err)
				err = command.RunGitCmds(detail, service.RepoOwner, service.GetRepoNamespace(), service.RepoName, service.BranchName, "origin")
				if err != nil {
					errs = multierror.Append(errs, err)
				}
			}

			filePath, err := os.Stat(path.Join(newBase, service.LoadPath))
			if err != nil {
				errs = multierror.Append(errs, err)
				continue
			}

			var newYamlContent string
			var oldYamlContent string
			if filePath.IsDir() {
				if newFileContents, err := readAllFileContentUnderDir(path.Join(newBase, service.LoadPath)); err == nil {
					newYamlContent = util.JoinYamls(newFileContents)
				} else {
					errs = multierror.Append(errs, err)
				}

				if oldFileContents, err := readAllFileContentUnderDir(path.Join(oldBase, service.LoadPath)); err == nil {
					oldYamlContent = util.JoinYamls(oldFileContents)
				} else {
					errs = multierror.Append(errs, err)
				}
			} else {
				if contentBytes, err := ioutil.ReadFile(path.Join(newBase, service.LoadPath)); err == nil {
					newYamlContent = string(contentBytes)
				} else {
					errs = multierror.Append(errs, err)
				}

				if contentBytes, err := ioutil.ReadFile(path.Join(oldBase, service.LoadPath)); err == nil {
					oldYamlContent = string(contentBytes)
				} else {
					errs = multierror.Append(errs, err)
				}
			}

			if strings.Compare(newYamlContent, oldYamlContent) != 0 {
				log.Infof("Started to sync service template %s from gitee %s", service.ServiceName, service.LoadPath)
				service.CreateBy = "system"
				service.Yaml = newYamlContent
				if err := SyncServiceTemplateFromGitee(service, log); err != nil {
					errs = multierror.Append(errs, err)
				}
			} else {
				log.Infof("Service template %s from gitee %s is not affected, no sync", service.ServiceName, service.LoadPath)
			}
		}
	}

	return errs.ErrorOrNil()
}

func syncUltimateYAMLService(ch *systemconfig.CodeHost, svc *commonmodels.Service, log *zap.SugaredLogger) error {
	api, err := giteesvc.NewUltimate(ch)
	if err != nil {
		return err
	}
	ns := svc.GetRepoNamespace()
	commit, err := api.GetLatestRepositoryCommit(ns, svc.RepoName, svc.LoadPath, svc.BranchName)
	if err != nil {
		return err
	}
	if svc.Commit != nil && svc.Commit.SHA == commit.SHA {
		return nil
	}
	docs, err := api.GetYAMLContents(ns, svc.RepoName, svc.LoadPath, commit.SHA, svc.LoadFromDir, true)
	if err != nil {
		return err
	}
	if len(docs) == 0 {
		return fmt.Errorf("no YAML found at %s", svc.LoadPath)
	}
	content := util.CombineManifests(docs)
	if content == svc.Yaml {
		return nil
	}
	svc.CreateBy = "system"
	svc.Yaml = content
	svc.Commit = &commonmodels.Commit{SHA: commit.SHA, Message: commit.Message}
	return saveGiteeYAMLService(svc, log)
}

func updateYamlTemplateByGiteePush(pushEvent *gitee.PushEvent, hostID int, log *zap.SugaredLogger) error {
	changeFiles := make([]string, 0)
	for _, commit := range pushEvent.Commits {
		changeFiles = append(changeFiles, commit.Added...)
		changeFiles = append(changeFiles, commit.Removed...)
		changeFiles = append(changeFiles, commit.Modified...)
	}

	templates, _, err := commonrepo.NewYamlTemplateColl().List(0, 0)
	if err != nil {
		return err
	}

	errs := &multierror.Error{}
	for _, tmpl := range templates {
		if tmpl == nil || (hostID > 0 && (tmpl.CodeHostID != hostID || tmpl.Source != setting.SourceFromGiteePrivate)) || (hostID == 0 && tmpl.Source != setting.SourceFromGitee && tmpl.Source != setting.SourceFromGiteeEE) {
			continue
		}
		namespace := tmpl.Namespace
		if namespace == "" {
			namespace = tmpl.RepoOwner
		}
		if namespace+"/"+tmpl.RepoName != pushEvent.Repository.PathWithNamespace {
			continue
		}
		if strings.TrimPrefix(pushEvent.Ref, "refs/heads/") != tmpl.BranchName {
			continue
		}

		affected := len(changeFiles) == 0
		for _, changeFile := range changeFiles {
			if subElem(tmpl.Path, changeFile) {
				affected = true
				break
			}
		}
		if affected {
			log.Infof("Started to sync yaml template %s from gitee path %s", tmpl.Name, tmpl.Path)
			if err := SyncYamlTemplateFromGitee(tmpl, log); err != nil {
				log.Errorf("failed to sync yaml template %s from gitee, error: %v", tmpl.Name, err)
				errs = multierror.Append(errs, err)
			}
		} else {
			log.Infof("Yaml template %s from gitee %s is not affected, no sync", tmpl.Name, tmpl.Path)
		}
	}

	return errs.ErrorOrNil()
}

func SyncYamlTemplateFromGitee(tmpl *commonmodels.YamlTemplate, log *zap.SugaredLogger) error {
	if tmpl.Source != setting.SourceFromGiteePrivate && tmpl.Source != setting.SourceFromGitee && tmpl.Source != setting.SourceFromGiteeEE {
		return fmt.Errorf("yaml template is not from gitee")
	}

	var before string
	if tmpl.Commit != nil {
		before = tmpl.Commit.SHA
	}

	ch, err := systemconfig.New().GetCodeHost(tmpl.CodeHostID)
	if err != nil {
		return err
	}

	namespace := tmpl.Namespace
	if namespace == "" {
		namespace = tmpl.RepoOwner
	}

	branch, err := giteesvc.Branch(ch, namespace, tmpl.RepoName, tmpl.BranchName)
	if err != nil {
		return err
	}

	tmpl.Commit = &commonmodels.Commit{
		SHA:     branch.Commit.Sha,
		Message: branch.Commit.Commit.Message,
	}

	if before == tmpl.Commit.SHA {
		log.Infof("Before and after SHA: %s remains the same, no need to sync, source:%s", before, tmpl.Source)
		return nil
	}

	content, err := giteeTemplateContent(ch, tmpl, namespace)
	if err != nil {
		return err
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
		return err
	}

	log.Infof("End of sync yaml template %s from gitee path %s", tmpl.Name, tmpl.Path)
	return nil
}

func giteeTemplateContent(ch *systemconfig.CodeHost, tmpl *commonmodels.YamlTemplate, namespace string) (string, error) {
	if ch.Type == setting.SourceFromGiteePrivate {
		api, err := giteesvc.NewUltimate(ch)
		if err != nil {
			return "", err
		}
		docs, err := api.GetYAMLContents(namespace, tmpl.RepoName, tmpl.Path, tmpl.Commit.SHA, tmpl.LoadFromDir, false)
		if err != nil {
			return "", err
		}
		if len(docs) == 0 {
			return "", fmt.Errorf("no YAML found at %s", tmpl.Path)
		}
		return util.CombineManifests(docs), nil
	}
	if err := command.RunGitCmds(ch, tmpl.RepoOwner, namespace, tmpl.RepoName, tmpl.BranchName, "origin"); err != nil {
		return "", err
	}

	base, err := GetWorkspaceBasePath(command.CheckoutDir(ch.Type, ch.ID, namespace, tmpl.RepoName, tmpl.BranchName))
	if err != nil && !os.IsNotExist(err) {
		return "", err
	}

	fullPath := path.Join(base, tmpl.Path)
	content := ""
	if tmpl.LoadFromDir {
		fileInfos, err := ioutil.ReadDir(fullPath)
		if err != nil {
			return "", err
		}

		files := make([]string, 0)
		for _, fileInfo := range fileInfos {
			if fileInfo.IsDir() || !commonutil.IsYaml(fileInfo.Name()) {
				continue
			}
			file, err := os.ReadFile(path.Join(fullPath, fileInfo.Name()))
			if err != nil {
				return "", err
			}
			files = append(files, string(file))
		}
		if len(files) == 0 {
			return "", fmt.Errorf("no yaml file is found under directory %s", tmpl.Path)
		}
		content = util.CombineManifests(files)
	} else {
		file, err := os.ReadFile(fullPath)
		if err != nil {
			return "", err
		}
		content = string(file)
	}

	return content, nil
}

func GetWorkspaceBasePath(repoName string) (string, error) {
	if strings.Contains(repoName, "/") {
		repoName = strings.Replace(repoName, "/", "-", -1)
	}
	base := path.Join(microserviceConfig.S3StoragePath(), repoName)

	if _, err := os.Stat(base); os.IsNotExist(err) {
		return base, err
	}

	return base, nil
}

func SyncServiceTemplateFromGitee(service *commonmodels.Service, log *zap.SugaredLogger) error {
	if service.Source != setting.SourceFromGitee && service.Source != setting.SourceFromGiteePrivate {
		return fmt.Errorf("SyncServiceTemplateFromGitee service template is not from gitee,source:%s", service.Source)
	}

	if _, err := syncGiteeLatestCommit(service); err != nil {
		log.Errorf("SyncServiceTemplateFromGitee sync change log from gitee failed service %s, error: %s", service.ServiceName, err)
		return err
	}

	if service.Type == setting.K8SDeployType {
		return saveGiteeYAMLService(service, log)
	}
	// remove old repo dir
	oldRepoDir := filepath.Join(microserviceConfig.S3StoragePath(), command.CheckoutDir(service.Source, service.CodehostID, service.GetRepoNamespace(), service.RepoName, service.BranchName))
	os.RemoveAll(oldRepoDir)
	// copy new repo data to old dir data
	if err := os.MkdirAll(oldRepoDir, 0775); err != nil {
		return err
	}

	newRepoDir := filepath.Join(microserviceConfig.S3StoragePath(), command.CheckoutDir(service.Source, service.CodehostID, service.GetRepoNamespace(), service.RepoName, service.BranchName)+"-new")
	if copyErr := copy.Copy(newRepoDir, oldRepoDir); copyErr != nil {
		return copyErr
	}

	if err := reloadServiceTmplFromGitee(service, log); err != nil {
		return err
	}
	log.Infof("End of sync service template %s from gitee path %s", service.ServiceName, service.SrcPath)
	return nil
}

func saveGiteeYAMLService(service *commonmodels.Service, log *zap.SugaredLogger) error {
	if err := ensureServiceTmpl(setting.WebhookTaskCreator, service, log); err != nil {
		log.Errorf("SyncServiceTemplateFromGitee ensureServiceTmpl error: %s", err)
		return e.ErrValidateTemplate.AddDesc(err.Error())
	}

	if err := repository.Create(service, service.Production); err != nil {
		log.Errorf("SyncServiceTemplateFromGitee Failed to sync service %s from gitee path %s error: %s", service.ServiceName, service.SrcPath, err)
		return e.ErrCreateTemplate.AddDesc(err.Error())
	}

	return environmentservice.AutoDeployYamlServiceToEnvs(service.CreateBy, "", service, service.Production, log)
}

func syncGiteeLatestCommit(service *commonmodels.Service) (*systemconfig.CodeHost, error) {
	if service.CodehostID == 0 {
		return nil, fmt.Errorf("codehostId cannot be empty")
	}
	if service.RepoName == "" {
		return nil, fmt.Errorf("repoName cannot be empty")
	}
	if service.BranchName == "" {
		return nil, fmt.Errorf("branchName cannot be empty")
	}
	detail, err := systemconfig.New().GetCodeHost(service.CodehostID)
	if err != nil {
		return nil, err
	}

	commit, err := giteesvc.Branch(detail, service.GetRepoNamespace(), service.RepoName, service.BranchName)
	if err != nil {
		return detail, err
	}

	service.Commit = &commonmodels.Commit{
		SHA:     commit.Commit.Sha,
		Message: commit.Commit.Commit.Message,
	}
	return detail, nil
}

func ultimateChartChanged(push *gitee.PushEvent, dir string) bool {
	for _, commit := range push.Commits {
		for _, files := range [][]string{commit.Added, commit.Modified, commit.Removed} {
			for _, file := range files {
				if subElem(dir, file) {
					return true
				}
			}
		}
	}
	return len(push.Commits) == 0
}

func reloadServiceTmplFromGitee(svc *commonmodels.Service, log *zap.SugaredLogger) error {
	resp, err := service.CreateOrUpdateHelmServiceFromRepo(svc.ProductName, &service.HelmServiceCreationArgs{
		HelmLoadSource: service.HelmLoadSource{
			Source: service.LoadSource(svc.Source),
		},
		CreatedBy: svc.CreateBy,
		CreateFrom: &service.CreateFromRepo{
			CodehostID: svc.CodehostID,
			Owner:      svc.RepoOwner,
			Namespace:  svc.GetRepoNamespace(),
			Repo:       svc.RepoName,
			Branch:     svc.BranchName,
			Paths:      []string{svc.LoadPath},
		},
		Production: svc.Production,
		AutoSync:   svc.AutoSync,
	}, true, log)
	if err == nil && resp != nil && len(resp.FailedServices) > 0 {
		return fmt.Errorf("reload Gitee chart: %s", resp.FailedServices[0].Error)
	}
	return err
}
