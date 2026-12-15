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
package service

import (
	"fmt"
	"sync"

	"go.uber.org/zap"
	"golang.org/x/sync/singleflight"

	codeservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/code/service"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	templatemodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models/template"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	fsservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/fs"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/tool/log"
	yamlutil "github.com/koderover/zadig/v2/pkg/util/yaml"
)

func GetLatestValuesSourceCommit(repoConfig *RepoConfig, log *zap.SugaredLogger) (*commonmodels.Commit, error) {
	if repoConfig == nil || repoConfig.CodehostID == 0 || repoConfig.Repo == "" || repoConfig.Branch == "" {
		return nil, nil
	}
	namespace := repoConfig.Namespace
	if namespace == "" {
		namespace = repoConfig.Owner
	}
	commits, err := codeservice.CodeHostListCommits(repoConfig.CodehostID, repoConfig.Repo, namespace, repoConfig.Branch, 1, 1, log)
	if err != nil {
		return nil, err
	}
	if len(commits) == 0 {
		return nil, nil
	}
	return &commonmodels.Commit{
		SHA:     commits[0].ID,
		Message: commits[0].Message,
	}, nil
}

func PopulateValuesSourceCommit(valuesData *ValuesDataArgs, log *zap.SugaredLogger) error {
	if valuesData == nil || valuesData.GitRepoConfig == nil || valuesData.Commit != nil {
		return nil
	}
	commit, err := GetLatestValuesSourceCommit(valuesData.GitRepoConfig, log)
	if err != nil {
		return err
	}
	valuesData.Commit = commit
	return nil
}

func RefreshYamlSourceCommit(yamlData *templatemodels.CustomYaml, log *zap.SugaredLogger) error {
	if yamlData == nil || !fromGitRepo(yamlData.Source) || yamlData.SourceDetail == nil {
		return nil
	}
	sourceDetail, err := UnMarshalSourceDetail(yamlData.SourceDetail)
	if err != nil {
		return err
	}
	if sourceDetail.GitRepoConfig == nil {
		return nil
	}
	commit, err := GetLatestValuesSourceCommit(&RepoConfig{
		CodehostID: sourceDetail.GitRepoConfig.CodehostID,
		Owner:      sourceDetail.GitRepoConfig.Owner,
		Namespace:  sourceDetail.GitRepoConfig.Namespace,
		Repo:       sourceDetail.GitRepoConfig.Repo,
		Branch:     sourceDetail.GitRepoConfig.Branch,
	}, log)
	if err != nil {
		return err
	}
	sourceDetail.Commit = commit
	yamlData.SourceDetail = sourceDetail
	return nil
}

// YamlSourceCache deduplicates identical Git file / VariableSet fetches within a single sync pass.
type YamlSourceCache struct {
	mu     sync.Mutex
	values map[string]string
	sf     singleflight.Group
}

func NewYamlSourceCache() *YamlSourceCache {
	return &YamlSourceCache{
		values: make(map[string]string),
	}
}

func (c *YamlSourceCache) getOrLoad(key string, loader func() (string, error)) (string, error) {
	if c == nil {
		return loader()
	}
	c.mu.Lock()
	if val, ok := c.values[key]; ok {
		c.mu.Unlock()
		return val, nil
	}
	c.mu.Unlock()

	v, err, _ := c.sf.Do(key, func() (interface{}, error) {
		val, err := loader()
		if err != nil {
			return "", err
		}
		c.mu.Lock()
		c.values[key] = val
		c.mu.Unlock()
		return val, nil
	})
	if err != nil {
		return "", err
	}
	return v.(string), nil
}

func SyncYamlFromSource(yamlData *templatemodels.CustomYaml, curValue string, originValue string) (bool, string, error) {
	return SyncYamlFromSourceWithCache(yamlData, curValue, originValue, nil)
}

func SyncYamlFromSourceWithCache(yamlData *templatemodels.CustomYaml, curValue string, originValue string, cache *YamlSourceCache) (bool, string, error) {
	if yamlData == nil || !yamlData.AutoSync {
		return false, "", nil
	}
	if yamlData.Source == setting.SourceFromVariableSet {
		return syncYamlFromVariableSet(yamlData, curValue, cache)
	}
	return syncYamlFromGit(yamlData, curValue, originValue, cache)
}

