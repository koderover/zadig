package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/mozillazg/go-pinyin"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models/template"
	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/common"
	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/repository/models"
)

var projectKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

func validateProjectKey(key string) error {
	if !projectKeyPattern.MatchString(key) {
		return fmt.Errorf("项目标识只能包含小写字母、数字和短横线，最长三十二位")
	}
	return nil
}

func checkConfigPath(value string) error {
	if value == "" || len(value) > 1024 || strings.Contains(value, "\\") || strings.HasPrefix(value, "/") || path.Clean(value) != value ||
		value == ".." ||
		strings.HasPrefix(value, "../") {
		return fmt.Errorf("请选择仓库内明确的配置路径")
	}

	return nil
}

func validateVariables(values map[string]string) error {
	for key, value := range values {
		if key == "" || len(key) > 128 || len(value) > 4096 {
			return fmt.Errorf("变量名或大小不受支持")
		}
		if value == "[已隐藏]" || value == "********" {
			return fmt.Errorf("变量 %s 是脱敏占位符；沿用模板值时请省略该项，覆盖时提供新值", key)
		}
	}

	return nil
}

func fingerprint(raw []byte) string { sum := sha256.Sum256(raw); return hex.EncodeToString(sum[:]) }

// expected 仅在预览时为 nil；确认和提交必须提供指纹，空字符串也要校验。
func (s *AgentService) readTemplate(ctx context.Context, e *execution, project, source, id string, expected *string) ([]byte, error) {
	kind := source
	if kind != "helm_template" && kind != "build_template" {
		kind = "yaml_template"
	}
	raw, err := s.Platform.catalog(ctx, e.Authorization, models.CatalogRequest{Kind: kind, ProjectKey: project, ID: id})
	if err != nil {
		return nil, err
	}
	if expected != nil && fingerprint(raw) != *expected {
		return nil, fmt.Errorf("模板已变化，请重新生成清单")
	}
	return raw, nil
}

func (s *AgentService) prepareProject(ctx context.Context, args models.OnboardingInput) (any, error) {
	return s.prepareOnboarding(ctx, args, true)
}

func (s *AgentService) prepareServices(ctx context.Context, args models.OnboardingInput) (any, error) {
	return s.prepareOnboarding(ctx, args, false)
}

