package webhook

import (
	"crypto/hmac"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hashicorp/go-multierror"
	"github.com/koderover/zadig/v2/pkg/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/client/systemconfig"
	rediscache "github.com/koderover/zadig/v2/pkg/tool/cache"
	"github.com/koderover/zadig/v2/pkg/tool/gitee"
	"github.com/koderover/zadig/v2/pkg/tool/giteeprivate"
	"github.com/koderover/zadig/v2/pkg/util"
	"go.uber.org/zap"
)

type privateDelivery struct {
	host int
	key  string
}

func (d *privateDelivery) matches(repo *commonmodels.MainHookRepo) bool {
	if repo == nil {
		return false
	}
	if d == nil {
		return repo.Source != setting.SourceFromGiteePrivate
	}
	return repo.Source == setting.SourceFromGiteePrivate && repo.CodehostID == d.host
}

var deliveryCache = sync.OnceValue(func() *rediscache.RedisCache {
	return rediscache.NewIsolatedRedisCache(config.RedisCommonCacheTokenDB())
})

type deliveryStore interface {
	SetNX(string, string, time.Duration) (bool, error)
	CompareAndDelete(string, string) (bool, error)
}

// Claim each matched rule separately so retrying one failure cannot repeat successful tasks.
func (d *privateDelivery) claim(rule, requestID string) (func(), bool, error) {
	if d == nil {
		return func() {}, true, nil
	}
	return claimDelivery(deliveryCache(), d.key+":"+rule, requestID)
}
func claimDelivery(store deliveryStore, key, requestID string) (func(), bool, error) {
	ok, err := store.SetNX(key, requestID, 24*time.Hour)
	return func() { _, _ = store.CompareAndDelete(key, requestID) }, ok, err
}

func privateHostID(raw string) (int, error) {
	q, err := url.ParseQuery(raw)
	if err != nil {
		return 0, err
	}
	ids, ok := q["codehostID"]
	if !ok {
		return 0, nil
	}
	id, e := strconv.Atoi(ids[0])
	if e != nil || id <= 0 || len(ids) != 1 {
		return 0, fmt.Errorf("invalid codehostID")
	}
	return id, nil
}

func processPrivateGitee(id int, payload []byte, req *http.Request, requestID string, log *zap.SugaredLogger) error {
	secret := giteeprivate.HookSecret(util.GetGitHookSecret(), id)
	if !hmac.Equal([]byte(req.Header.Get("X-Gitee-Token")), []byte(secret)) {
		return fmt.Errorf("invalid Gitee webhook token")
	}
	h, err := systemconfig.New().GetCodeHost(id)
	if err != nil {
		return err
	}
	if h.Type != setting.SourceFromGiteePrivate {
		return fmt.Errorf("invalid Gitee Ultimate provider")
	}
	ev, delivery, err := parsePrivateGitee(h, gitee.HookEventType(req), payload)
	if err != nil || ev == nil {
		return err
	}
	base, err := commonservice.GetSystemServerURL()
	if err != nil {
		return err
	}
	var result *multierror.Error
	if push, ok := ev.(*gitee.PushEvent); ok {
		result = multierror.Append(result, updateServiceTemplateByGiteeEvent(push, id, log), updateYamlTemplateByGiteePush(push, id, log))
	}
	return multierror.Append(result, TriggerTestByGiteeEvent(ev, string(payload), base, requestID, log, delivery), TriggerWorkflowV4ByGiteeEvent(ev, string(payload), base, requestID, log, delivery)).ErrorOrNil()
}

