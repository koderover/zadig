package service

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"

	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/common"
	"github.com/koderover/zadig/v2/pkg/microservice/halman/core/repository/models"
)

func projectCardFields(args models.OnboardingInput, catalog map[string][]models.UIOption) []models.UIField {
	var fields []models.UIField
	add := func(id, label, kind string, required bool, when string, options ...models.UIOption) {
		if when != "" {
			label += "（" + when + "时填写）"
		}
		fields = append(fields, models.UIField{ID: id, Label: label, Type: kind, Required: required && when == "", Options: options})
	}
	if args.ProjectName == "" {
		add("project_name", "项目展示名称", "text", true, "")
	}
	if args.ProjectKey == "" {
		add("project_key", "项目标识", "text", args.ProjectName != "", "")
	}
	if args.ProjectType == "" {
		add("project_type", "项目类型", "radio", true, "",
			models.UIOption{Value: "k8s", Label: "K8s YAML"}, models.UIOption{Value: "helm", Label: "Helm"})
	}
	needsNames := len(args.Services) == 0 || args.ExpectedServiceCount > len(args.Services)
	named := []models.UIOption{}
	for _, item := range args.Services {
		if item.Name == "" {
			needsNames = true
		} else {
			named = append(named, models.UIOption{Value: item.Name, Label: item.Name})
		}
	}
	if needsNames {
		add("service_names", "服务名称（每行一个）", "textarea", true, "")
		add("services.source", "新服务的配置来源", "radio", true, "",
			models.UIOption{Value: "template", Label: "共用服务模板"},
			models.UIOption{Value: "individual", Label: "按服务分别配置"})
		add("services.template", "服务模板名称或 ID", "text", true,
			"共用模板")
	}
	if !args.SkipEnvironment || args.Environment != nil {
		env := args.Environment
		var condition string
		if env == nil {
			add("environment.choice", "是否创建环境", "radio", true, "",
				models.UIOption{Value: "skip", Label: "不创建环境"},
				models.UIOption{Value: "empty", Label: "只创建环境"},
				models.UIOption{Value: "deploy", Label: "创建环境并部署指定服务"},
				models.UIOption{Value: "deploy_all", Label: "创建环境并部署本次全部服务"})
			deploy := "部署指定服务"
			if needsNames {
				add("environment.service_names", "要部署的服务名称（每行一个）", "textarea", true, deploy)
			} else {
				add("environment.services", "要部署的服务", "checkbox", true, deploy, named...)
			}
			condition = "创建环境"
			env = &models.EnvironmentInput{}
		}
		if env.Name == "" {
			add("environment.name", "环境名称", "text", true, condition)
		}
		if env.Namespace == "" && (condition != "" || env.Name == "" || suggestedOnboardingNamespace(args) == "") {
			required := env.Name != "" && args.ProjectKey != ""
			label := "Kubernetes namespace"
			if !required {
				label += "（留空则使用系统建议值）"
			}
			add("environment.namespace", label, "text", required, condition)
		}
		if env.ClusterID == "" {
			if options := catalog["clusters"]; len(options) > 0 {
				add("environment.cluster_id", "集群", "select", true, condition, options...)
			} else {
				add("environment.cluster_id", "集群（名称、ID 或本地集群）", "text", true, condition)
			}
		}
		if env.RegistryID == "" {
			if options := catalog["registries"]; len(options) > 0 {
				add("environment.registry_id", "镜像仓库", "select", true, condition, options...)
			} else {
				add("environment.registry_id", "镜像仓库（ID 或系统默认）", "text", true, condition)
			}
		}
	}
	builds := args.Builds
	var buildCondition string
	if builds == nil {
		add("build.choice", "是否创建构建", "radio", true, "",
			models.UIOption{Value: "skip", Label: "跳过构建"}, models.UIOption{Value: "template", Label: "使用构建模板"})
		buildCondition = "创建构建"
		builds = []models.BuildInput{{}}
	}
	for i, build := range builds {
		prefix := "build." + strconv.Itoa(i) + "."
		label := "构建"
		if build.Name != "" {
			label += " " + build.Name
		}
		if build.TemplateID == "" {
			add(prefix+"template_id", label+"的模板名称或 ID", "text", true, buildCondition)
		}
		if len(build.Repositories) > 1 {
			continue
		}
		var repo models.GitConfig
		if len(build.Repositories) == 1 {
			repo = build.Repositories[0]
		}
		if repo.CodehostID == 0 && len(catalog["codehosts"]) > 0 {
			add(prefix+"codehost_id", label+"的代码源", "select", true, buildCondition, catalog["codehosts"]...)
		}
		for _, field := range []struct{ id, value, label string }{
			{"owner", repo.Owner, "的源码仓库组织"}, {"repo", repo.Repo, "的源码仓库名"}, {"branch", repo.Branch, "的源码分支"},
		} {
			if field.value == "" {
				add(prefix+field.id, label+field.label, "text", true, buildCondition)
			}
		}
	}
	for i, item := range args.Services {
		if item.Name == "" {
			continue
		}
		prefix := "service." + strconv.Itoa(i) + "."
		var condition string
		if item.Source == "" {
			var options []models.UIOption
			switch args.ProjectType {
			case "k8s":
				options = []models.UIOption{{Value: "yaml_git", Label: "代码仓库"}, {Value: "yaml_template", Label: "YAML 服务模板"}}
			case "helm":
				options = []models.UIOption{{Value: "helm_git", Label: "代码仓库"}, {Value: "helm_template", Label: "Helm 服务模板"}, {Value: "helm_repository", Label: "Chart 仓库"}}
			}
			if len(options) == 0 {
				continue
			}
			add(prefix+"source", "服务 "+item.Name+" 的配置来源", "radio", true, "", options...)
			condition = "选用服务模板"
		}
		if item.TemplateID == "" && (condition != "" || item.Source == "yaml_template" || item.Source == "helm_template") {
			add(prefix+"template_id", "服务 "+item.Name+" 的模板名称或 ID", "text", true, condition)
		}
	}
	return fields
}

