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
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	sysconfig "github.com/koderover/zadig/v2/pkg/microservice/systemconfig/config"
	"github.com/koderover/zadig/v2/pkg/tool/giteeprivate"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go.mongodb.org/mongo-driver/mongo"
	"go.uber.org/zap"
	gossh "golang.org/x/crypto/ssh"
	"golang.org/x/oauth2"

	zadigconfig "github.com/koderover/zadig/v2/pkg/config"
	"github.com/koderover/zadig/v2/pkg/microservice/systemconfig/core/codehost/internal/oauth"
	"github.com/koderover/zadig/v2/pkg/microservice/systemconfig/core/codehost/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/systemconfig/core/codehost/repository/mongodb"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/shared/client/aslan"
	internalhandler "github.com/koderover/zadig/v2/pkg/shared/handler"
	"github.com/koderover/zadig/v2/pkg/tool/crypto"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/types"
)

const callback = "/api/directory/codehosts/callback"

func CreateSystemCodeHost(codehost *models.CodeHost, _ *zap.SugaredLogger) (*models.CodeHost, error) {
	if codehost.Type == setting.SourceFromGiteePrivate {
		if err := PrepareGiteePrivate(codehost, nil); err != nil {
			return nil, err
		}
	}
	if codehost.Type == types.ProviderOther {
		codehost.IsReady = "2"
	}
	if codehost.Type == types.ProviderGerrit {
		codehost.IsReady = "2"
		codehost.AccessToken = base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("%s:%s", codehost.Username, codehost.Password)))
	}
	if codehost.Type == types.ProviderPerforce {
		codehost.IsReady = "2"
	}

	if codehost.Alias != "" {
		if _, err := mongodb.NewCodehostColl().GetSystemCodeHostByAlias(codehost.Alias); err == nil {
			return nil, fmt.Errorf("alias cannot have the same name")
		}
	}

	codehost.IntegrationLevel = setting.IntegrationLevelSystem
	if err := ValidateCodeHostBot(codehost); err != nil {
		return nil, err
	}

	codehost.CreatedAt = time.Now().Unix()
	codehost.UpdatedAt = time.Now().Unix()

	list, err := mongodb.NewCodehostColl().CodeHostList()
	if err != nil {
		return nil, err
	}
	codehost.ID = len(list) + 1
	return mongodb.NewCodehostColl().AddSystemCodeHost(codehost)
}

func EncypteCodeHost(encryptedKey string, codeHosts []*models.CodeHost, log *zap.SugaredLogger) ([]*models.CodeHost, error) {
	aesKey, err := aslan.New(zadigconfig.AslanServiceAddress()).GetTextFromEncryptedKey(encryptedKey)
	if err != nil {
		log.Errorf("ListCodeHost GetTextFromEncryptedKey error:%s", err)
		return nil, err
	}
	var result []*models.CodeHost
	for _, codeHost := range codeHosts {
		if len(codeHost.Password) > 0 {
			codeHost.Password, err = crypto.AesEncryptByKey(codeHost.Password, aesKey.PlainText)
			if err != nil {
				log.Errorf("ListCodeHost AesEncryptByKey error:%s", err)
				return nil, err
			}
		}
		if len(codeHost.ClientSecret) > 0 {
			codeHost.ClientSecret, err = crypto.AesEncryptByKey(codeHost.ClientSecret, aesKey.PlainText)
			if err != nil {
				log.Errorf("ListCodeHost AesEncryptByKey error:%s", err)
				return nil, err
			}
		}
		if len(codeHost.SSHKey) > 0 {
			codeHost.SSHKey, err = crypto.AesEncryptByKey(codeHost.SSHKey, aesKey.PlainText)
			if err != nil {
				log.Errorf("ListCodeHost AesEncryptByKey error:%s", err)
				return nil, err
			}
		}

		if len(codeHost.PrivateAccessToken) > 0 {
			codeHost.PrivateAccessToken, err = crypto.AesEncryptByKey(codeHost.PrivateAccessToken, aesKey.PlainText)
			if err != nil {
				log.Errorf("ListCodeHost AesEncryptByKey error:%s", err)
				return nil, err
			}
		}

		if bot := codeHost.AdvancedConfig.GetGitLabBot(); bot != nil {
			bot.Token, err = crypto.AesEncryptByKey(bot.Token, aesKey.PlainText)
			if err != nil {
				return nil, err
			}
		}
		if bot := codeHost.AdvancedConfig.GetGitHubBot(); bot != nil {
			bot.PrivateKey, err = crypto.AesEncryptByKey(bot.PrivateKey, aesKey.PlainText)
			if err != nil {
				return nil, err
			}
		}
		result = append(result, codeHost)
	}
	return result, nil
}

