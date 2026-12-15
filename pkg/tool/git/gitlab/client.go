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

package gitlab

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/xanzy/go-gitlab"
	"golang.org/x/time/rate"

	"github.com/koderover/zadig/v2/pkg/tool/httpclient"
)

// TODO: LOU: unify the github/gitlab helpers

type listFunc func(options *gitlab.ListOptions) ([]interface{}, *gitlab.Response, error)

type ListOptions struct {
	// Page number of the results to fetch. Default: 1
	Page int
	// Results per page (max 100). Default: 30
	PerPage int

	// NoPaginated indicates if we need to fetch all result or just one page. True means fetching just one page
	NoPaginated bool

	MatchBranches bool
}

type Client struct {
	*gitlab.Client
	httpClient *http.Client
}

func (c *Client) CloseIdleConnections() {
	if c.httpClient != nil {
		c.httpClient.CloseIdleConnections()
	}
}

func NewClient(id int, address, accessToken, proxyAddr string, enableProxy bool, skipTLS bool) (*Client, error) {
	return NewClientWithContext(context.Background(), id, address, accessToken, proxyAddr, enableProxy, skipTLS)
}

func NewClientWithContext(ctx context.Context, id int, address, accessToken, proxyAddr string, enableProxy, skipTLS bool, extraOptions ...gitlab.ClientOptionFunc) (*Client, error) {
	client, err := newHTTPClient(proxyAddr, enableProxy, skipTLS)
	if err != nil {
		return nil, err
	}

	token, err := UpdateGitlabTokenWithContext(ctx, id, accessToken, skipTLS)
	if err != nil {
		return nil, fmt.Errorf("failed to refresh gitlab token, err: %s", err)
	}

	clientOptions := append([]gitlab.ClientOptionFunc{gitlab.WithBaseURL(address), gitlab.WithHTTPClient(client)}, extraOptions...)
	// Skip go-gitlab's default configureLimiter() probe ("GET /api/v4/") on every new client.
	// Appending after extraOptions lets callers override the limiter when needed.
	clientOptions = append(clientOptions, gitlab.WithCustomLimiter(rate.NewLimiter(rate.Inf, 0)))
	cli, err := gitlab.NewOAuthClient(token, clientOptions...)
	if err != nil {
		return nil, fmt.Errorf("failed to create gitlab client, err: %s", err)
	}

	return &Client{Client: cli, httpClient: client}, nil
}

// NewAccessTokenClient creates a client authenticated by a personal, group or project access token.
// Unlike NewClient, it never refreshes the codehost OAuth token.
func NewAccessTokenClient(address, accessToken, proxyAddr string, enableProxy bool, skipTLS bool) (*Client, error) {
	client, err := newHTTPClient(proxyAddr, enableProxy, skipTLS)
	if err != nil {
		return nil, err
	}

	cli, err := gitlab.NewClient(
		accessToken,
		gitlab.WithBaseURL(address),
		gitlab.WithHTTPClient(client),
		gitlab.WithCustomLimiter(rate.NewLimiter(rate.Inf, 0)),
	)
	if err != nil {
		return nil, fmt.Errorf("failed to create gitlab client, err: %s", err)
	}

	return &Client{Client: cli, httpClient: client}, nil
}

// NewOAuthTokenClient uses the supplied OAuth token without refreshing or persisting it.
func NewOAuthTokenClient(address, token, proxyAddr string, enableProxy, skipTLS bool) (*Client, error) {
	client, err := newHTTPClient(proxyAddr, enableProxy, skipTLS)
	if err != nil {
		return nil, err
	}
	cli, err := gitlab.NewOAuthClient(
		token,
		gitlab.WithBaseURL(address),
		gitlab.WithHTTPClient(client),
		gitlab.WithCustomLimiter(rate.NewLimiter(rate.Inf, 0)),
	)
	if err != nil {
		return nil, err
	}
	return &Client{Client: cli, httpClient: client}, nil
}

func newHTTPClient(proxyAddr string, enableProxy bool, skipTLS bool) (*http.Client, error) {
	transport := &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: skipTLS}}
	if enableProxy {
		proxyURL, err := url.Parse(proxyAddr)
		if err != nil {
			return nil, err
		}
		transport.Proxy = http.ProxyURL(proxyURL)
	}
	return &http.Client{Transport: transport}, nil
}

func generateProjectName(owner, repo string) string {
	return fmt.Sprintf("%s/%s", owner, repo)
}

func paginated(f listFunc, opts *ListOptions) ([]interface{}, *gitlab.Response, error) {
	if opts == nil {
		opts = &ListOptions{}
	}
	if opts.Page == 0 {
		opts.Page = 1
	}
	if opts.PerPage == 0 {
		opts.PerPage = 100
	}
	ghOpts := &gitlab.ListOptions{Page: opts.Page, PerPage: opts.PerPage}

	if opts.NoPaginated {
		return f(ghOpts)
	}

	var all, result []interface{}
	var response *gitlab.Response
	var err error

	for ghOpts.Page > 0 {
		result, response, err = f(ghOpts)
		err = wrapError(response, err)
		if err != nil {
			return nil, response, err
		}

		all = append(all, result...)
		ghOpts.Page = response.NextPage
	}

	return all, response, err
}

func wrap(obj interface{}, res *gitlab.Response, err error) (interface{}, error) {
	return obj, wrapError(res, err)
}

func wrapError(res *gitlab.Response, err error) error {
	if res == nil && err != nil {
		return err
	}

	if res.StatusCode > 399 {
		body, _ := io.ReadAll(res.Body)
		return httpclient.NewGenericServerResponse(res.StatusCode, res.Request.Method, string(body))
	}
	return nil
}