func (s *AgentService) presentProjectDraft(ctx context.Context, e *execution, args models.OnboardingInput, missing []string) {
	if e.RegenerateFrom != nil || e.UIPending || len(missing) == 0 {
		return
	}
	fallback := e.Language.Text("请补充以下信息。", "Please provide the following information.") + "\n\n- " + strings.Join(missing, "\n- ")
	if !e.UICardsEnabled {
		e.UIFallback = fallback
		return
	}
	if s.Platform != nil && (args.Builds == nil || slices.ContainsFunc(args.Builds, func(build models.BuildInput) bool {
		return len(build.Repositories) == 0 || len(build.Repositories) == 1 && build.Repositories[0].CodehostID == 0
	})) {
		raw, err := s.Platform.catalog(ctx, e.Authorization, models.CatalogRequest{Kind: "codehosts"})
		if err == nil {
			recordCardCatalogOptions(e, "codehosts", raw)
		}
	}
	fields := projectCardFields(args, e.UICatalogOptions)
	if len(fields) == 0 {
		e.UIFallback = fallback
		return
	}
	if len(fields) > 30 {
		fields = fields[:30]
		// Keep the environment choice and dependent service selection together.
		if fields[len(fields)-1].ID == "environment.choice" {
			fields = fields[:len(fields)-1]
		}
	}
	in := models.UICardInput{
		Title:   e.Language.Text("补充项目初始化参数", "Complete the project setup"),
		Actions: []models.UIAction{{ID: "submit", Type: "submit", Label: e.Language.Text("提交并继续", "Submit and continue")}},
	}
	kind := "form"
	if len(fields) <= 5 {
		var questions []models.UIQuestion
		for _, field := range fields {
			q := models.UIQuestion{ID: field.ID, Title: field.Label, Required: field.Required, Options: field.Options}
			switch field.Type {
			case "text":
				q.Type = "text"
			case "radio":
				q.Type = "single"
			case "checkbox":
				q.Type = "multiple"
			}
			if q.Type == "" || (q.Type != "text" && (len(q.Options) < 2 || len(q.Options) > 8)) {
				break
			}
			questions = append(questions, q)
		}
		if len(questions) == len(fields) {
			kind, in.Data.Questions = "question", questions
		}
	}
	if kind == "form" {
		in.Data.Fields = fields
	}
	if _, err := s.emitUICard(ctx, e, kind, in, "project_onboarding"); err != nil {
		e.UIFallback = fallback
	}
}

