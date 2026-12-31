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

package gitee

import (
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/client/systemconfig"
	"github.com/koderover/zadig/v2/pkg/tool/gitee"
	"github.com/koderover/zadig/v2/pkg/tool/giteeprivate"
)

type Client struct {
	*gitee.Client
	AccessToken string
	Address     string
}

func NewClient(id int, accessToken, proxyAddress string, enableProxy bool, optionalGiteeAddr string) *Client {
	client := gitee.NewClient(id, optionalGiteeAddr, accessToken, proxyAddress, enableProxy)
	return &Client{
		Client:      client,
		AccessToken: accessToken,
		Address:     optionalGiteeAddr,
	}
}

func Branch(h *systemconfig.CodeHost, owner, name, branch string) (*gitee.Branch, error) {
	if h.Type != setting.SourceFromGiteePrivate {
		c := gitee.NewClient(h.ID, h.Address, h.AccessToken, config.ProxyHTTPSAddr(), h.EnableProxy)
		return c.GetSingleBranch(h.Address, h.AccessToken, owner, name, branch)
	}
	c, err := h.PrivateGitee(config.ProxyHTTPSAddr())
	if err != nil {
		return nil, err
	}
	v, err := c.Branch(giteeprivate.ProjectPath(owner, name), branch)
	if err != nil {
		return nil, err
	}
	out := new(gitee.Branch)
	out.Commit.Sha = v.ID
	out.Commit.Commit.Message = v.Message
	out.Commit.Commit.Author.Name = v.AuthorName
	return out, nil
}