func ListInternal(address, owner, source string, _ *zap.SugaredLogger) ([]*models.CodeHost, error) {
	return mongodb.NewCodehostColl().List(&mongodb.ListArgs{
		Address: address,
		Owner:   owner,
		Source:  source,
	})
}

func SystemList(encryptedKey, address, owner, source string, log *zap.SugaredLogger) ([]*models.CodeHost, error) {
	codeHosts, err := mongodb.NewCodehostColl().List(&mongodb.ListArgs{
		IntegrationLevel: setting.IntegrationLevelSystem,
		Address:          address,
		Owner:            owner,
		Source:           source,
	})
	if err != nil {
		log.Errorf("ListCodeHost error:%s", err)
		return nil, err
	}
	return EncypteCodeHost(encryptedKey, codeHosts, log)
}

func DeleteCodeHost(id int, _ *zap.SugaredLogger) error {
	return mongodb.NewCodehostColl().DeleteSystemCodeHostByID(id)
}

func UpdateCodeHost(host *models.CodeHost, _ *zap.SugaredLogger) (*models.CodeHost, error) {
	if host.Type == setting.SourceFromGerrit {
		host.AccessToken = base64.StdEncoding.EncodeToString([]byte(fmt.Sprintf("%s:%s", host.Username, host.Password)))
	}

	oldCodeHost, err := mongodb.NewCodehostColl().GetCodeHostByID(host.ID, false)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, e.ErrNotFound.AddDesc(fmt.Sprintf("代码源 %d 不存在", host.ID))
		}
		return nil, err
	}
	if oldCodeHost.Type != host.Type && (oldCodeHost.Type == setting.SourceFromGiteePrivate || host.Type == setting.SourceFromGiteePrivate) {
		return nil, fmt.Errorf("cannot change Gitee Ultimate provider type")
	}
	if host.Type == setting.SourceFromGiteePrivate {
		if err := PrepareGiteePrivate(host, oldCodeHost); err != nil {
			return nil, err
		}
	}
	if host.Alias != "" && host.Alias != oldCodeHost.Alias {
		if _, err := mongodb.NewCodehostColl().GetSystemCodeHostByAlias(host.Alias); err == nil {
			return nil, fmt.Errorf("alias cannot have the same name")
		}
	}

	host.IntegrationLevel = oldCodeHost.IntegrationLevel
	if err := ValidateCodeHostBot(host); err != nil {
		return nil, err
	}
	return mongodb.NewCodehostColl().UpdateCodeHost(host)
}

func UpdateCodeHostToken(host *models.CodeHost, _ *zap.SugaredLogger) (*models.CodeHost, error) {
	return mongodb.NewCodehostColl().UpdateCodeHostToken(host)
}

func GetCodeHost(id int, ignoreDelete bool, _ *zap.SugaredLogger, contexts ...context.Context) (*models.CodeHost, error) {
	return mongodb.NewCodehostColl().GetCodeHostByID(id, ignoreDelete, contexts...)
}

func GetEncryptedCodeHost(id int, ignoreDelete bool, encryptedKey string, log *zap.SugaredLogger) (*models.CodeHost, error) {
	codeHost, err := GetCodeHost(id, ignoreDelete, log)
	if err != nil {
		if errors.Is(err, mongo.ErrNoDocuments) {
			return nil, e.ErrNotFound.AddDesc(fmt.Sprintf("代码源 %d 不存在", id))
		}
		return nil, err
	}
	resp, err := EncypteCodeHost(encryptedKey, []*models.CodeHost{codeHost}, log)
	if err != nil {
		return nil, err
	}
	if len(resp) == 0 {
		return nil, nil
	}
	return resp[0], nil
}