func LoadYamlFromSource(yamlData *templatemodels.CustomYaml) (string, bool, error) {
	if yamlData == nil {
		return "", false, nil
	}
	if yamlData.Source == setting.SourceFromVariableSet {
		if yamlData.SourceID == "" {
			return "", false, nil
		}
		variableSet, err := commonrepo.NewVariableSetColl().Find(&commonrepo.VariableSetFindOption{
			ID: yamlData.SourceID,
		})
		if err != nil {
			return "", false, err
		}
		return variableSet.VariableYaml, true, nil
	}
	if !fromGitRepo(yamlData.Source) || yamlData.SourceDetail == nil {
		return "", false, nil
	}
	sourceDetail, err := UnMarshalSourceDetail(yamlData.SourceDetail)
	if err != nil {
		return "", false, err
	}
	if sourceDetail.GitRepoConfig == nil {
		log.Warnf("git repo config is nil")
		return "", false, nil
	}
	repoConfig := sourceDetail.GitRepoConfig

	valuesYAML, err := fsservice.DownloadFileFromSource(&fsservice.DownloadFromSourceArgs{
		CodehostID: repoConfig.CodehostID,
		Namespace:  repoConfig.Namespace,
		Owner:      repoConfig.Owner,
		Repo:       repoConfig.Repo,
		Path:       sourceDetail.LoadPath,
		Branch:     repoConfig.Branch,
	})
	if err != nil {
		return "", false, err
	}
	return string(valuesYAML), true, nil
}

func syncYamlFromVariableSet(yamlData *templatemodels.CustomYaml, curValue string, cache *YamlSourceCache) (bool, string, error) {
	if yamlData.Source != setting.SourceFromVariableSet {
		return false, "", nil
	}
	variableYaml, err := cache.getOrLoad("vs:"+yamlData.SourceID, func() (string, error) {
		variableSet, err := commonrepo.NewVariableSetColl().Find(&commonrepo.VariableSetFindOption{
			ID: yamlData.SourceID,
		})
		if err != nil {
			return "", err
		}
		return variableSet.VariableYaml, nil
	})
	if err != nil {
		return false, "", err
	}
	equal, err := yamlutil.Equal(variableYaml, curValue)
	if err != nil || equal {
		return false, "", err
	}
	return true, variableYaml, nil
}

func syncYamlFromGit(yamlData *templatemodels.CustomYaml, curValue string, originValue string, cache *YamlSourceCache) (bool, string, error) {
	if !fromGitRepo(yamlData.Source) {
		return false, "", nil
	}
	sourceDetail, err := UnMarshalSourceDetail(yamlData.SourceDetail)
	if err != nil {
		return false, "", err
	}
	if sourceDetail.GitRepoConfig == nil {
		log.Warnf("git repo config is nil")
		return false, "", nil
	}
	repoConfig := sourceDetail.GitRepoConfig

	cacheKey := fmt.Sprintf("git:%d/%s/%s/%s/%s/%s",
		repoConfig.CodehostID, repoConfig.Namespace, repoConfig.Owner, repoConfig.Repo, repoConfig.Branch, sourceDetail.LoadPath)
	valuesYAML, err := cache.getOrLoad(cacheKey, func() (string, error) {
		b, err := fsservice.DownloadFileFromSource(&fsservice.DownloadFromSourceArgs{
			CodehostID: repoConfig.CodehostID,
			Namespace:  repoConfig.Namespace,
			Owner:      repoConfig.Owner,
			Repo:       repoConfig.Repo,
			Path:       sourceDetail.LoadPath,
			Branch:     repoConfig.Branch,
		})
		if err != nil {
			return "", err
		}
		return string(b), nil
	})
	if err != nil {
		return false, "", err
	}
	equal, err := yamlutil.Equal(valuesYAML, originValue)
	if err != nil || equal {
		return false, valuesYAML, err
	}
	return true, valuesYAML, nil
}

func fromGitRepo(source string) bool {
	if source == "" {
		return true
	}
	if source == setting.SourceFromGitRepo {
		return true
	}
	return false
}
