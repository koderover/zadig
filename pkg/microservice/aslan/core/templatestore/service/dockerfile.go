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
	"strings"

	dockerfileinstructions "github.com/moby/buildkit/frontend/dockerfile/instructions"
	"github.com/moby/buildkit/frontend/dockerfile/parser"
	"go.uber.org/zap"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/template"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
)

func CreateDockerfileTemplate(template *template.DockerfileTemplate, logger *zap.SugaredLogger) error {
	err := commonrepo.NewDockerfileTemplateColl().Create(&commonmodels.DockerfileTemplate{
		Name:    template.Name,
		Content: template.Content,
	})
	if err != nil {
		logger.Errorf("create dockerfile template error: %s", err)
	}
	return err
}

func UpdateDockerfileTemplate(id string, template *template.DockerfileTemplate, logger *zap.SugaredLogger) error {
	err := commonrepo.NewDockerfileTemplateColl().Update(
		id,
		&commonmodels.DockerfileTemplate{
			Name:    template.Name,
			Content: template.Content,
		},
	)
	if err != nil {
		logger.Errorf("update dockerfile template error: %s", err)
	}
	return err
}

func ListDockerfileTemplate(pageNum, pageSize int, logger *zap.SugaredLogger) ([]*template.DockerfileListObject, int, error) {
	resp := make([]*template.DockerfileListObject, 0)
	templateList, total, err := commonrepo.NewDockerfileTemplateColl().List(pageNum, pageSize)
	if err != nil {
		logger.Errorf("list dockerfile template error: %s", err)
		return resp, 0, err
	}
	for _, obj := range templateList {
		resp = append(resp, &template.DockerfileListObject{
			ID:   obj.ID.Hex(),
			Name: obj.Name,
		})
	}
	return resp, total, err
}

func DeleteDockerfileTemplate(id string, logger *zap.SugaredLogger) error {
	ref, err := commonrepo.NewBuildColl().GetDockerfileTemplateReference(id)
	if err != nil {
		logger.Errorf("Failed to get build reference for template id: %s, the error is: %s", id, err)
		return err
	}
	if len(ref) > 0 {
		return e.NewWithDesc(e.ErrDeleteTemplate, "模板正在被项目构建使用，请先解除引用后再删除")
	}
	buildTemplateReferences, err := commonrepo.NewBuildTemplateColl().GetDockerfileTemplateReference(id)
	if err != nil {
		logger.Errorf("Failed to get build template reference for dockerfile template id: %s, the error is: %s", id, err)
		return err
	}
	if len(buildTemplateReferences) > 0 {
		return e.NewWithDesc(e.ErrDeleteTemplate, "模板正在被构建模板使用，请先解除引用后再删除")
	}
	err = commonrepo.NewDockerfileTemplateColl().DeleteByID(id)
	if err != nil {
		logger.Errorf("Failed to delete dockerfile template of id: %s, the error is: %s", id, err)
	}
	return err
}

func GetDockerfileTemplateReference(id string, logger *zap.SugaredLogger) ([]*template.BuildReference, error) {
	ret := make([]*template.BuildReference, 0)
	referenceList, err := commonrepo.NewBuildColl().GetDockerfileTemplateReference(id)
	if err != nil {
		logger.Errorf("Failed to get build reference for dockerfile template id: %s, the error is: %s", id, err)
		return ret, err
	}
	for _, reference := range referenceList {
		ret = append(ret, &template.BuildReference{
			BuildName:   reference.Name,
			ProjectName: reference.ProductName,
		})
	}
	return ret, nil
}

func ValidateDockerfileTemplate(template string, _ *zap.SugaredLogger) error {
	// some dockerfile validation stuff
	reader := strings.NewReader(template)
	result, err := parser.Parse(reader)
	if err != nil {
		return err
	}
	_, _, err = dockerfileinstructions.Parse(result.AST, nil)
	if err != nil {
		return err
	}
	return nil
}
