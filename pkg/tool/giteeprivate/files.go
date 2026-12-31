package giteeprivate

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"strings"
)

type TreeEntry struct {
	Name, Path, Type string
}

func (c *Client) FileTree(project, dir, ref string) ([]TreeEntry, error) {
	dir = strings.Trim(dir, "/")
	q := url.Values{"recursive": {"false"}}
	if ref != "" {
		q.Set("ref", ref)
	}
	if dir != "" && dir != "." {
		if !fs.ValidPath(dir) {
			return nil, fmt.Errorf("invalid Gitee directory")
		}
		q.Set("path", dir)
	}
	var entries []TreeEntry
	err := c.request(context.Background(), "GET", project+"/repository/file_tree", q, nil, &entries)
	return entries, err
}

func (c *Client) RawFile(project, file, ref string) ([]byte, error) {
	file = strings.TrimLeft(file, "/")
	if !fs.ValidPath(file) || file == "." || ref == "" {
		return nil, fmt.Errorf("invalid Gitee file path or ref")
	}
	// Raw files may themselves be JSON, including objects with code and data fields.
	resp, err := c.http.R().SetQueryParam("ref", ref).Get(project + "/repository/files/" + url.PathEscape(file) + "/raw")
	if err != nil {
		return nil, fmt.Errorf("Gitee V8 raw file: %w", err)
	}
	if !resp.IsSuccess() {
		return nil, fmt.Errorf("Gitee V8 raw file: HTTP %d", resp.StatusCode())
	}
	return resp.Body(), nil
}

// Archive downloads a branch directory. Some V8 servers ignore path, so the
// caller must still filter the returned ZIP before importing it.
func (c *Client) Archive(project, dir, branch string) ([]byte, error) {
	q := url.Values{"format": {"zip"}}
	if branch != "" {
		q.Set("ref", "heads/"+strings.TrimPrefix(branch, "refs/heads/"))
	}
	if dir != "" {
		if !fs.ValidPath(dir) || strings.Contains(dir, "\\") {
			return nil, fmt.Errorf("invalid Gitee archive path")
		}
		q.Set("path", dir)
	}
	resp, err := c.http.R().SetQueryParamsFromValues(q).SetDoNotParseResponse(true).Get(project + "/repository/archive")
	if err != nil {
		return nil, fmt.Errorf("Gitee V8 archive: %w", err)
	}
	defer resp.RawBody().Close()
	if !resp.IsSuccess() {
		return nil, fmt.Errorf("Gitee V8 archive: HTTP %d", resp.StatusCode())
	}
	const maxZip = 64 << 20
	data, err := io.ReadAll(io.LimitReader(resp.RawBody(), maxZip+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxZip {
		return nil, fmt.Errorf("Gitee archive exceeds 64 MiB")
	}
	return data, nil
}