func (s *AgentService) prepareOnboarding(ctx context.Context, args models.OnboardingInput, newProject bool) (any, error) {
	ctx = withReadPhase(ctx)
	if e, ok := ctx.Value(executionKey{}).(*execution); ok {
		if e.RegenerateFrom != nil {
			return nil, fmt.Errorf("重新回答不能生成或改变操作清单")
		}
		if e.PendingOnboarding {
			return nil, errors.New(onboardingContinuation)
		}
	}

	skill := "service_onboarding"
	if newProject {
		skill = "project_onboarding"
	}

	e, err := s.skillExecution(ctx, skill)
	if err != nil {
		return nil, err
	}
	if err := s.restoreOnboardingDraft(ctx, e); err != nil {
		return nil, err
	}
	draft := e.OnboardingDraft
	if !newProject && draft == nil && e.RootID == e.Run.ID {
		// 新任务可用当前项目准备清单，续接任务始终沿用已保存的目标。
		draft = &models.OnboardingInput{ProjectKey: e.Run.Context.ProjectKey}
	}
	args, err = mergeOnboardingDraft(draft, args)
	if err != nil {
		return nil, err
	}
	if _, provided := args.ProvidedFields()["create_workflow"]; newProject && !provided {
		args.CreateWorkflow = true
	}
	if !newProject && args.CreateWorkflow {
		return nil, fmt.Errorf("服务初始化不支持创建工作流，请移除 create_workflow 或设为 false")
	}

	if err := validateDraftSecrets(args); err != nil {
		return nil, err
	}

	missing := []string{}
	if newProject && args.ProjectName == "" {
		missing = append(missing, "项目展示名称")
	}

	if args.ProjectKey == "" && newProject && args.ProjectName != "" {
		args.ProjectKey = strings.ToLower(args.ProjectName)
		if !projectKeyPattern.MatchString(args.ProjectKey) {
			args.ProjectKey = strings.ToLower(strings.Join(pinyin.LazyPinyin(args.ProjectName, pinyin.NewArgs()), "-"))
			args.ProjectKey = regexp.MustCompile(`[^a-z0-9-]+`).ReplaceAllString(args.ProjectKey, "-")
			args.ProjectKey = strings.Trim(args.ProjectKey, "-")
			if len(args.ProjectKey) > 32 {
				args.ProjectKey = args.ProjectKey[:32]
			}
		}
	}

	if args.ProjectKey == "" {
		missing = append(missing, "项目标识")
	} else if err := validateProjectKey(args.ProjectKey); err != nil {
		return nil, err
	}
	if newProject {
		if args.Builds == nil {
			missing = append(missing, e.text("选择构建模板，或明确跳过构建", "Choose a build template or explicitly skip builds."))
		}
		for i := range args.Builds {
			if args.ProjectKey != "" && args.Builds[i].Name == "" {
				args.Builds[i].Name = args.ProjectKey + "-build"
				if i > 0 {
					args.Builds[i].Name += fmt.Sprintf("-%d", i+1)
				}
			}
			if args.Builds[i].TemplateID == "" {
				missing = append(missing, fmt.Sprintf(e.text("第 %d 个构建的模板", "The template for build %d"), i+1))
			}
		}
	}

	existingServices := map[string]bool{}
	buildTargets := map[string]bool{}
	projectLoaded := false
	if !newProject && args.ProjectKey != "" && (args.ProjectType == "" || len(args.Builds) > 0) {
		project, err := onboardingCheck(e, "project", args.ProjectKey, func() (*projectDefinition, error) {
			return s.Platform.project(ctx, e.Authorization, args.ProjectKey)
		})
		if err != nil {
			return nil, err
		}
		if args.ProjectType != "" && args.ProjectType != project.Feature.DeployType {
			return nil, fmt.Errorf("已有项目类型与输入不一致")
		}
		args.ProjectType = project.Feature.DeployType
		if err := s.recordScope(ctx, e, models.PageContext{PageType: "project", ProjectKey: args.ProjectKey}); err != nil {
			return nil, err
		}
		if len(args.Builds) > 0 {
			if err := s.preflightPermissions(ctx, e, models.OperationPlan{Items: []models.OperationItem{{Action: "create_build", ProjectKey: args.ProjectKey}}}); err != nil {
				return nil, err
			}
			existingServices, err = onboardingCheck(e, "existing_services", args.ProjectKey, func() (map[string]bool, error) {
				raw, err := s.Platform.business(ctx, e.Authorization, http.MethodGet, "/api/project/products/"+args.ProjectKey+"/services", url.Values{"projectName": {args.ProjectKey}}, nil)
				if err != nil {
					return nil, err
				}
				var listed struct {
					Services [][]string `json:"services"`
				}
				if err := json.Unmarshal(raw, &listed); err != nil {
					return nil, fmt.Errorf("已有服务列表无法解析")
				}
				names := map[string]bool{}
				for _, group := range listed.Services {
					for _, name := range group {
						names[name] = true
					}
				}
				return names, nil
			})
			if err != nil {
				return nil, err
			}
			names := map[string]bool{}
			for _, item := range args.Services {
				names[item.Name] = true
			}
			for _, build := range args.Builds {
				for _, target := range build.ComponentTargets() {
					if target.ServiceName == "" {
						continue
					}
					buildTargets[target.ServiceName] = true
					if !names[target.ServiceName] && existingServices[target.ServiceName] {
						args.Services = append(args.Services, models.ServiceInput{Name: target.ServiceName})
						names[target.ServiceName] = true
					}
				}
			}
		}
		projectLoaded = true
	}

	if args.ProjectType == "" {
		missing = append(missing, "项目类型（K8s YAML 或 Helm；已有项目请从项目信息中读取）")
	} else if args.ProjectType != "k8s" && args.ProjectType != "helm" {
		return nil, fmt.Errorf("只支持 K8s YAML 和 Helm 项目")
	}

	if len(args.Services) == 0 && (newProject || len(args.Builds) == 0) {
		if args.ExpectedServiceCount > 0 {
			missing = append(missing, fmt.Sprintf("本次要新建的 %d 个服务的名称", args.ExpectedServiceCount))
		} else {
			missing = append(missing, "本次要新建的服务名称列表")
		}
	}
	if len(args.Services) > 0 && args.ExpectedServiceCount > 0 && len(args.Services) != args.ExpectedServiceCount {
		missing = append(missing, fmt.Sprintf("本次需要 %d 个服务，当前清单为 %d 个；请补齐服务，或明确调整总数、移除多余服务", args.ExpectedServiceCount, len(args.Services)))
	}

	if len(args.Services) > 20 || len(args.Builds) > 20 {
		return nil, fmt.Errorf("每批最多二十个服务及二十个构建")
	}

	seen := make(map[string]bool)
	for i := range args.Services {
		item := &args.Services[i]
		label := "服务 " + item.Name
		if item.Name == "" {
			label = fmt.Sprintf("第 %d 个服务", i+1)
		}
		if strings.ToLower(item.Name) != item.Name {
			return nil, fmt.Errorf("服务名不能包含大写字母")
		}

		if item.Git != nil && item.Source != "" && item.Source != "yaml_git" && item.Source != "helm_git" {
			return nil, fmt.Errorf("只有仓库来源服务可以指定服务配置 Git 参数")
		}

		if len(item.Variables) > 0 && item.Source != "" && item.Source != "yaml_template" && item.Source != "helm_template" {
			return nil, fmt.Errorf("仅模板来源支持模板变量，仓库来源请使用已有配置")
		}

		if item.Name == "" {
			missing = append(missing, fmt.Sprintf("第 %d 个服务的名称", i+1))
		} else {
			if err := checkNames(item.Name); err != nil {
				return nil, err
			}

			if seen[item.Name] {
				return nil, fmt.Errorf("同批服务不能重名")
			}

			seen[item.Name] = true
		}

		if item.Source == "" && existingServices[item.Name] && buildTargets[item.Name] {
			continue
		}
		if item.Source == "" {
			missing = append(missing, label+" 的服务配置来源（按项目类型选择代码仓库、服务模板或 Chart 仓库）")
			continue
		}

		if err := validateVariables(item.Variables); err != nil {
			return nil, err
		}

		switch item.Source {
		case "yaml_git", "helm_git":
			if item.Git == nil {
				missing = append(missing, label+" 的仓库、分支及配置路径")
			} else {
				missing = append(missing, missingGit(*item.Git, label, true)...)
			}
		case "yaml_template", "helm_template":
			if item.TemplateID == "" {
				missing = append(missing, label+" 要使用的已有服务模板（不是构建模板）")
			}
		case "helm_repository":
			if item.ChartRepo == "" || item.ChartName == "" || item.ChartVersion == "" {
				missing = append(missing, label+" 的 Chart 仓库、名称及具体版本")
			}
		default:
			return nil, fmt.Errorf("服务来源不受支持；仅使用已有服务配置或服务模板，不从源码生成配置，不 clone 仓库")
		}

		if args.ProjectType == "k8s" && strings.HasPrefix(item.Source, "helm_") ||
			args.ProjectType == "helm" && strings.HasPrefix(item.Source, "yaml_") {
			return nil, fmt.Errorf("服务配置来源与项目类型不一致")
		}

		if item.ValuesGit != nil {
			if !strings.HasPrefix(item.Source, "helm_") {
				return nil, fmt.Errorf("只有 Helm 服务支持 values 文件来源")
			}

			missing = append(missing, missingGit(*item.ValuesGit, label+" values", true)...)
		}
	}
	if len(missing) > 0 {
		// 结构尚不完整时只汇总本地可确定的缺项，不读取配置和模板。
		missing = append(missing, missingOnboardingOptions(args, newProject)...)
		return s.saveDraft(ctx, e, args, missing)
	}

	if newProject {
		if len(args.Admins) == 0 {
			args.Admins = []string{e.User}
		}

		found := false
		for _, admin := range args.Admins {
			if admin == e.User {
				found = true
			}
		}

		if !found {
			args.Admins = append(args.Admins, e.User)
		}
	}

	if !newProject && !projectLoaded && args.ProjectKey != "" {
		project, err := onboardingCheck(e, "project", args.ProjectKey, func() (*projectDefinition, error) {
			return s.Platform.project(ctx, e.Authorization, args.ProjectKey)
		})
		if err != nil {
			return nil, err
		}

		if err := s.recordScope(ctx, e, models.PageContext{PageType: "project", ProjectKey: args.ProjectKey}); err != nil {
			return nil, err
		}

		if project.Feature.DeployType != args.ProjectType {
			return nil, fmt.Errorf("已有项目类型与输入不一致")
		}
	}

	plan := models.OperationPlan{Items: []models.OperationItem{}, Notes: []string{}, Draft: &args}

	dependencies := []string{}
	if newProject {
		plan.Items = append(
			plan.Items,
			models.OperationItem{
				ID:         "project",
				Action:     "create_project",
				ProjectKey: args.ProjectKey,
				Params:     common.JSON(projectInput(args)),
				Status:     "pending",
			},
		)
		dependencies = []string{"project"}
	}

	for i := range args.Services {
		item := &args.Services[i]
		if item.Source == "" && existingServices[item.Name] && buildTargets[item.Name] {
			continue
		}
		configuration := *item
		configuration.Variables, configuration.TemplateFingerprint, configuration.CredentialVariables = nil, "", nil
		conflict, err := onboardingCheck(e, "service/"+item.Name, []any{args.ProjectKey, args.ProjectType, newProject, configuration}, func() (string, error) {
			err := s.preflightService(ctx, e, args.ProjectKey, *item, !newProject)
			var conflict *serviceNameConflict
			if errors.As(err, &conflict) {
				return conflict.Error(), nil
			}
			return "", err
		})
		if err != nil {
			return nil, err
		}
		if conflict != "" {
			missing = append(missing, conflict+"；请明确是否从本批清单移除该服务，不会删除项目中的已有服务")
			continue
		}

		if item.TemplateID != "" {
			check, err := s.checkOnboardingTemplate(ctx, e, "service_template/"+item.Name, args.ProjectKey, item.Source, item.TemplateID, item.Variables)
			if err != nil {
				return nil, err
			}
			item.TemplateID = check.ID
			item.TemplateFingerprint = check.Fingerprint
			item.CredentialVariables = check.Credentials
			for _, key := range check.Missing {
				missing = append(missing, "服务 "+item.Name+" 的模板必填变量 "+key)
			}
			if len(check.Missing) > 0 {
				continue
			}
		}

		id := "service-" + item.Name
		plan.Items = append(
			plan.Items,
			models.OperationItem{
				ID:          id,
				Action:      "create_service",
				ProjectKey:  args.ProjectKey,
				ProjectType: args.ProjectType,
				Params:      common.JSON(item),
				DependsOn:   append([]string{}, dependencies...),
				Status:      "pending",
			},
		)
	}
	serviceIDs := make([]string, 0, len(args.Services))
	for _, item := range args.Services {
		if item.Source != "" {
			serviceIDs = append(serviceIDs, "service-"+item.Name)
		}
	}

	seenBuild := map[string]bool{}
	for i := range args.Builds {
		build := &args.Builds[i]
		if build.TemplateID == "" {
			plan.Notes = append(plan.Notes, fmt.Sprintf(e.text("构建 %s 未选择已有模板，按规则跳过", "Build %s has no existing template selected and will be skipped"), build.Name))
			continue
		}

		if build.Name != "" && seenBuild[build.Name] {
			return nil, fmt.Errorf("同一批构建名称不能重复")
		}

		if build.Name != "" {
			seenBuild[build.Name] = true
		}
		label := build.Name
		if label == "" {
			label = fmt.Sprintf("第 %d 个构建", i+1)
		}
		plannedBuild := *build
		if newProject && build.Targets == nil && build.ServiceName == "" && build.ServiceModule == "" {
			for _, item := range args.Services {
				plannedBuild.Targets = append(plannedBuild.Targets, models.BuildTarget{ServiceName: item.Name})
			}
		}
		dependencies, targetMissing, err := s.resolveBuildTargets(ctx, e, args, &plannedBuild, existingServices, label, newProject)
		if err != nil {
			return nil, err
		}
		if newProject && len(dependencies) == 0 && len(targetMissing) == 0 {
			missing = append(missing, fmt.Sprintf(e.text("构建 %q 没有可用目标，请选择构建目标或明确移除此构建", "Build %q has no eligible targets. Select a target or explicitly remove this build."), label))
			continue
		}
		if build.Name == "" {
			missing = append(missing, label+" 的名称")
		}
		build.ServiceModule = plannedBuild.ServiceModule
		missing = append(missing, targetMissing...)
		if build.Name == "" || len(targetMissing) > 0 {
			for _, repo := range build.Repositories {
				missing = append(missing, missingGit(repo, "构建 "+label, false)...)
			}
			if len(build.Repositories) == 0 {
				missing = append(missing, "构建 "+label+" 的源码仓库及分支")
			}
			continue
		}
		if err := validateVariables(build.Variables); err != nil {
			return nil, err
		}
		check, err := s.checkOnboardingTemplate(ctx, e, "build_template/"+label, args.ProjectKey, "build_template", build.TemplateID, build.Variables)
		if err != nil {
			return nil, err
		}
		build.TemplateID, plannedBuild.TemplateID = check.ID, check.ID
		build.TemplateFingerprint, build.CredentialVariables = check.Fingerprint, check.Credentials
		plannedBuild.TemplateFingerprint, plannedBuild.CredentialVariables = check.Fingerprint, check.Credentials
		for _, key := range check.Missing {
			missing = append(missing, "构建 "+label+" 的模板必填变量 "+key)
		}

		for repoIndex, repo := range build.Repositories {
			fields := missingGit(repo, "构建 "+build.Name, false)
			missing = append(missing, fields...)
			if len(fields) > 0 {
				continue
			}
			if err := validGit(repo, false); err != nil {
				return nil, err
			}

			if _, err := onboardingCheck(e, fmt.Sprintf("build_source/%s/%d", label, repoIndex), repo.CodehostID, func() (bool, error) {
				return true, s.Platform.requireGitSource(ctx, e.Authorization, repo.CodehostID)
			}); err != nil {
				return nil, err
			}
		}

		if len(build.Repositories) == 0 {
			missing = append(missing, "构建 "+build.Name+" 的源码仓库及分支")
			continue
		}

		if err := checkNames(build.Name); err != nil {
			return nil, err
		}
		plan.Items = append(
			plan.Items,
			models.OperationItem{
				ID:          "build-" + build.Name,
				Action:      "create_build",
				ProjectKey:  args.ProjectKey,
				ProjectType: args.ProjectType,
				Params:      common.JSON(plannedBuild),
				DependsOn:   dependencies,
				Status:      "pending",
			},
		)
		if newProject && slices.ContainsFunc(plannedBuild.ComponentTargets(), func(target models.BuildTarget) bool { return target.ServiceModule == "" }) {
			plan.Notes = append(plan.Notes, fmt.Sprintf(e.text("构建 %s 将覆盖确认范围内的每个可用组件；如不需要某些组件，请在确认前提出。", "Build %s will cover every available component in scope. Tell us before confirming if any should be excluded."), build.Name))
		}
	}
	if env := args.Environment; env != nil {
		project := args.ProjectKey
		if newProject {
			project = ""
		}
		var unmatched onboardingCatalogMatchError
		if env.ClusterID != "" {
			clusterID, err := s.resolveOnboardingCluster(ctx, e, project, env.ClusterID)
			if errors.As(err, &unmatched) && newProject {
				missing = append(missing, unmatched.Error())
			} else if err != nil {
				return nil, err
			}
			env.ClusterID = clusterID
		}
		registryID, err := s.resolveOnboardingRegistry(ctx, e, project, env.RegistryID)
		if errors.As(err, &unmatched) && newProject {
			missing = append(missing, unmatched.Error())
		} else if err != nil {
			return nil, err
		}
		env.RegistryID = registryID
	}
	missing = append(missing, missingOnboardingEnvironment(args, newProject)...)
	if args.Environment != nil {
		// Keep the suggested value out of the draft so a rename can recompute it.
		env := *args.Environment
		if newProject && env.Namespace == "" {
			env.Namespace = suggestedOnboardingNamespace(args)
		}
		if env.Name != "" && env.Namespace != "" {
			if err := checkNames(env.Name, env.Namespace); err != nil {
				return nil, err
			}
		}

		for _, name := range env.Services {
			if !seen[name] {
				return nil, fmt.Errorf("环境只能部署本次已列入清单的服务")
			}
		}

		plan.Items = append(
			plan.Items,
			models.OperationItem{
				ID:          "environment",
				Action:      "create_environment",
				ProjectKey:  args.ProjectKey,
				ProjectType: args.ProjectType,
				Params:      common.JSON(env),
				DependsOn:   serviceIDs,
				Status:      "pending",
			},
		)
		if len(env.Services) == 0 {
			plan.Notes = append(plan.Notes, e.text("仅创建环境，不部署服务", "Create the environment without deploying services"))
		} else {
			plan.Notes = append(plan.Notes, e.text("创建环境会实际部署所选服务；缺少镜像、Secret 或必要配置会阻塞，不代表已经部署成功", "Creating an environment deploys the selected services. Missing images, Secrets or required configuration may block deployment; creation alone does not mean deployment succeeded"))
		}
	}

	if len(missing) > 0 {
		return s.saveDraft(ctx, e, args, missing)
	}

	if args.CreateWorkflow {
		deps := []string{}
		for _, item := range plan.Items {
			deps = append(deps, item.ID)
		}

		plan.Items = append(
			plan.Items,
			models.OperationItem{
				ID:          "workflow",
				Action:      "create_workflow",
				ProjectKey:  args.ProjectKey,
				ProjectType: args.ProjectType,
				DependsOn:   deps,
				Status:      "pending",
			},
		)
	}

	if len(plan.Items) == 0 {
		return s.saveDraft(ctx, e, args, []string{"未生成可执行操作：构建仅使用已有模板，请选择模板或取消本次任务"})
	}
	if err := s.preflightPermissions(ctx, e, plan); err != nil {
		return nil, err
	}

	return s.savePlan(ctx, e, plan)
}

