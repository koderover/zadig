package gitee

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/27149chen/afero"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/git"
	"github.com/koderover/zadig/v2/pkg/shared/client/systemconfig"
	v8 "github.com/koderover/zadig/v2/pkg/tool/giteeprivate"
	"github.com/koderover/zadig/v2/pkg/util"
	fsutil "github.com/koderover/zadig/v2/pkg/util/fs"
)

type Ultimate struct{ api *v8.Client }

func NewUltimate(ch *systemconfig.CodeHost) (*Ultimate, error) {
	api, err := ch.PrivateGitee(config.ProxyHTTPSAddr())
	if err != nil {
		return nil, err
	}
	return &Ultimate{api}, nil
}

func (c *Ultimate) GetTree(owner, repo, dir, ref string) ([]*git.TreeNode, error) {
	entries, err := c.api.FileTree(v8.ProjectPath(owner, repo), dir, ref)
	if err != nil {
		return nil, err
	}
	nodes := make([]*git.TreeNode, 0, len(entries))
	for _, e := range entries {
		if e.Type != "tree" && e.Type != "blob" {
			continue
		}
		if e.Name == "" || e.Name == "." || e.Name == ".." || strings.Contains(e.Name, "/") || e.Path != path.Join(strings.Trim(dir, "/"), e.Name) {
			return nil, fmt.Errorf("invalid Gitee file tree entry %q", e.Path)
		}
		nodes = append(nodes, &git.TreeNode{Name: e.Name, FullPath: e.Path, IsDir: e.Type == "tree"})
	}
	return nodes, nil
}

func (c *Ultimate) GetFileContent(owner, repo, file, ref string) ([]byte, error) {
	return c.api.RawFile(v8.ProjectPath(owner, repo), file, ref)
}

func (c *Ultimate) GetLatestRepositoryCommit(owner, repo, _, branch string) (*git.RepositoryCommit, error) {
	commit, err := c.api.Branch(v8.ProjectPath(owner, repo), branch)
	if err != nil {
		return nil, err
	}
	return &git.RepositoryCommit{SHA: commit.ID, Message: commit.Message}, nil
}

func (c *Ultimate) GetYAMLContents(owner, repo, file, ref string, isDir, split bool) ([]string, error) {
	var result []string
	read := func(name string) error {
		data, err := c.GetFileContent(owner, repo, name, ref)
		if err != nil {
			return err
		}
		if split {
			result = append(result, util.SplitManifests(string(data))...)
		} else {
			result = append(result, string(data))
		}
		return nil
	}
	if !isDir {
		if err := read(file); err != nil {
			return nil, err
		}
		return result, nil
	}
	nodes, err := c.GetTree(owner, repo, file, ref)
	if err != nil {
		return nil, err
	}
	for _, node := range nodes {
		ext := strings.ToLower(path.Ext(node.Name))
		if node.IsDir || (ext != ".yaml" && ext != ".yml") {
			continue
		}
		if err := read(node.FullPath); err != nil {
			return nil, err
		}
	}
	return result, nil
}

func (c *Ultimate) GetTreeContents(owner, repo, base, ref string) (afero.Fs, error) {
	base = strings.Trim(base, "/")
	if base == "." {
		base = ""
	}
	data, err := c.api.Archive(v8.ProjectPath(owner, repo), base, ref)
	if err != nil {
		return nil, err
	}
	return extractDirectory(data, base)
}

func extractDirectory(data []byte, base string) (afero.Fs, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("invalid Gitee ZIP: %w", err)
	}
	tree := afero.NewMemMapFs()
	var root string
	var count int
	remaining := int64(256 << 20)
	for _, entry := range z.File {
		name := strings.TrimSuffix(entry.Name, "/")
		if !fs.ValidPath(name) || strings.Contains(name, "\\") || name == "." {
			return nil, fmt.Errorf("invalid Gitee ZIP path %q", name)
		}
		prefix, file, _ := strings.Cut(name, "/")
		if root == "" {
			root = prefix
		}
		if root != prefix {
			return nil, fmt.Errorf("multiple roots in Gitee ZIP")
		}
		if entry.FileInfo().IsDir() {
			continue
		}
		if file == "" {
			return nil, fmt.Errorf("missing Gitee ZIP root directory")
		}
		if base != "" && !strings.HasPrefix(file, base+"/") {
			continue
		}
		if !entry.Mode().IsRegular() {
			return nil, fmt.Errorf("unsupported Gitee ZIP entry %q", name)
		}
		count++
		if count > 10000 || entry.UncompressedSize64 > uint64(remaining) {
			return nil, fmt.Errorf("Gitee directory exceeds 10000 files or 256 MiB")
		}
		r, err := entry.Open()
		if err != nil {
			return nil, err
		}
		content, err := io.ReadAll(io.LimitReader(r, remaining+1))
		r.Close()
		if err != nil {
			return nil, err
		}
		remaining -= int64(len(content))
		if remaining < 0 {
			return nil, fmt.Errorf("Gitee directory exceeds 256 MiB")
		}
		dst := fsutil.ShortenFileBase(base, file)
		if ok, err := afero.Exists(tree, dst); err != nil || ok {
			return nil, fmt.Errorf("invalid or duplicate Gitee ZIP entry %q", dst)
		}
		if err := afero.WriteFile(tree, dst, content, 0644); err != nil {
			return nil, err
		}
	}
	if count == 0 {
		return nil, fmt.Errorf("no files in Gitee directory %q", base)
	}
	return tree, nil
}
