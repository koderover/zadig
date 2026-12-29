package giteeprivate

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
	"time"

	"github.com/koderover/zadig/v2/pkg/tool/httpclient"
)

type Config struct {
	Address            string `json:"address"`
	PrivateAccessToken string `json:"private_access_token"`
	Enterprise         string `json:"enterprise"`
	EnableProxy        bool   `json:"enable_proxy"`
}

type Client struct{ http *httpclient.Client }

func New(cfg Config, proxy string) (*Client, error) {
	u, err := url.Parse(cfg.Address)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("invalid Gitee Ultimate address")
	}
	if strings.TrimSpace(cfg.PrivateAccessToken) == "" {
		return nil, fmt.Errorf("missing Gitee private token")
	}
	h := httpclient.New(httpclient.SetHostURL(strings.TrimRight(cfg.Address, "/")+"/api/v8"), httpclient.SetClientHeader("Private-Token", cfg.PrivateAccessToken))
	// Never forward a private token to a redirected host.
	h.GetClient().CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if cfg.Enterprise != "" {
		h.SetHeader("enterprise", cfg.Enterprise)
	}
	if cfg.EnableProxy {
		p, e := url.Parse(proxy)
		if e != nil || p.Host == "" || p.Scheme == "" {
			return nil, fmt.Errorf("invalid Gitee proxy")
		}
		h.SetProxy(proxy)
	}
	return &Client{h}, nil
}

func (c *Client) request(ctx context.Context, method, path string, q url.Values, body, out any) error {
	r := c.http.R().SetContext(ctx).SetQueryParamsFromValues(q)
	if body != nil {
		r.SetBody(body)
	}
	resp, err := r.Execute(method, path)
	if err != nil {
		return fmt.Errorf("Gitee V8 %s: %w", method, err)
	}
	if !resp.IsSuccess() {
		return fmt.Errorf("Gitee V8 %s: HTTP %d", method, resp.StatusCode())
	}
	data := bytes.TrimSpace(resp.Body())
	if len(data) > 0 && data[0] == '{' {
		var envelope struct {
			Data json.RawMessage `json:"data"`
			Code int             `json:"code"`
		}
		if err = json.Unmarshal(data, &envelope); err != nil {
			return err
		}
		if envelope.Code != 0 {
			return fmt.Errorf("Gitee V8 error code %d", envelope.Code)
		}
		if envelope.Data != nil {
			data = envelope.Data
			// Gitee V8 returns {"data":null} for empty collections.
			if bytes.Equal(data, []byte("null")) && reflect.Indirect(reflect.ValueOf(out)).Kind() == reflect.Slice {
				data = []byte("[]")
			}
		}
	}
	if out == nil {
		return nil
	}
	if bytes.Equal(data, []byte("null")) {
		return fmt.Errorf("missing Gitee V8 result")
	}
	return json.Unmarshal(data, out)
}

func (c *Client) Validate() error {
	var groups []Group
	return c.request(context.Background(), "GET", "/groups", url.Values{"per_page": {"1"}}, nil, &groups)
}

func ProjectPath(owner, repo string) string { return "/projects/" + url.PathEscape(owner+"/"+repo) }

func list[T any](c *Client, path string, q url.Values) ([]T, error) {
	if q == nil {
		q = url.Values{}
	}
	q.Set("per_page", "100")
	var all []T
	for page := 1; ; page++ {
		q.Set("page", strconv.Itoa(page))
		var rows []T
		if err := c.request(context.Background(), "GET", path, q, nil, &rows); err != nil {
			return nil, err
		}
		all = append(all, rows...)
		if len(rows) < 100 {
			return all, nil
		}
		if page >= 1000 {
			return nil, fmt.Errorf("Gitee pagination limit exceeded")
		}
	}
}

type Group struct {
	ID       int
	FullPath string `json:"full_path"`
	Kind     string `json:"group_type"`
}
type Project struct {
	ID                int
	Name, Path        string
	DefaultBranch     string `json:"default_branch"`
	PathWithNamespace string `json:"path_with_namespace"`
	Namespace         Group
}
type Commit struct {
	ID, Message string
	AuthorName  string `json:"author_name"`
	CreatedAt   string `json:"created_at"`
}
type Ref struct {
	Name, Message string
	Protected     bool
	Commit        Commit
}
type MR struct {
	IID          int
	State, Title string
	SourceBranch string     `json:"source_branch"`
	TargetBranch string     `json:"target_branch"`
	CreatedAt    *time.Time `json:"created_at"`
	UpdatedAt    *time.Time `json:"updated_at"`
	Author       struct {
		Username string `json:"user_name"`
		Name     string
	}
}
type Diff struct {
	Old string `json:"old_path"`
	New string `json:"new_path"`
}
type Comparison struct {
	Commits []Commit
	Diffs   []Diff
	Timeout bool `json:"compare_timeout"`
}