func onboardingCardPatch(source *models.Run, values map[string]any) (models.OnboardingInput, error) {
	var plan models.OperationPlan
	var result models.OnboardingInput
	if json.Unmarshal(source.Plan, &plan) != nil || plan.Draft == nil {
		return result, common.ErrRequestConflict
	}
	patch := map[string]any{}
	environment := map[string]any{}
	var services []map[string]any
	var deploy []string
	serviceEdits := map[int]map[string]any{}
	buildEdits := map[int]map[string]string{}
	for key, value := range values {
		if values["environment.choice"] == "skip" && strings.HasPrefix(key, "environment.") {
			continue
		}
		if values["build.choice"] == "skip" && strings.HasPrefix(key, "build.") {
			continue
		}
		if common.UIValueEmpty(value) {
			continue
		}
		text, isText := value.(string)
		text = strings.TrimSpace(text)
		switch key {
		case "project_name", "project_key", "project_type":
			if text == "" {
				return result, common.ErrInvalidRequest
			}
			if key == "project_key" {
				if err := validateProjectKey(text); err != nil {
					return result, fmt.Errorf("%w: %s", common.ErrInvalidRequest, err)
				}
			}
			patch[key] = text
		case "environment.namespace":
			if !isText {
				return result, common.ErrInvalidRequest
			}
			switch strings.ToLower(text) {
			case "":
				continue
			case "使用系统建议值", "系统建议值", "使用系统默认值", "系统默认值", "系统默认", "默认值", "默认", "system default", "default":
				environment["namespace"] = nil
			default:
				if len(validation.IsDNS1123Label(text)) != 0 {
					return result, fmt.Errorf("%w: Kubernetes namespace 须为 1 至 63 个小写字母、数字或短横线，首尾须为字母或数字。使用系统建议值时请留空", common.ErrInvalidRequest)
				}
				environment["namespace"] = text
			}
		case "environment.name", "environment.cluster_id", "environment.registry_id":
			if text == "" {
				return result, common.ErrInvalidRequest
			}
			if key == "environment.name" {
				if err := checkNames(text); err != nil {
					return result, fmt.Errorf("%w: %s", common.ErrInvalidRequest, err)
				}
			}
			environment[strings.TrimPrefix(key, "environment.")] = text
		case "environment.choice", "services.source", "services.template", "build.choice":
			// Apply choices after collecting their fields.
		case "environment.services":
			if values["environment.choice"] != "deploy" {
				continue
			}
			if json.Unmarshal(common.JSON(value), &deploy) != nil {
				return result, common.ErrInvalidRequest
			}
		case "environment.service_names", "service_names":
			if key == "environment.service_names" && values["environment.choice"] != "deploy" {
				continue
			}
			names, err := onboardingCardNames(text)
			if err != nil {
				return result, err
			}
			if key == "environment.service_names" {
				deploy = names
			} else {
				for _, name := range names {
					services = append(services, map[string]any{"name": name})
				}
			}
		default:
			parts := strings.Split(key, ".")
			if len(parts) != 3 || text == "" {
				return result, common.ErrInvalidRequest
			}
			i, err := strconv.Atoi(parts[1])
			if err != nil || i < 0 {
				return result, common.ErrInvalidRequest
			}
			switch parts[0] {
			case "service":
				if i >= len(plan.Draft.Services) || plan.Draft.Services[i].Name == "" || (parts[2] != "source" && parts[2] != "template_id") {
					return result, common.ErrInvalidRequest
				}
				if serviceEdits[i] == nil {
					serviceEdits[i] = map[string]any{"name": plan.Draft.Services[i].Name}
				}
				serviceEdits[i][parts[2]] = text
			case "build":
				if i >= len(plan.Draft.Builds) && (plan.Draft.Builds != nil || i != 0) {
					return result, common.ErrInvalidRequest
				}
				if buildEdits[i] == nil {
					buildEdits[i] = map[string]string{}
				}
				buildEdits[i][parts[2]] = text
			default:
				return result, common.ErrInvalidRequest
			}
		}
	}
	if values["services.source"] == "template" {
		template, _ := values["services.template"].(string)
		template = strings.TrimSpace(template)
		projectType := plan.Draft.ProjectType
		if selected, ok := patch["project_type"].(string); ok {
			projectType = selected
		}
		source := "yaml_template"
		if projectType == "helm" {
			source = "helm_template"
		}
		for _, service := range services {
			if slices.ContainsFunc(plan.Draft.Services, func(existing models.ServiceInput) bool { return existing.Name == service["name"] }) {
				return result, fmt.Errorf("%w: 已在草稿中的服务请单独配置", common.ErrInvalidRequest)
			}
			service["source"] = source
			if template != "" {
				service["template_id"] = template
			}
		}
	}
	for i := range plan.Draft.Services {
		if edit := serviceEdits[i]; edit != nil {
			source := plan.Draft.Services[i].Source
			if chosen, ok := edit["source"].(string); ok {
				source = chosen
			}
			if source != "yaml_template" && source != "helm_template" {
				delete(edit, "template_id")
			}
			services = append(services, edit)
		}
	}
	if values["build.choice"] == "skip" {
		patch["builds"] = []models.BuildInput{}
	} else if len(buildEdits) > 0 || values["build.choice"] == "template" {
		var changes []map[string]any
		for i := range max(1, len(plan.Draft.Builds)) {
			edit := buildEdits[i]
			if len(edit) == 0 && !(i == 0 && values["build.choice"] == "template") {
				continue
			}
			var build models.BuildInput
			if i < len(plan.Draft.Builds) {
				build = plan.Draft.Builds[i]
			}
			change := map[string]any{"name": build.Name}
			var repo models.GitConfig
			if len(build.Repositories) == 1 {
				repo = build.Repositories[0]
			}
			changedRepo := false
			for field, text := range edit {
				switch field {
				case "template_id":
					change[field] = text
					continue
				case "codehost_id":
					id, err := strconv.Atoi(text)
					if err != nil || id <= 0 {
						return result, common.ErrInvalidRequest
					}
					repo.CodehostID = id
				case "owner":
					repo.Owner = text
				case "repo":
					repo.Repo = text
				case "branch":
					repo.Branch = text
				default:
					return result, common.ErrInvalidRequest
				}
				changedRepo = true
			}
			if changedRepo {
				if len(build.Repositories) > 1 {
					return result, common.ErrInvalidRequest
				}
				change["repositories"] = []models.GitConfig{repo}
			}
			changes = append(changes, change)
		}
		patch["builds"] = changes
	}
	switch values["environment.choice"] {
	case "skip":
		patch["skip_environment"], patch["environment"] = true, nil
		environment = nil
	case "empty":
		patch["skip_environment"], environment["services"] = false, []string{}
	case "deploy_all":
		deploy = nil
		seen := map[string]bool{}
		for _, item := range plan.Draft.Services {
			if item.Name != "" {
				deploy = append(deploy, item.Name)
				seen[item.Name] = true
			}
		}
		for _, item := range services {
			name := item["name"].(string)
			if !seen[name] {
				deploy = append(deploy, name)
				seen[name] = true
			}
		}
		fallthrough
	case "deploy":
		if len(deploy) == 0 {
			return result, fmt.Errorf("%w: 请选择要部署的服务", common.ErrInvalidRequest)
		}
		patch["skip_environment"], environment["services"] = false, deploy
	}
	if len(environment) > 0 {
		patch["environment"] = environment
	}
	if len(services) > 0 {
		patch["services"] = services
	}
	err := json.Unmarshal(common.JSON(patch), &result)
	return result, err
}

