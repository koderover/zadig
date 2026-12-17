/*
Copyright 2026 The KodeRover Authors.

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
	"testing"

	"github.com/google/go-github/v35/github"
	"github.com/stretchr/testify/require"
	"github.com/xanzy/go-gitlab"
	"go.uber.org/zap"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
)

func TestIsGitlabBranchDeletionPushEvent(t *testing.T) {
	require.False(t, isGitlabBranchDeletionPushEvent(nil))
	require.False(t, isGitlabBranchDeletionPushEvent(&gitlab.PushEvent{After: ""}))
	require.True(t, isGitlabBranchDeletionPushEvent(&gitlab.PushEvent{
		Before: "1234567890abcdef1234567890abcdef12345678",
		After:  "0000000000000000000000000000000000000000",
	}))
	require.True(t, isGitlabBranchDeletionPushEvent(&gitlab.PushEvent{
		Before: "1234567890abcdef1234567890abcdef12345678",
		After:  "0000000000000000000000000000000000000000000000000000000000000000",
	}))
	require.False(t, isGitlabBranchDeletionPushEvent(&gitlab.PushEvent{
		Before: "0000000000000000000000000000000000000000",
		After:  "1234567890abcdef1234567890abcdef12345678",
	}))
}

func TestIsGithubBranchDeletionPushEvent(t *testing.T) {
	deleted := true
	notDeleted := false
	zeroSHA := "0000000000000000000000000000000000000000"
	realSHA := "abcdef1234567890abcdef1234567890abcdef12"

	require.False(t, isGithubBranchDeletionPushEvent(nil))
	require.True(t, isGithubBranchDeletionPushEvent(&github.PushEvent{Deleted: &deleted}))
	require.True(t, isGithubBranchDeletionPushEvent(&github.PushEvent{Deleted: &notDeleted, After: &zeroSHA}))
	require.False(t, isGithubBranchDeletionPushEvent(&github.PushEvent{Deleted: &notDeleted, After: &realSHA}))
}

func TestGitlabPushFastSkipOnEmptyDiffs(t *testing.T) {
	logger := zap.NewNop().Sugar()
	// Returning nil immediately without touching MongoDB proves the fast-skip path executes.
	require.NoError(t, updateServiceTemplateByPushEvent("refs/heads/main", nil, "group/repo", logger))
	require.NoError(t, updateServiceTemplateValuesByPushEvent("refs/heads/main", nil, "group/repo", logger))
}

func TestGithubPushFastSkipOnBranchDeleteOrEmptyDiffs(t *testing.T) {
	logger := zap.NewNop().Sugar()
	deleted := true
	realSHA := "abcdef1234567890abcdef1234567890abcdef12"

	require.NoError(t, updateServiceTemplateByGithubPush(&github.PushEvent{Deleted: &deleted}, logger))
	require.NoError(t, updateServiceTemplateHelmValuesByGithubPush(&github.PushEvent{Deleted: &deleted}, logger))
	require.NoError(t, updateServiceTemplateByGithubPush(&github.PushEvent{After: &realSHA}, logger))
	require.NoError(t, updateServiceTemplateHelmValuesByGithubPush(&github.PushEvent{After: &realSHA}, logger))
}

func TestGitlabMatchersIgnoreBranchDeletionPushEvent(t *testing.T) {
	logger := zap.NewNop().Sugar()
	deleteEv := &gitlab.PushEvent{
		Ref:    "refs/heads/feature-old",
		Before: "1234567890abcdef1234567890abcdef12345678",
		After:  "0000000000000000000000000000000000000000",
	}
	deleteEv.Project.PathWithNamespace = "group/repo"

	hookRepo := &commonmodels.MainHookRepo{
		RepoOwner: "group",
		RepoName:  "repo",
		Branch:    "feature-old",
		Events:    []config.HookEventType{config.HookEventPush},
	}

	matched, err := (&gitlabPushEventMatcherForWorkflowV4{log: logger, event: deleteEv}).Match(hookRepo)
	require.NoError(t, err)
	require.False(t, matched)

	matched, err = (&gitlabPushEventMatcher{log: logger, event: deleteEv}).Match(hookRepo)
	require.NoError(t, err)
	require.False(t, matched)

	matched, err = (&gitlabPushEventMatcherForTesting{log: logger, event: deleteEv}).Match(hookRepo)
	require.NoError(t, err)
	require.False(t, matched)

	matched, err = (&gitlabPushEventMatcherForScanning{log: logger, event: deleteEv}).Match(&commonmodels.ScanningHook{
		RepoOwner: "group",
		RepoName:  "repo",
		Branch:    "feature-old",
		Events:    []config.HookEventType{config.HookEventPush},
	})
	require.NoError(t, err)
	require.False(t, matched)
}