func missingGit(g models.GitConfig, label string, configuration bool) []string {
	missing := []string{}
	if g.CodehostID < 1 {
		missing = append(missing, label+" 的代码源")
	}
	for _, field := range []struct{ value, name string }{{g.Owner, "仓库组织"}, {g.Repo, "仓库名"}, {g.Branch, "分支"}} {
		if field.value == "" {
			missing = append(missing, label+" 的"+field.name)
		}
	}
	if configuration && g.Path == "" {
		missing = append(missing, label+" 的配置路径")
	}
	return missing
}

type projectDefinition struct {
	Key     string                  `json:"product_name"`
	Name    string                  `json:"project_name"`
	Created int64                   `json:"create_time"`
	Feature template.ProductFeature `json:"product_feature"`
}

func (p *PlatformClient) project(ctx context.Context, auth, key string) (*projectDefinition, error) {
	if err := checkNames(key); err != nil {
		return nil, err
	}

	raw, err := p.business(ctx, auth, http.MethodGet, "/api/project/products/"+key, url.Values{"projectName": {key}}, nil)
	if err != nil {
		return nil, err
	}

	var definition projectDefinition
	if json.Unmarshal(raw, &definition) != nil || definition.Key != key {
		return nil, fmt.Errorf("项目不存在或归属信息无效")
	}

	return &definition, nil
}