func GetCodeHostByAlias(alias string) (*models.CodeHost, error) {
	return mongodb.NewCodehostColl().GetCodeHostByAlias(alias)
}

type state struct {
	CodeHostID  int    `json:"code_host_id"`
	RedirectURL string `json:"redirect_url"`
}

func parseCodeHostRedirectURL(rawURL string) (*url.URL, error) {
	systemAddress := zadigconfig.SystemAddress()
	if !strings.Contains(systemAddress, "://") {
		systemAddress = "//" + systemAddress
	}
	systemURL, err := url.Parse(systemAddress)
	if err != nil || (systemURL.Scheme != "" && systemURL.Scheme != "http" && systemURL.Scheme != "https") || systemURL.Hostname() == "" || systemURL.User != nil {
		return nil, fmt.Errorf("invalid system address")
	}
	redirectURL, err := url.Parse(rawURL)
	if err != nil || (redirectURL.Scheme != "http" && redirectURL.Scheme != "https") || redirectURL.Hostname() == "" || redirectURL.User != nil || strings.Contains(rawURL, `\`) {
		return nil, fmt.Errorf("invalid redirect URL")
	}
	// A system address without a scheme allows HTTP or HTTPS on the configured host and port.
	if systemURL.Scheme == "" {
		systemURL.Scheme = redirectURL.Scheme
	}
	systemHost, redirectHost := systemURL.Hostname(), redirectURL.Hostname()
	if ip, err := netip.ParseAddr(systemHost); err == nil {
		systemHost = ip.String()
	}
	if ip, err := netip.ParseAddr(redirectHost); err == nil {
		redirectHost = ip.String()
	}
	systemPort, redirectPort := systemURL.Port(), redirectURL.Port()
	if (systemURL.Scheme == "http" && systemPort == "80") || (systemURL.Scheme == "https" && systemPort == "443") {
		systemPort = ""
	}
	if (redirectURL.Scheme == "http" && redirectPort == "80") || (redirectURL.Scheme == "https" && redirectPort == "443") {
		redirectPort = ""
	}
	if systemURL.Scheme != redirectURL.Scheme || !strings.EqualFold(systemHost, redirectHost) || systemPort != redirectPort {
		return nil, fmt.Errorf("invalid redirect URL")
	}
	return redirectURL, nil
}

func AuthCodeHost(redirectURI string, codeHostID int, logger *zap.SugaredLogger) (string, error) {
	redirectParsedURL, err := parseCodeHostRedirectURL(redirectURI)
	if err != nil {
		return "", err
	}
	codeHost, err := GetCodeHost(codeHostID, false, logger)
	if err != nil {
		logger.Errorf("GetCodeHost:%d err:%s", codeHostID, err)
		return "", err
	}
	callbackURL := url.URL{
		Scheme: redirectParsedURL.Scheme,
		Host:   redirectParsedURL.Host,
		Path:   callback,
	}
	oauth, err := newOAuth(codeHost.Type, callbackURL.String(), codeHost.ApplicationId, codeHost.ClientSecret, codeHost.Address)
	if err != nil {
		logger.Errorf("NewOAuth:%s err:%s", codeHost.Type, err)
		return "", err
	}
	stateStruct := state{
		CodeHostID:  codeHost.ID,
		RedirectURL: redirectURI,
	}
	bs, err := json.Marshal(stateStruct)
	if err != nil {
		logger.Errorf("Marshal err:%s", err)
		return "", err
	}
	return oauth.LoginURL(base64.URLEncoding.EncodeToString(bs)), nil
}

func HandleCallback(stateStr string, r *http.Request, logger *zap.SugaredLogger) (string, error) {
	// TODO：validate the code
	// https://www.jianshu.com/p/c7c8f51713b6
	decryptedState, err := base64.URLEncoding.DecodeString(stateStr)
	if err != nil {
		logger.Errorf("DecodeString err:%s", err)
		return "", err
	}
	var sta state
	if err := json.Unmarshal(decryptedState, &sta); err != nil {
		logger.Errorf("Unmarshal err:%s", err)
		return "", err
	}
	redirectParsedURL, err := parseCodeHostRedirectURL(sta.RedirectURL)
	if err != nil {
		return "", err
	}
	codehost, err := GetCodeHost(sta.CodeHostID, false, logger)
	if err != nil {
		return "", err
	}
	callbackURL := url.URL{
		Scheme: redirectParsedURL.Scheme,
		Host:   redirectParsedURL.Host,
		Path:   callback,
	}

	o, err := newOAuth(codehost.Type, callbackURL.String(), codehost.ApplicationId, codehost.ClientSecret, codehost.Address)
	if err != nil {
		logger.Errorf("newOAuth err:%s", err)
		return "", err
	}
	token, err := o.HandleCallback(r, codehost)
	if err != nil {
		logger.Errorf("HandleCallback err:%s", err)
		return "", err
	}
	codehost.AccessToken = token.AccessToken
	codehost.RefreshToken = token.RefreshToken
	if _, err := UpdateCodeHostToken(codehost, logger); err != nil {
		logger.Errorf("UpdateCodeHostByToken err:%s", err)
		return "", err
	}
	logger.Infof("success update codehost ready status")
	return redirectParsedURL.String(), nil
}

func newOAuth(provider, callbackURL, clientID, clientSecret, address string) (*oauth.OAuth, error) {
	switch provider {
	case setting.SourceFromGithub:
		return oauth.New(callbackURL, clientID, clientSecret, []string{"repo", "user"}, oauth2.Endpoint{
			AuthURL:  address + "/login/oauth/authorize",
			TokenURL: address + "/login/oauth/access_token",
		}), nil
	case setting.SourceFromGitlab:
		return oauth.New(callbackURL, clientID, clientSecret, []string{"api", "read_user"}, oauth2.Endpoint{
			AuthURL:  address + "/oauth/authorize",
			TokenURL: address + "/oauth/token",
		}), nil
	case setting.SourceFromGitee, setting.SourceFromGiteeEE:
		return oauth.New(callbackURL, clientID, clientSecret, []string{"projects", "pull_requests", "hook", "groups"}, oauth2.Endpoint{
			AuthURL:  address + "/oauth/authorize",
			TokenURL: address + "/oauth/token",
		}), nil
	}
	return nil, errors.New("illegal provider")
}

func PrepareGiteePrivate(h, old *models.CodeHost) error {
	h.Address = strings.TrimRight(h.Address, "/")
	if old != nil && h.PrivateAccessToken == "" && h.Address == strings.TrimRight(old.Address, "/") {
		h.PrivateAccessToken = old.PrivateAccessToken
	}
	h.AccessToken, h.RefreshToken = "", ""
	h.AuthType = types.PrivateAccessTokenAuthType
	h.IsReady = "2"
	_, err := privateClient(h)
	return err
}

func privateClient(h *models.CodeHost) (*giteeprivate.Client, error) {
	return giteeprivate.New(giteeprivate.Config{Address: h.Address, PrivateAccessToken: h.PrivateAccessToken, Enterprise: h.Enterprise, EnableProxy: h.EnableProxy}, sysconfig.ProxyHTTPSAddr())
}

func ValidateCodeHost(ctx *internalhandler.Context, codeHost *models.CodeHost) error {
	if codeHost.Type == setting.SourceFromGiteePrivate {
		c, err := privateClient(codeHost)
		if err != nil {
			return err
		}
		return c.Validate()
	}
	if codeHost.AuthType == types.SSHAuthType {
		// 解析主机地址
		user, host := getUserAndHost(codeHost.Address)
		if host == "" {
			return fmt.Errorf("无效的SSH地址: %s", codeHost.Address)
		}

		// 解析端口
		port := 22
		address := strings.TrimPrefix(codeHost.Address, "ssh://")
		if strings.Contains(address, ":") {
			parts := strings.Split(address, ":")
			if len(parts) > 1 {
				portStr := strings.Split(parts[1], "/")[0]
				var err error
				port, err = strconv.Atoi(portStr)
				if err != nil {
					return fmt.Errorf("无效的端口号: %s", portStr)
				}
			}
		}

		// 创建 SSH 客户端配置
		signer, err := gossh.ParsePrivateKey([]byte(codeHost.SSHKey))
		if err != nil {
			return fmt.Errorf("SSH密钥格式错误: %v", err)
		}

		config := &gossh.ClientConfig{
			User: user,
			Auth: []gossh.AuthMethod{
				gossh.PublicKeys(signer),
			},
			HostKeyCallback: gossh.InsecureIgnoreHostKey(),
			Timeout:         5 * time.Second,
		}

		// 尝试建立 SSH 连接
		addr := fmt.Sprintf("%s:%d", host, port)
		client, err := gossh.Dial("tcp", addr, config)
		if err != nil {
			if strings.Contains(err.Error(), "ssh: handshake failed") {
				return fmt.Errorf("SSH连接失败，请确认：\n1. SSH密钥是否正确\n2. 服务器是否允许SSH连接")
			}
			return fmt.Errorf("SSH连接失败: %v", err)
		}
		defer client.Close()

		// 如果能成功建立连接并创建会话，说明 SSH 密钥是有效的
		session, err := client.NewSession()
		if err != nil {
			return fmt.Errorf("SSH连接验证失败: %v", err)
		}
		session.Close()

		return nil
	} else if codeHost.AuthType == types.PrivateAccessTokenAuthType {
		if codeHost.PrivateAccessToken == "" {
			return fmt.Errorf("private access token is empty")
		}

		// 尝试访问平台根目录
		req, err := http.NewRequest("GET", codeHost.Address, nil)
		if err != nil {
			return fmt.Errorf("创建请求失败: %v", err)
		}

		// 设置认证头，同时尝试两种常见的认证方式
		req.Header.Set("Authorization", fmt.Sprintf("token %s", codeHost.PrivateAccessToken))
		req.Header.Set("PRIVATE-TOKEN", codeHost.PrivateAccessToken)

		// 发送请求
		client := &http.Client{
			Timeout: 10 * time.Second,
			// 允许自签名证书
			Transport: &http.Transport{
				TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
			},
		}
		resp, err := client.Do(req)
		if err != nil {
			if strings.Contains(err.Error(), "connection refused") {
				return fmt.Errorf("无法连接到代码托管平台，请确认：\n1. 网络连接是否正常\n2. 平台地址是否正确")
			}
			return fmt.Errorf("请求失败: %v", err)
		}

		if resp.StatusCode != http.StatusOK {
			switch resp.StatusCode {
			case http.StatusUnauthorized:
				return fmt.Errorf("Token 无效或已过期，请重新生成 Token")
			case http.StatusForbidden:
				return fmt.Errorf("Token 权限不足，请确认 Token 是否有足够的权限")
			case http.StatusNotFound:
				return fmt.Errorf("无法访问代码托管平台，请确认：\n1. 平台地址是否正确\n2. Token 是否有权限访问该平台")
			default:
				body, err := io.ReadAll(resp.Body)
				if err != nil {
					return fmt.Errorf("读取响应失败: %v", err)
				}

				return fmt.Errorf("验证失败 (HTTP %d): %s", resp.StatusCode, string(body))
			}
		}

		return nil
	} else {
		return fmt.Errorf("illegal auth type: %s", codeHost.AuthType)
	}
}

func getUserAndHost(address string) (string, string) {
	user, host := "", ""

	// 处理 ssh:// 协议
	if strings.HasPrefix(address, "ssh://") {
		// 移除 ssh:// 前缀
		host = strings.TrimPrefix(address, "ssh://")
		// 如果地址中包含 @，取 @ 后面的部分
		if idx := strings.Index(host, "@"); idx != -1 {
			user = host[:idx]
			host = host[idx+1:]
		}
		// 如果地址中包含 :，取 : 前面的部分
		if idx := strings.Index(host, ":"); idx != -1 {
			host = host[:idx]
		}
		return user, host
	}

	// 处理 git@ 格式
	parts := strings.Split(address, "@")
	if len(parts) > 1 {
		// 如果地址中包含 :，取 : 前面的部分
		user = parts[0]
		host := parts[1]
		if idx := strings.Index(host, ":"); idx != -1 {
			host = host[:idx]
		}
		return user, host
	}

	return "", ""
}