// V8 changes hook_id, fork and timestamp types. Decode only the fields consumed by the matchers.
func parsePrivateGitee(h *systemconfig.CodeHost, kind gitee.EventType, data []byte) (any, *privateDelivery, error) {
	var p struct {
		Action, Ref, After, UUID string
		Deleted                  bool
		IID                      int
		Enterprise               struct{ UUID string }
		Repository               struct {
			FullName string `json:"full_name"`
			HTML     string `json:"html_url"`
			Default  string `json:"default_branch"`
		}
		Pusher, Sender gitee.EventUser
		Commits        []gitee.PushEventCommit
		PR             struct {
			IID        int
			State      string
			User       gitee.EventUser
			Head, Base struct {
				Ref, Sha string
				Repo     struct {
					FullName string `json:"full_name"`
				}
			}
		} `json:"pull_request"`
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, nil, err
	}
	origin, e := url.Parse(h.Address)
	remote, err := url.Parse(p.Repository.HTML)
	name := p.Repository.FullName
	if e != nil || err != nil || remote.Host == "" || remote.User != nil || !strings.EqualFold(origin.Host, remote.Host) || origin.Scheme != remote.Scheme || !strings.HasPrefix(remote.Path, strings.TrimRight(origin.Path, "/")+"/") || !strings.Contains(name, "/") || p.UUID == "" || h.Enterprise != "" && h.Enterprise != p.Enterprise.UUID {
		return nil, nil, fmt.Errorf("invalid Gitee Ultimate origin or payload")
	}
	repo := gitee.EventRepo{FullName: name, PathWithNamespace: name, DefaultBranch: p.Repository.Default}
	d := &privateDelivery{host: h.ID, key: fmt.Sprintf("gitee-ultimate:%d:%s:%s:%s", h.ID, name, kind, p.UUID)}
	switch kind {
	case gitee.EventTypePush:
		if p.Deleted || !strings.HasPrefix(p.Ref, "refs/heads/") || p.After == "" {
			return nil, nil, nil
		}
		return &gitee.PushEvent{Repository: repo, Ref: p.Ref, After: p.After, Pusher: p.Pusher, Commits: p.Commits}, d, nil
	case gitee.EventTypeTagPush:
		if p.Deleted || p.Action != "create" || !strings.HasPrefix(p.Ref, "refs/tags/") {
			return nil, nil, nil
		}
		ev := &gitee.TagPushEvent{Repository: repo, Ref: p.Ref, After: p.After, Sender: p.Sender}
		ev.Project.PathWithNamespace = name
		ev.Project.DefaultBranch = p.Repository.Default
		return ev, d, nil
	case gitee.EventTypeMergeRequest:
		if (p.Action != "open" && p.Action != "update_source_branch") || p.PR.State != "open" {
			return nil, nil, nil
		}
		if p.IID == 0 {
			p.IID = p.PR.IID
		}
		if p.IID <= 0 || p.PR.IID != 0 && p.PR.IID != p.IID || p.PR.Base.Repo.FullName != name || p.PR.Base.Ref == "" || p.PR.Head.Ref == "" || p.PR.Head.Sha == "" || p.PR.Base.Sha == "" {
			return nil, nil, fmt.Errorf("invalid Gitee Ultimate PR")
		}
		pr := &gitee.PullRequestEventPullRequest{Number: p.IID, State: p.PR.State, User: p.PR.User, Head: &gitee.PullRequestEventBase{Ref: p.PR.Head.Ref, Sha: p.PR.Head.Sha}, Base: gitee.PullRequestEventBase{Repo: repo, Ref: p.PR.Base.Ref, Sha: p.PR.Base.Sha}}
		return &gitee.PullRequestEvent{PullRequest: pr, Number: p.IID, Iid: p.IID, Action: p.Action, SourceBranch: pr.Head.Ref, TargetBranch: pr.Base.Ref}, d, nil
	default:
		return nil, nil, fmt.Errorf("unexpected Gitee Ultimate event")
	}
}

func giteeRepoPath(h *commonmodels.MainHookRepo) string {
	if h.Source == setting.SourceFromGiteePrivate {
		return h.GetRepoNamespace() + "/" + h.RepoName
	}
	return h.RepoOwner + "/" + h.RepoName
}