func (c *Client) Groups(keyword string) ([]Group, error) {
	groups, err := list[Group](c, "/groups", url.Values{"group_types": {"Group"}, "search": {keyword}})
	result := groups[:0]
	for _, g := range groups {
		if g.FullPath != "" && !strings.EqualFold(g.Kind, "individual") {
			result = append(result, g)
		}
	}
	return result, err
}
func (c *Client) Projects(namespace, keyword string) ([]Project, error) {
	groups, err := c.Groups("")
	if err != nil {
		return nil, err
	}
	for _, g := range groups {
		if g.FullPath != namespace || g.ID <= 0 {
			continue
		}
		rows, err := list[Project](c, "/projects", url.Values{"namespace_ids": {strconv.Itoa(g.ID)}, "search": {keyword}})
		if err != nil {
			return nil, err
		}
		result := rows[:0]
		for _, p := range rows {
			if p.Namespace.FullPath == namespace || p.PathWithNamespace == namespace+"/"+p.Path || (p.Namespace.FullPath == "" && p.PathWithNamespace == "" && p.Namespace.ID == g.ID) {
				result = append(result, p)
			}
		}
		return result, nil
	}
	return nil, fmt.Errorf("Gitee group %q not found", namespace)
}
func (c *Client) Branches(project string) ([]Ref, error) {
	return list[Ref](c, project+"/repository/branches", url.Values{"with_page": {"true"}})
}
func (c *Client) Tags(project string) ([]Ref, error) {
	return list[Ref](c, project+"/repository/tags", nil)
}
func (c *Client) PRs(project string) ([]MR, error) {
	return list[MR](c, project+"/merge_requests", url.Values{"state": {"opened"}})
}
func (c *Client) Commit(project, sha string) (Commit, error) {
	var v Commit
	err := c.request(context.Background(), "GET", project+"/repository/commits/"+url.PathEscape(sha), nil, nil, &v)
	if err == nil && v.ID == "" {
		err = fmt.Errorf("missing Gitee commit ID")
	}
	return v, err
}
func (c *Client) Branch(project, name string) (Commit, error) {
	var v Ref
	err := c.request(context.Background(), "GET", project+"/repository/branches/"+url.PathEscape(name), nil, nil, &v)
	if err == nil && v.Commit.ID == "" {
		err = fmt.Errorf("missing Gitee branch commit")
	}
	return v.Commit, err
}
func (c *Client) Compare(project, base, head string) (Comparison, error) {
	var v Comparison
	err := c.request(context.Background(), "GET", project+"/repository/commits/compare", url.Values{"from": {base}, "to": {head}}, nil, &v)
	if err == nil && (v.Timeout || v.Commits == nil) {
		err = fmt.Errorf("incomplete Gitee comparison")
	}
	return v, err
}
func (c *Client) PRCommits(project string, iid int) ([]Commit, error) {
	return list[Commit](c, fmt.Sprintf("%s/merge_requests/%d/commits", project, iid), url.Values{"with_page": {"true"}})
}
func (c *Client) Comment(ctx context.Context, project string, iid int, noteID, body string) (string, error) {
	path := fmt.Sprintf("%s/merge_requests/%d/notes", project, iid)
	if noteID != "" {
		if id, e := strconv.Atoi(noteID); e != nil || id <= 0 {
			return "", fmt.Errorf("invalid note ID")
		}
		return noteID, c.request(ctx, "PUT", path+"/"+noteID, nil, map[string]any{"note": map[string]string{"note": body}}, nil)
	}
	var note struct{ ID json.Number }
	err := c.request(ctx, "POST", path, nil, map[string]string{"note": body, "noteable_type": "PullRequest"}, &note)
	if err == nil && note.ID == "" {
		err = fmt.Errorf("missing Gitee note ID")
	}
	return note.ID.String(), err
}

func (c *Client) LatestPRCommit(project string, iid int) (Commit, error) {
	rows, err := c.PRCommits(project, iid)
	if err != nil {
		return Commit{}, err
	}
	var newest time.Time
	var selected Commit
	for _, row := range rows {
		t, e := time.Parse(time.RFC3339, row.CreatedAt)
		if e != nil {
			return Commit{}, e
		}
		if t.After(newest) {
			newest = t
			selected = row
		}
	}
	if selected.ID == "" {
		return Commit{}, fmt.Errorf("no commits for PR %d", iid)
	}
	return selected, nil
}