type serviceNameConflict struct{ name string }

func (e *serviceNameConflict) Error() string {
	return fmt.Sprintf("服务 %s 已存在，不能覆盖", e.name)
}

func (s *AgentService) preflightService(ctx context.Context, e *execution, project string, item models.ServiceInput, checkExisting bool) error {
	if err := s.Platform.checkConfiguration(ctx, e.Authorization, item); err != nil {
		return err
	}

	for _, git := range []*models.GitConfig{item.Git, item.ValuesGit} {
		if git != nil {
			if err := checkConfigPath(git.Path); err != nil {
				return err
			}

			if err := s.Platform.requireGitSource(ctx, e.Authorization, git.CodehostID); err != nil {
				return err
			}
		}
	}

	if checkExisting {
		raw, err := s.Platform.business(
			ctx,
			e.Authorization,
			http.MethodGet,
			"/api/project/products/"+project+"/services",
			url.Values{"projectName": {project}},
			nil,
		)
		if err != nil {
			return err
		}

		var existing struct {
			Services [][]string `json:"services"`
		}
		if json.Unmarshal(raw, &existing) != nil {
			return fmt.Errorf("已有服务列表无法解析")
		}

		found := false
		for _, group := range existing.Services {
			for _, name := range group {
				if name == item.Name {
					found = true
				}
			}
		}

		if found {
			return &serviceNameConflict{name: item.Name}
		}
	}

	return nil
}

