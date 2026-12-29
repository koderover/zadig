package giteeprivate

import (
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/code/client"
	v8 "github.com/koderover/zadig/v2/pkg/tool/giteeprivate"
	"go.uber.org/zap"
)

type Config v8.Config
type Client struct{ *v8.Client }

func (c *Config) Open(_ int, _ *zap.SugaredLogger) (client.CodeHostClient, error) {
	api, err := v8.New(v8.Config(*c), config.ProxyHTTPSAddr())
	if err != nil {
		return nil, err
	}
	return &Client{api}, nil
}
func (c *Client) ListNamespaces(key string) ([]*client.Namespace, error) {
	groups, err := c.Groups(key)
	var out []*client.Namespace
	for _, g := range groups {

		out = append(out, &client.Namespace{Name: g.FullPath, Path: g.FullPath, Kind: client.OrgKind})
	}
	return out, err
}
func (c *Client) ListProjects(o client.ListOpt) ([]*client.Project, error) {
	rows, err := c.Projects(o.Namespace, o.Key)
	if err != nil {
		return nil, err
	}
	if o.PerPage > 0 {
		page := max(o.Page, 1) - 1
		if page > len(rows)/o.PerPage {
			return []*client.Project{}, nil
		}
		rows = rows[page*o.PerPage:]
		rows = rows[:min(len(rows), o.PerPage)]
	}
	out := make([]*client.Project, 0, len(rows))
	for _, p := range rows {
		out = append(out, &client.Project{ID: p.ID, Name: p.Name, RepoID: p.Path, Namespace: o.Namespace, DefaultBranch: p.DefaultBranch})
	}
	return out, nil
}
func (c *Client) ListBranches(o client.ListOpt) ([]*client.Branch, error) {
	rows, err := c.Branches(v8.ProjectPath(o.Namespace, o.ProjectName))
	var out []*client.Branch
	for _, r := range rows {
		out = append(out, &client.Branch{Name: r.Name, Protected: r.Protected})
	}
	return out, err
}
func (c *Client) ListTags(o client.ListOpt) ([]*client.Tag, error) {
	rows, err := c.Tags(v8.ProjectPath(o.Namespace, o.ProjectName))
	var out []*client.Tag
	for _, r := range rows {
		out = append(out, &client.Tag{Name: r.Name, Message: r.Message})
	}
	return out, err
}
func (c *Client) ListPrs(o client.ListOpt) ([]*client.PullRequest, error) {
	rows, err := c.PRs(v8.ProjectPath(o.Namespace, o.ProjectName))
	var out []*client.PullRequest
	for _, r := range rows {
		pr := &client.PullRequest{
			ID: r.IID, Number: r.IID, Title: r.Title, State: r.State,
			User: r.Author.Username, AuthorUsername: r.Author.Username,
			SourceBranch: r.SourceBranch, TargetBranch: r.TargetBranch,
		}
		if r.CreatedAt != nil {
			pr.CreatedAt = r.CreatedAt.Unix()
		}
		if r.UpdatedAt != nil {
			pr.UpdatedAt = r.UpdatedAt.Unix()
		}
		out = append(out, pr)
	}
	return out, err
}
func (c *Client) ListCommits(client.ListOpt) ([]*client.Commit, error) {
	return []*client.Commit{}, nil
}
func (c *Client) IsBranchMerged(o client.BranchMergeCheckOpt) (bool, error) {
	if o.SourceBranch == o.TargetBranch {
		return true, nil
	}
	d, err := c.Compare(v8.ProjectPath(o.Namespace, o.ProjectName), o.TargetBranch, o.SourceBranch)
	return err == nil && len(d.Commits) == 0, err
}
