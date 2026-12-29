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

package service

import (
	"io/ioutil"
	"os"
	"path"
	"strings"

	"go.uber.org/zap"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/command"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/fs"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/git"
	giteeservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/gitee"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/client/systemconfig"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/util"
)

func GetPublicRepoTree(repoLink, path string, logger *zap.SugaredLogger) ([]*git.TreeNode, error) {
	owner, repo, err := git.ParseOwnerAndRepo(repoLink)
	if err != nil {
		logger.Errorf("Failed to parse link %s, err: %s", repoLink, err)
		return nil, e.ErrListWorkspace.AddErr(err)
	}
	getter, err := fs.GetPublicTreeGetter(repoLink)
	if err != nil {
		logger.Errorf("Failed to get tree getter, err: %s", err)
		return nil, e.ErrListWorkspace.AddErr(err)
	}

	fileInfos, err := getter.GetTree(owner, repo, path, "")
	if err != nil {
		return nil, e.ErrListWorkspace.AddDesc(err.Error())
	}

	return fileInfos, nil
}

func GetRepoTree(codeHostID int, owner, repo, path, branch string, logger *zap.SugaredLogger) ([]*git.TreeNode, error) {
	getter, err := fs.GetTreeGetter(codeHostID)
	if err != nil {
		logger.Errorf("Failed to get tree getter, err: %s", err)
		return nil, e.ErrListWorkspace.AddDesc(err.Error())
	}

	fileInfos, err := getter.GetTree(owner, repo, path, branch)
	if err != nil {
		return nil, e.ErrListWorkspace.AddDesc(err.Error())
	}

	return fileInfos, nil
}

func CleanWorkspace(username, pipelineName string, log *zap.SugaredLogger) error {
	wsPath, err := getWorkspaceBasePath(pipelineName)
	if err != nil {
		return e.ErrCleanWorkspace.AddErr(err)
	}

	log.Infof("user %s requests delete workspace %s", username, wsPath)

	// 清理工作目录
	if err := os.RemoveAll(wsPath); err != nil {
		return e.ErrCleanWorkspace.AddErr(err)
	}

	// 创建工作目录
	if err := os.MkdirAll(wsPath, os.ModePerm); err != nil {
		return e.ErrCleanWorkspace.AddErr(err)
	}

	return nil
}

func getWorkspaceBasePath(pipelineName string) (string, error) {
	pipe, err := commonrepo.NewPipelineColl().Find(&commonrepo.PipelineFindOption{Name: pipelineName})
	if err != nil {
		return "", err
	}

	base := path.Join(config.S3StoragePath(), pipe.Name)

	if exsit, err := util.PathExists(base); !exsit {
		return "", err
	}

	return base, nil
}

func GetWorkspaceFilePath(username, pipelineName, file string, log *zap.SugaredLogger) (string, error) {
	base, err := getWorkspaceBasePath(pipelineName)
	if err != nil {
		return "", e.ErrListWorkspace.AddDesc(err.Error())
	}

	filePath := path.Join(base, file)

	if _, err := os.Stat(filePath); os.IsNotExist(err) {
		return "", err
	}

	return filePath, nil
}

type FileInfo struct {
	// parent path of the file
	Parent string `json:"parent"`
	// base name of the file
	Name string `json:"name"`
	// length in bytes for regular files; system-dependent for others
	Size int64 `json:"size"`
	// file mode bits
	Mode os.FileMode `json:"mode"`
	// modification time
	ModTime int64 `json:"mod_time"`
	// abbreviation for Mode().IsDir()
	IsDir bool `json:"is_dir"`
}

func listUltimateDir(detail *systemconfig.CodeHost, namespace, name, branch, dir string) ([]*FileInfo, error) {
	api, err := giteeservice.NewUltimate(detail)
	if err != nil {
		return nil, err
	}
	nodes, err := api.GetTree(namespace, name, dir, branch)
	if err != nil {
		return nil, err
	}
	files := make([]*FileInfo, 0, len(nodes))
	for _, node := range nodes {
		file := &FileInfo{Parent: dir, Name: node.Name, IsDir: node.IsDir}
		if node.IsDir {
			file.Mode = os.ModeDir
		}
		files = append(files, file)
	}
	return files, nil
}

func GetGitRepoInfo(codehostID int, repoOwner, repoNamespace, repoName, branchName, remoteName, dir string, log *zap.SugaredLogger) ([]*FileInfo, error) {
	fis := make([]*FileInfo, 0)
	if dir == "" {
		dir = "/"
	}

	detail, err := systemconfig.New().GetCodeHost(codehostID)
	if err != nil {
		log.Errorf("GetGitRepoInfo GetCodehostDetail err:%s", err)
		return fis, e.ErrListRepoDir.AddDesc(err.Error())
	}
	if detail.Type == setting.SourceFromGiteePrivate {
		if repoNamespace == "" {
			repoNamespace = repoOwner
		}
		files, err := listUltimateDir(detail, repoNamespace, repoName, branchName, dir)
		if err != nil {
			return fis, e.ErrListRepoDir.AddDesc(err.Error())
		}
		return files, nil
	}
	base := path.Join(config.S3StoragePath(), strings.ReplaceAll(repoName, "/", "-"))
	if err := os.RemoveAll(base); err != nil {
		log.Warnf("dir remove err:%s", err)
	}
	err = command.RunGitCmds(detail, repoOwner, repoNamespace, repoName, branchName, remoteName)
	if err != nil {
		log.Errorf("GetGitRepoInfo runGitCmds err:%s", err)
		return fis, e.ErrListRepoDir.AddDesc(err.Error())
	}
	files, err := ioutil.ReadDir(path.Join(base, dir))
	if err != nil {
		return fis, e.ErrListRepoDir.AddDesc(err.Error())
	}

	for _, file := range files {
		if file.Name() == ".git" && file.IsDir() {
			continue
		}
		fi := &FileInfo{
			Parent:  dir,
			Name:    file.Name(),
			Size:    file.Size(),
			Mode:    file.Mode(),
			ModTime: file.ModTime().Unix(),
			IsDir:   file.IsDir(),
		}

		fis = append(fis, fi)
	}
	return fis, nil
}

type CodehostFileInfo struct {
	Name     string `json:"name"`
	Size     int    `json:"size"`
	IsDir    bool   `json:"is_dir"`
	FullPath string `json:"full_path"`
}

func GetContents(codeHostID int, owner, repo, path, branch string, isDir bool, logger *zap.SugaredLogger) (string, error) {
	getter, err := fs.GetTreeGetter(codeHostID)
	if err != nil {
		logger.Errorf("Failed to get tree getter, err: %s", err)
		return "", e.ErrListWorkspace.AddDesc(err.Error())
	}

	yamlInfos, err := getter.GetYAMLContents(owner, repo, path, branch, isDir, false)
	if err != nil {
		return "", e.ErrListWorkspace.AddDesc(err.Error())
	}

	return util.CombineManifests(yamlInfos), nil
}