func onboardingCardNames(text string) ([]string, error) {
	names := strings.FieldsFunc(text, func(r rune) bool {
		return r == '\n' || r == ',' || r == '，' || r == '、'
	})
	if len(names) == 0 || len(names) > 20 {
		return nil, common.ErrInvalidRequest
	}
	seen := map[string]bool{}
	for i, name := range names {
		name = strings.TrimSpace(name)
		if name != strings.ToLower(name) || seen[name] {
			return nil, fmt.Errorf("%w: 服务名称不能重复或包含大写字母", common.ErrInvalidRequest)
		}
		if err := checkNames(name); err != nil {
			return nil, fmt.Errorf("%w: %s", common.ErrInvalidRequest, err)
		}
		names[i], seen[name] = name, true
	}
	return names, nil
}

// Catalog picks contain only IDs and display labels from an already authorized
// lookup. A draft with no candidates can still use the normal text follow-up.
func recordCardCatalogOptions(e *execution, kind string, raw []byte) {
	if !e.UICardsEnabled {
		return
	}
	var options []models.UIOption
	switch kind {
	case "clusters":
		var items []catalogCluster
		if json.Unmarshal(raw, &items) != nil {
			return
		}
		for _, item := range items {
			options = append(options, models.UIOption{Value: item.ID, Label: item.Name})
		}
	case "registries":
		var items []catalogRegistry
		if json.Unmarshal(raw, &items) != nil {
			return
		}
		for _, item := range items {
			options = append(options, models.UIOption{Value: item.ID, Label: strings.TrimRight(item.RegAddr+"/"+item.Namespace, "/")})
		}
	case "codehosts":
		var items []struct {
			ID      int    `json:"id"`
			Alias   string `json:"alias"`
			Address string `json:"address"`
			Type    string `json:"type"`
		}
		if json.Unmarshal(raw, &items) != nil {
			return
		}
		for _, item := range items {
			label := item.Alias
			if label == "" {
				label = item.Address
			}
			if item.ID > 0 && (item.Type == "github" || item.Type == "gitlab") {
				options = append(options, models.UIOption{Value: strconv.Itoa(item.ID), Label: label})
			}
		}
	default:
		return
	}
	selected := options[:0]
	seen := map[string]bool{}
	for _, item := range options {
		if item.Value != "" && item.Label != "" && !seen[item.Value] {
			selected = append(selected, item)
			seen[item.Value] = true
			if len(selected) == 100 {
				break
			}
		}
	}
	if e.UICatalogOptions == nil {
		e.UICatalogOptions = map[string][]models.UIOption{}
	}
	e.UICatalogOptions[kind] = selected
}