func containsName(raw []byte, name string) bool {
	var value any
	if json.Unmarshal(raw, &value) != nil {
		return false
	}

	var find func(any) bool
	find = func(v any) bool {
		switch x := v.(type) {
		case string:
			return x == name
		case []any:
			for _, entry := range x {
				if find(entry) {
					return true
				}
			}
		case map[string]any:
			for _, key := range []string{"name", "service_name"} {
				if text, ok := x[key].(string); ok && text == name {
					return true
				}
			}
			for _, entry := range x {
				switch entry.(type) {
				case []any, map[string]any:
					if find(entry) {
						return true
					}
				}
			}
		}

		return false
	}
	return find(value)
}

func checkTemplateVariables(raw []byte, values map[string]string) error {
	_, _, err := templateVariables(raw, values)
	return err
}

func hasNewService(services []models.ServiceInput, name string) bool {
	for _, item := range services {
		if item.Name == name && item.Source != "" {
			return true
		}
	}
	return false
}
func (s *AgentService) resolveBuildTargets(ctx context.Context, e *execution, args models.OnboardingInput, build *models.BuildInput, existingServices map[string]bool, label string, newProject bool) ([]string, []string, error) {
	if newProject && build.Targets != nil && len(build.Targets) == 0 {
		return nil, nil, fmt.Errorf("构建 %s 的目标列表为空；沿用默认范围时省略该字段", label)
	}
	if len(build.Targets) > 0 && (build.ServiceName != "" || build.ServiceModule != "") {
		return nil, nil, fmt.Errorf("构建 %s 的组件列表不能与单组件字段同时填写", label)
	}

	targets := build.ComponentTargets()
	for _, excluded := range build.ExcludeTargets {
		if !newProject || !slices.ContainsFunc(targets, func(target models.BuildTarget) bool { return target.ServiceName == excluded.ServiceName }) {
			return nil, nil, fmt.Errorf("构建 %s 排除的服务 %q 不在本次构建范围内", label, excluded.ServiceName)
		}
		if excluded.ServiceModule != "" {
			if err := checkNames(excluded.ServiceModule); err != nil {
				return nil, nil, err
			}
		}
	}
	var dependencies, missing []string
	seen := make(map[models.BuildTarget]bool, len(targets))
	for i := range targets {
		target := &targets[i]
		name := target.ServiceName
		if name == "" {
			missing = append(missing, "构建 "+label+" 关联的服务名称")
			continue
		}
		newService := hasNewService(args.Services, name)
		if !newService && !existingServices[name] {
			if newProject {
				missing = append(missing, "构建 "+label+" 关联的服务 "+name+" 不在本次项目的服务清单中，请更正服务名")
			} else {
				missing = append(missing, "构建 "+label+" 关联的服务 "+name+" 不存在；请选择已有服务，或明确提供新服务配置")
			}
			continue
		}
		if !newService && build.Name != "" {
			modules, err := onboardingCheck(e, "modules/"+name, []string{args.ProjectKey, args.ProjectType, name}, func() ([]string, error) {
				return s.Platform.buildServiceModules(ctx, e.Authorization, args.ProjectKey, args.ProjectType, name)
			})
			if err != nil {
				return nil, nil, err
			}
			if target.ServiceModule == "" && len(modules) == 1 {
				target.ServiceModule = modules[0]
			}
			if target.ServiceModule == "" {
				if len(modules) == 0 {
					missing = append(missing, "服务 "+name+" 没有可用构建组件，请先检查已有服务配置")
				} else {
					missing = append(missing, "构建 "+label+" 请选择已有服务组件（"+name+"）："+strings.Join(modules, "、"))
				}
				continue
			}
			if !slices.Contains(modules, target.ServiceModule) {
				return nil, nil, fmt.Errorf("构建 %s 选择的组件不属于服务 %s", label, name)
			}
		}
		if target.ServiceModule == "" && !newProject {
			missing = append(missing, "构建 "+label+" 关联的服务 "+name+" 的组件名称")
			continue
		}
		if target.ServiceModule != "" {
			if err := checkNames(target.ServiceModule); err != nil {
				return nil, nil, err
			}
		}
		if seen[*target] {
			return nil, nil, fmt.Errorf("构建 %s 的服务组件 %s/%s 重复", label, name, target.ServiceModule)
		}
		seen[*target] = true
		if id := "service-" + name; newService && !slices.Contains(build.ExcludeTargets, models.BuildTarget{ServiceName: name}) && !slices.Contains(dependencies, id) {
			dependencies = append(dependencies, id)
		}
	}
	if len(build.Targets) == 0 {
		build.ServiceModule = targets[0].ServiceModule
	}
	return dependencies, missing, nil
}

func (p *PlatformClient) buildServiceModules(ctx context.Context, auth, project, projectType, name string) ([]string, error) {
	if err := checkNames(project, name); err != nil {
		return nil, err
	}
	path := "/api/service/services/" + name
	if projectType == "helm" {
		path = "/api/service/helm/" + project + "/" + name + "/serviceModule"
	}
	raw, err := p.business(ctx, auth, http.MethodGet, path, url.Values{"projectName": {project}}, nil)
	if err != nil {
		return nil, err
	}
	var service struct {
		Modules []struct {
			Name string `json:"name"`
		} `json:"service_module"`
		HelmModules []struct {
			Name string `json:"name"`
		} `json:"service_modules"`
	}
	if json.Unmarshal(raw, &service) != nil {
		return nil, fmt.Errorf("服务组件读取失败")
	}
	if projectType == "helm" {
		service.Modules = service.HelmModules
	}
	names := []string{}
	for _, module := range service.Modules {
		names = append(names, module.Name)
	}
	return names, nil
}
