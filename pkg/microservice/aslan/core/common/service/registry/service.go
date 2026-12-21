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

package registry

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"
	"github.com/aws/aws-sdk-go/service/ecr"
	"github.com/distribution/reference"
	"github.com/docker/distribution"
	// Register multi-platform and OCI manifest media types for registry content negotiation.
	"github.com/docker/distribution/manifest/manifestlist"
	"github.com/docker/distribution/manifest/ocischema"
	"github.com/docker/distribution/manifest/schema2"
	"github.com/docker/distribution/registry/api/errcode"
	v2 "github.com/docker/distribution/registry/api/v2"
	"github.com/docker/distribution/registry/client"
	"github.com/docker/distribution/registry/client/auth"
	"github.com/docker/distribution/registry/client/auth/challenge"
	"github.com/docker/distribution/registry/client/transport"
	"github.com/huaweicloud/huaweicloud-sdk-go-v3/core/auth/basic"
	swr "github.com/huaweicloud/huaweicloud-sdk-go-v3/services/swr/v2"
	"github.com/huaweicloud/huaweicloud-sdk-go-v3/services/swr/v2/model"
	mobyregistry "github.com/moby/moby/api/types/registry"
	"github.com/opencontainers/go-digest"
	"github.com/pkg/errors"
	"go.uber.org/zap"
	"k8s.io/apimachinery/pkg/util/wait"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	registrytool "github.com/koderover/zadig/v2/pkg/tool/registries"
)

type Endpoint struct {
	Addr      string
	Ak        string
	Sk        string
	Region    string
	Namespace string
	// AuthType is only used by ECR, see config.RegistryAuthTypeIAMRole
	AuthType string
}

type ListRepoImagesOption struct {
	Endpoint
	Repos []string
}

type GetRepoImageDetailOption struct {
	Endpoint
	Image string
	Tag   string
}

type CheckImageExistOption struct {
	Endpoint
	Image  string
	Tag    string
	Digest string
}

type Service interface {
	ValidateRegistry(ep Endpoint, log *zap.SugaredLogger) error
	ListRepoImages(option ListRepoImagesOption, log *zap.SugaredLogger) (*ReposResp, error)
	GetImageInfo(option GetRepoImageDetailOption, log *zap.SugaredLogger) (*commonmodels.DeliveryImage, error)
	CheckImageExist(option CheckImageExistOption, log *zap.SugaredLogger) (bool, error)
}

func NewV2Service(provider string, tlsEnabled bool, tlsCert string) Service {
	// since SWR & AWS services are provided by known provider, we assume it is signed by well known CA
	switch provider {
	case config.RegistryTypeSWR:
		return &swrService{}
	case config.RegistryTypeAWS:
		return &ecrService{}
	default:
		return &v2RegistryService{
			EnableHTTPS: tlsEnabled,
			CustomCert:  tlsCert,
		}
	}
}

type v2RegistryService struct {
	EnableHTTPS bool
	CustomCert  string
}

type authClient struct {
	endpoint    Endpoint
	endpointURL *url.URL
	cm          challenge.Manager
	tr          http.RoundTripper

	ctx context.Context
	log *zap.SugaredLogger
}

const registryAuthClientID = "docker"

type staticCredentialStore struct {
	auth *mobyregistry.AuthConfig
}

func (s staticCredentialStore) Basic(*url.URL) (string, string) {
	if s.auth == nil {
		return "", ""
	}
	return s.auth.Username, s.auth.Password
}

func (s staticCredentialStore) RefreshToken(*url.URL, string) string {
	if s.auth == nil {
		return ""
	}
	return s.auth.IdentityToken
}

func (staticCredentialStore) SetRefreshToken(*url.URL, string, string) {}

func pingV2Registry(endpoint *url.URL, roundTripper http.RoundTripper) (challenge.Manager, error) {
	pingClient := &http.Client{
		Transport: roundTripper,
		Timeout:   15 * time.Second,
	}
	endpointStr := strings.TrimRight(endpoint.String(), "/") + "/v2/"
	req, err := http.NewRequest(http.MethodGet, endpointStr, http.NoBody)
	if err != nil {
		return nil, err
	}
	resp, err := pingClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	challengeManager := challenge.NewSimpleManager()
	if err := challengeManager.AddResponse(resp); err != nil {
		return nil, err
	}
	return challengeManager, nil
}

func (s *v2RegistryService) createClient(ep Endpoint, logger *zap.SugaredLogger) (cli *authClient, err error) {
	endpointURL, err := url.Parse(ep.Addr)
	if err != nil {
		return
	}

	ctx := context.Background()
	direct := &net.Dialer{
		Timeout:   30 * time.Second,
		KeepAlive: 30 * time.Second,
	}

	tlsConfig := &tls.Config{}

	if s.EnableHTTPS && s.CustomCert != "" {
		caCertPool, err := x509.SystemCertPool()
		if err != nil || caCertPool == nil {
			caCertPool = x509.NewCertPool()
		}
		caCertPool.AppendCertsFromPEM([]byte(s.CustomCert))
		tlsConfig.RootCAs = caCertPool
	} else if !s.EnableHTTPS {
		tlsConfig.InsecureSkipVerify = true
	}

	base := &http.Transport{
		Proxy:               http.ProxyFromEnvironment,
		DialContext:         direct.DialContext,
		TLSHandshakeTimeout: 10 * time.Second,
		TLSClientConfig:     tlsConfig,
		DisableKeepAlives:   true,
	}

	authTransport := transport.NewTransport(base)
	challengeManager, err := pingV2Registry(endpointURL, authTransport)
	if err != nil {
		return
	}

	cli = &authClient{
		endpoint:    ep,
		endpointURL: endpointURL,
		cm:          challengeManager,
		tr:          authTransport,
		ctx:         ctx,
		log:         logger,
	}

	return
}

func (c *authClient) getRepository(repoName string) (repo distribution.Repository, err error) {
	repoNameRef, err := reference.WithName(repoName)
	if err != nil {
		return
	}

	creds := staticCredentialStore{auth: &mobyregistry.AuthConfig{
		Username: c.endpoint.Ak,
		Password: c.endpoint.Sk,
	}}

	basicHandler := auth.NewBasicHandler(creds)
	scope := auth.RepositoryScope{
		Repository: repoName,
		Actions:    []string{"pull"},
		Class:      "",
	}

	tokenHandlerOptions := auth.TokenHandlerOptions{
		Transport:   c.tr,
		Credentials: creds,
		Scopes:      []auth.Scope{scope},
		ClientID:    registryAuthClientID,
	}

	tokenHandler := auth.NewTokenHandlerWithOptions(tokenHandlerOptions)
	modifier := auth.NewAuthorizer(c.cm, tokenHandler, basicHandler)
	tr := transport.NewTransport(c.tr, modifier)

	repo, err = client.NewRepository(repoNameRef, c.endpointURL.String(), tr)
	if err != nil {
		return
	}

	return
}

func (c *authClient) listTags(repoName string) (tags []string, err error) {
	repo, err := c.getRepository(repoName)
	if err != nil {
		return
	}

	tags, err = repo.Tags(c.ctx).All(c.ctx)
	if err != nil {
		return
	}

	return
}

func (c *authClient) tagExists(repoName, tag string) (bool, error) {
	repo, err := c.getRepository(repoName)
	if err != nil {
		c.log.Errorf("failed to get repository for image %s/%s:%s: %v", c.endpoint.Addr, repoName, tag, err)
		return false, err
	}

	_, err = repo.Tags(c.ctx).Get(c.ctx, tag)
	if err == nil {
		return true, nil
	}
	details, marshalErr := json.Marshal(err)
	if marshalErr != nil {
		c.log.Errorf("failed to encode registry error for image %s/%s:%s: %v", c.endpoint.Addr, repoName, tag, marshalErr)
	}
	c.log.Errorf("failed to get registry image %s/%s:%s: %v, details: %s", c.endpoint.Addr, repoName, tag, err, details)
	if isRegistryImageNotFound(err) {
		return false, nil
	}
	return false, err
}

func isRegistryImageNotFound(err error) bool {
	switch registryErr := err.(type) {
	case errcode.Error:
		return registryErr.Code == v2.ErrorCodeManifestUnknown || registryErr.Code == v2.ErrorCodeNameUnknown
	case errcode.Errors:
		for _, item := range registryErr {
			if isRegistryImageNotFound(item) {
				return true
			}
		}
	}
	return false
}

type containerInfo struct {
	Architecture  string        `json:"architecture"`
	Created       string        `json:"created"`
	Os            string        `json:"os"`
	Digest        digest.Digest `json:"-"`
	Size          int64         `json:"-"`
	DockerVersion string        `json:"docker_version"`
}

const (
	dockerContainerConfigMediaType = "application/vnd.docker.container.image.v1+json"
	ociContainerConfigMediaType    = "application/vnd.oci.image.config.v1+json"
	maxManifestListDepth           = 2
)

func (c *authClient) getImageInfo(repoName, tag string) (ci *containerInfo, err error) {
	repo, err := c.getRepository(repoName)
	if err != nil {
		return
	}

	manifestService, err := repo.Manifests(c.ctx)
	if err != nil {
		return
	}

	var sha digest.Digest

	m, err := manifestService.Get(c.ctx, "", distribution.WithTag(tag), client.ReturnContentDigest(&sha))
	if err != nil {
		return
	}

	return c.extractContainerInfo(repo, manifestService, m, sha, 0)
}

func (c *authClient) extractContainerInfo(repo distribution.Repository, manifestService distribution.ManifestService, m distribution.Manifest, topDigest digest.Digest, depth int) (*containerInfo, error) {
	switch typed := m.(type) {
	case *schema2.DeserializedManifest:
		return c.fetchContainerInfoFromConfig(repo, typed.Config, typed.Manifest.Layers, typed.References(), topDigest)
	case *ocischema.DeserializedManifest:
		return c.fetchContainerInfoFromConfig(repo, typed.Config, typed.Manifest.Layers, typed.References(), topDigest)
	case *manifestlist.DeserializedManifestList:
		if depth >= maxManifestListDepth {
			return nil, errors.New("manifest list nesting depth exceeded")
		}
		candidates := orderManifestListCandidates(typed.Manifests)
		if len(candidates) == 0 {
			return nil, errors.New("empty manifest list")
		}
		var lastErr error
		for _, desc := range candidates {
			subManifest, err := manifestService.Get(c.ctx, desc.Digest)
			if err != nil {
				lastErr = err
				continue
			}
			ci, err := c.extractContainerInfo(repo, manifestService, subManifest, topDigest, depth+1)
			if err == nil {
				return ci, nil
			}
			lastErr = err
		}
		if lastErr != nil {
			return nil, lastErr
		}
		return nil, errors.New("no valid manifest found in manifest list")
	default:
		return nil, fmt.Errorf("unsupported manifest type %T", m)
	}
}

func (c *authClient) fetchContainerInfoFromConfig(repo distribution.Repository, configDesc distribution.Descriptor, layers []distribution.Descriptor, refs []distribution.Descriptor, topDigest digest.Digest) (*containerInfo, error) {
	var configDigest digest.Digest
	if configDesc.Digest != "" && (configDesc.MediaType == dockerContainerConfigMediaType || configDesc.MediaType == ociContainerConfigMediaType) {
		configDigest = configDesc.Digest
	} else {
		for _, ref := range refs {
			if ref.MediaType == dockerContainerConfigMediaType || ref.MediaType == ociContainerConfigMediaType {
				configDigest = ref.Digest
				break
			}
		}
	}
	if configDigest == "" {
		return nil, errors.New("no container info found")
	}

	blobService := repo.Blobs(c.ctx)
	data, err := blobService.Get(c.ctx, configDigest)
	if err != nil {
		return nil, err
	}

	var ci *containerInfo
	if err = json.Unmarshal(data, &ci); err != nil {
		return nil, err
	}
	if ci == nil {
		return nil, errors.New("empty container info")
	}

	ci.Digest = topDigest
	for _, layer := range layers {
		ci.Size += layer.Size
	}
	return ci, nil
}

func orderManifestListCandidates(manifests []manifestlist.ManifestDescriptor) []manifestlist.ManifestDescriptor {
	var preferred, standard, fallback []manifestlist.ManifestDescriptor
	for _, desc := range manifests {
		if desc.Digest == "" {
			continue
		}
		if desc.Annotations["vnd.docker.reference.type"] == "attestation-manifest" {
			continue
		}
		if desc.Platform.OS == "unknown" || desc.Platform.Architecture == "unknown" {
			fallback = append(fallback, desc)
			continue
		}
		if desc.Platform.OS == "linux" && desc.Platform.Architecture == "amd64" {
			preferred = append(preferred, desc)
			continue
		}
		if desc.Platform.OS != "" || desc.Platform.Architecture != "" {
			standard = append(standard, desc)
			continue
		}
		fallback = append(fallback, desc)
	}
	candidates := make([]manifestlist.ManifestDescriptor, 0, len(preferred)+len(standard)+len(fallback))
	candidates = append(candidates, preferred...)
	candidates = append(candidates, standard...)
	candidates = append(candidates, fallback...)
	return candidates
}

func (c *authClient) validateRegistry() (err error) {
	creds := staticCredentialStore{auth: &mobyregistry.AuthConfig{
		Username: c.endpoint.Ak,
		Password: c.endpoint.Sk,
	}}

	basicHandler := auth.NewBasicHandler(creds)

	scope := auth.RegistryScope{
		Name:    "catalog",
		Actions: []string{"*"},
	}

	tokenHandlerOptions := auth.TokenHandlerOptions{
		Transport:   c.tr,
		Credentials: creds,
		Scopes:      []auth.Scope{scope},
		ClientID:    registryAuthClientID,
	}

	tokenHandler := auth.NewTokenHandlerWithOptions(tokenHandlerOptions)
	modifier := auth.NewAuthorizer(c.cm, tokenHandler, basicHandler)
	tr := transport.NewTransport(c.tr, modifier)

	reg, err := client.NewRegistry(c.endpointURL.String(), tr)
	if err != nil {
		return errors.Wrapf(err, "failed to new registry")
	}

	repos := make([]string, 10)
	_, err = reg.Repositories(context.Background(), repos, "")
	if err != nil {
		return errors.Wrapf(err, "failed to list repositories with Docker Distribution client")
	}

	return nil
}

// https://docs.docker.com/reference/api/registry/auth/
func (c *authClient) validateRegistryHttp() error {
	// 1. 首先检查 registry 是否支持 v2 API
	baseURL := strings.TrimSuffix(c.endpoint.Addr, "/") + "/v2/"
	req, err := http.NewRequest("GET", baseURL, nil)
	if err != nil {
		return errors.Wrapf(err, "failed to create request")
	}

	client := &http.Client{
		Transport: c.tr,
		Timeout:   30 * time.Second,
	}

	resp, err := client.Do(req)
	if err != nil {
		return errors.Wrapf(err, "failed to connect to registry")
	}
	defer resp.Body.Close()

	// 如果不需要认证，直接返回成功
	if resp.StatusCode == http.StatusOK {
		c.log.Info("Registry supports Docker Registry API v2 (no auth required)")
		return nil
	}

	// 如果需要认证，解析认证头并获取 token
	if resp.StatusCode != http.StatusUnauthorized {
		body, _ := io.ReadAll(resp.Body)
		return errors.Wrapf(err, "unexpected status %d: %s", resp.StatusCode, string(body))
	}

	// 解析 WWW-Authenticate header 获取认证信息
	authHeader := resp.Header.Get("WWW-Authenticate")
	if authHeader == "" {
		return errors.New("no WWW-Authenticate header found")
	}

	// 2. 获取认证 token
	token, err := c.getAuthToken(authHeader)
	if err != nil {
		return errors.Wrapf(err, "failed to get auth token")
	}

	// 3. 使用 token 访问 v2 端点
	req2, err := http.NewRequest("GET", baseURL, nil)
	if err != nil {
		return errors.Wrapf(err, "failed to create catalog request")
	}

	// 使用 Bearer token
	req2.Header.Set("Authorization", "Bearer "+token)
	resp2, err := client.Do(req2)
	if err != nil {
		return errors.Wrapf(err, "failed to access catalog")
	}
	defer resp2.Body.Close()

	if resp2.StatusCode == http.StatusOK {
		return nil
	}

	return errors.New("validate failed with status " + strconv.Itoa(resp2.StatusCode))
}

// getAuthToken 获取认证 token（参考测试项目的实现）
func (c *authClient) getAuthToken(authHeader string) (string, error) {
	// 解析认证头获取 realm 和 service
	realm, service, err := c.parseAuthHeader(authHeader)
	if err != nil {
		return "", err
	}

	// 构建 token 请求 URL
	tokenURL := fmt.Sprintf("%s?service=%s", realm, service)

	// 创建 token 请求
	req, err := http.NewRequest("GET", tokenURL, nil)
	if err != nil {
		return "", err
	}

	// 使用 Basic Auth
	if c.endpoint.Ak != "" && c.endpoint.Sk != "" {
		req.SetBasicAuth(c.endpoint.Ak, c.endpoint.Sk)
	}

	client := &http.Client{
		Transport: c.tr,
		Timeout:   30 * time.Second,
	}

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		return "", errors.Errorf("token request failed with status %d: %s", resp.StatusCode, string(body))
	}

	// 解析 token 响应
	var tokenResp struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&tokenResp); err != nil {
		return "", errors.Wrapf(err, "failed to decode token response")
	}

	if tokenResp.Token != "" {
		return tokenResp.Token, nil
	}

	if tokenResp.AccessToken != "" {
		return tokenResp.AccessToken, nil
	}

	return "", errors.New("empty token in response")
}

// parseAuthHeader 解析认证头（参考测试项目的实现）
func (c *authClient) parseAuthHeader(authHeader string) (realm, service string, err error) {
	// 使用正则表达式解析 WWW-Authenticate header
	// 格式: Bearer realm="...",service="..."
	re := regexp.MustCompile(`Bearer realm="([^"]+)",service="([^"]+)"`)
	matches := re.FindStringSubmatch(authHeader)
	if len(matches) < 3 {
		return "", "", errors.New("cannot parse WWW-Authenticate header")
	}

	return matches[1], matches[2], nil
}

func (s *v2RegistryService) ValidateRegistry(ep Endpoint, log *zap.SugaredLogger) (err error) {
	c, err := s.createClient(ep, log)
	if err != nil {
		return
	}

	err = c.validateRegistryHttp()
	if err != nil {
		return
	}

	return
}

func (s *v2RegistryService) GetImageInfo(option GetRepoImageDetailOption, log *zap.SugaredLogger) (di *commonmodels.DeliveryImage, err error) {
	cli, err := s.createClient(option.Endpoint, log)
	if err != nil {
		return
	}

	img := strings.Join([]string{option.Namespace, option.Image}, "/")
	ci, err := cli.getImageInfo(img, option.Tag)
	if err != nil {
		err = errors.Wrapf(err, "failed to get image info of %s:%s", img, option.Tag)
		return
	}

	return &commonmodels.DeliveryImage{
		RepoName:      img,
		TagName:       option.Tag,
		Architecture:  ci.Architecture,
		CreationTime:  ci.Created,
		Os:            ci.Os,
		ImageDigest:   ci.Digest.String(),
		ImageSize:     ci.Size,
		DockerVersion: ci.DockerVersion,
	}, nil
}

func (s *v2RegistryService) CheckImageExist(option CheckImageExistOption, log *zap.SugaredLogger) (bool, error) {
	cli, err := s.createClient(option.Endpoint, log)
	if err != nil {
		log.Errorf("failed to create registry client for image %s/%s/%s (tag: %s, digest: %s): %v", option.Addr, option.Namespace, option.Image, option.Tag, option.Digest, err)
		return false, err
	}

	repoName := strings.Trim(strings.Join([]string{option.Namespace, option.Image}, "/"), "/")
	if option.Digest == "" {
		exists, err := cli.tagExists(repoName, option.Tag)
		if err != nil {
			log.Errorf("failed to check registry image %s/%s:%s: %v", option.Addr, repoName, option.Tag, err)
		}
		return exists, err
	}

	dgst, err := digest.Parse(option.Digest)
	if err != nil {
		log.Errorf("failed to parse image digest %s (registry: %s, repository: %s): %v", option.Digest, option.Addr, repoName, err)
		return false, err
	}
	repo, err := cli.getRepository(repoName)
	if err != nil {
		log.Errorf("failed to get repository for image %s/%s@%s: %v", option.Addr, repoName, option.Digest, err)
		return false, err
	}
	manifestService, err := repo.Manifests(cli.ctx)
	if err != nil {
		log.Errorf("failed to get manifest service for image %s/%s@%s: %v", option.Addr, repoName, option.Digest, err)
		return false, err
	}
	exists, err := manifestService.Exists(cli.ctx, dgst)
	if err != nil {
		log.Errorf("failed to check registry manifest %s/%s@%s: %v", option.Addr, repoName, option.Digest, err)
	}
	return exists, err
}

type ReverseStringSlice []string

// Len is the number of elements in the collection.
func (rss ReverseStringSlice) Len() int {
	return len(rss)
}

// Less reports whether the element with
// index i should sort before the element with index j.
func (rss ReverseStringSlice) Less(i, j int) bool {
	return i > j
}

// Swap swaps the elements with indexes i and j.
func (rss ReverseStringSlice) Swap(i, j int) {
	rss[i], rss[j] = rss[j], rss[i]
}

func (s *v2RegistryService) ListRepoImages(option ListRepoImagesOption, log *zap.SugaredLogger) (resp *ReposResp, err error) {
	cli, err := s.createClient(option.Endpoint, log)
	if err != nil {
		return
	}

	var wg wait.Group
	var mutex sync.RWMutex
	resp = &ReposResp{Total: len(option.Repos)}
	resultChan := make(chan *Repo)
	defer close(resultChan)

	for _, repo := range option.Repos {
		name := repo
		wg.Start(func() {
			repoName := fmt.Sprintf("%s/%s", option.Namespace, name)
			tags, err := cli.listTags(repoName)
			if err != nil {
				log.Errorf("failed to list tags of %s: %s", repoName, err)
				return
			}

			var koderoverTags, customTags, sortedTags []string
			for _, tag := range tags {
				tagArray := strings.Split(tag, "-")
				if len(tagArray) > 1 && len(tagArray[0]) == 14 {
					if _, err := time.Parse("20060102150405", tagArray[0]); err == nil {
						koderoverTags = append(koderoverTags, tag)
						continue
					}
				}
				customTags = append(customTags, tag)
			}

			sort.Sort(sort.Reverse(sort.StringSlice(koderoverTags)))
			sortedTags = append(koderoverTags, customTags...)

			mutex.Lock()
			resp.Repos = append(resp.Repos, &Repo{
				Name:      name,
				Namespace: option.Namespace,
				Tags:      sortedTags,
			})
			mutex.Unlock()
		})
	}

	wg.Wait()

	return resp, nil
}

type swrService struct {
}

func (s *swrService) createClient(ep Endpoint) (cli *swr.SwrClient) {
	endpoint := fmt.Sprintf("https://swr-api.%s.myhuaweicloud.com", ep.Region)
	auth := basic.NewCredentialsBuilder().
		WithAk(ep.Ak).
		WithSk(ep.Sk).
		Build()

	client := swr.NewSwrClient(
		swr.SwrClientBuilder().
			WithEndpoint(endpoint).
			WithCredential(auth).
			Build())
	return client
}

func (s *swrService) ValidateRegistry(ep Endpoint, log *zap.SugaredLogger) (err error) {
	svc := s.createClient(ep)

	req := &model.ListNamespacesRequest{}
	_, err = svc.ListNamespaces(req)
	if err != nil {
		return fmt.Errorf("list namespaces error: %s", err)
	}

	return nil
}

func (s *swrService) ListRepoImages(option ListRepoImagesOption, log *zap.SugaredLogger) (resp *ReposResp, err error) {
	swrCli := s.createClient(option.Endpoint)

	var wg wait.Group
	var mutex sync.RWMutex
	resp = &ReposResp{Total: len(option.Repos)}
	resultChan := make(chan *Repo)
	defer close(resultChan)

	for _, repo := range option.Repos {
		name := repo
		wg.Start(func() {
			request := &model.ListReposDetailsRequest{Name: &name, Namespace: &option.Namespace, ContentType: model.GetListReposDetailsRequestContentTypeEnum().APPLICATION_JSONCHARSETUTF_8}
			repoDetails, err := swrCli.ListReposDetails(request)
			if err != nil {
				log.Errorf("failed to list tags of %s: %s", name, err)
				return
			}

			var koderoverTags, customTags, sortedTags []string
			for _, repoResp := range *repoDetails.Body {
				if repoResp.Name != name {
					continue
				}
				for _, tag := range repoResp.Tags {
					tagArray := strings.Split(tag, "-")
					if len(tagArray) > 1 && len(tagArray[0]) == 14 {
						if _, err := time.Parse("20060102150405", tagArray[0]); err == nil {
							koderoverTags = append(koderoverTags, tag)
							continue
						}
					}
					customTags = append(customTags, tag)
				}
			}

			sort.Sort(sort.Reverse(sort.StringSlice(koderoverTags)))
			sortedTags = append(koderoverTags, customTags...)

			mutex.Lock()
			resp.Repos = append(resp.Repos, &Repo{
				Name:      name,
				Namespace: option.Namespace,
				Tags:      sortedTags,
			})
			mutex.Unlock()
		})
	}

	wg.Wait()

	return resp, nil
}

func (s *swrService) GetImageInfo(option GetRepoImageDetailOption, log *zap.SugaredLogger) (di *commonmodels.DeliveryImage, err error) {
	swrCli := s.createClient(option.Endpoint)

	request := &model.ListRepositoryTagsRequest{Tag: &option.Tag, Namespace: option.Namespace, Repository: option.Image}
	repoTags, err := swrCli.ListRepositoryTags(request)
	if err != nil {
		err = errors.Wrapf(err, "failed to get image info of %s:%s", option.Image, option.Tag)
		return
	}

	for _, repoTag := range *repoTags.Body {
		return &commonmodels.DeliveryImage{
			RepoName:     option.Image,
			TagName:      option.Tag,
			CreationTime: repoTag.Created,
			ImageDigest:  repoTag.Digest,
			ImageSize:    repoTag.Size,
		}, nil
	}

	return &commonmodels.DeliveryImage{}, nil
}

func (s *swrService) CheckImageExist(option CheckImageExistOption, log *zap.SugaredLogger) (bool, error) {
	swrCli := s.createClient(option.Endpoint)
	request := &model.ListRepositoryTagsRequest{Namespace: option.Namespace, Repository: option.Image}
	if option.Digest == "" {
		request.Tag = &option.Tag
	}
	repoTags, err := swrCli.ListRepositoryTags(request)
	if err != nil {
		log.Errorf("failed to list SWR image tags (registry: %s, namespace: %s, repository: %s, tag: %s, digest: %s): %v", option.Addr, option.Namespace, option.Image, option.Tag, option.Digest, err)
		return false, err
	}
	if repoTags.Body == nil {
		return false, nil
	}
	for _, repoTag := range *repoTags.Body {
		if option.Digest != "" && repoTag.Digest == option.Digest {
			return true, nil
		}
		if option.Digest == "" && repoTag.Tag == option.Tag {
			return true, nil
		}
	}
	return false, nil
}

type ecrService struct {
}

var ecrRegistryAddressPattern = regexp.MustCompile(`^(?:https?://)?([0-9]{12})\.dkr\.ecr(?:-fips)?\.`)

func (s *ecrService) getECRService(ep Endpoint, log *zap.SugaredLogger) (*ecr.ECR, string, error) {
	match := ecrRegistryAddressPattern.FindStringSubmatch(ep.Addr)
	if match == nil {
		return nil, "", fmt.Errorf("invalid ECR registry address: %s", ep.Addr)
	}

	svc, err := registrytool.NewECRClient(ep.Region, ep.Ak, ep.Sk, ep.AuthType == config.RegistryAuthTypeIAMRole)
	if err != nil {
		log.Errorf("Failed to create aws session, err: %s", err)
		return nil, "", err
	}
	return svc, match[1], nil
}

func (s *ecrService) ValidateRegistry(ep Endpoint, log *zap.SugaredLogger) (err error) {
	svc, _, err := s.getECRService(ep, log)
	if err != nil {
		return err
	}

	req := &ecr.DescribeRegistryInput{}
	_, err = svc.DescribeRegistry(req)
	if err != nil {
		return fmt.Errorf("describe registry error: %s", err)
	}

	return nil
}

func (s *ecrService) ListRepoImages(option ListRepoImagesOption, log *zap.SugaredLogger) (resp *ReposResp, err error) {
	svc, registryID, err := s.getECRService(option.Endpoint, log)
	if err != nil {
		return nil, err
	}

	praseNamespace := func(endpoint string) (string, error) {
		endpoint = strings.TrimPrefix(endpoint, "http://")
		endpoint = strings.TrimPrefix(endpoint, "https://")
		parts := strings.Split(endpoint, "/")
		if len(parts) == 2 {
			return parts[1], nil
		}
		return "", fmt.Errorf("endpoint %s has no namespace", endpoint)
	}

	namespace, err := praseNamespace(option.Endpoint.Addr)
	if err != nil {
		return nil, err
	}

	var wg wait.Group
	var mutex sync.RWMutex
	resp = &ReposResp{Total: len(option.Repos)}
	resultChan := make(chan *Repo)
	defer close(resultChan)

	for _, repo := range option.Repos {
		name := repo
		wg.Start(func() {
			input := &ecr.ListImagesInput{
				RegistryId:     aws.String(registryID),
				RepositoryName: aws.String(fmt.Sprintf("%s/%s", namespace, name)),
			}
			result, err := svc.ListImages(input)
			if err != nil {
				log.Errorf("Failed to get image information from aws, error: %s", err)
				return
			}
			var koderoverTags, customTags, sortedTags []string
			for _, image := range result.ImageIds {
				tagArray := strings.Split(aws.StringValue(image.ImageTag), "-")
				if len(tagArray) > 1 && len(tagArray[0]) == 14 {
					if _, err := time.Parse("20060102150405", tagArray[0]); err == nil {
						koderoverTags = append(koderoverTags, aws.StringValue(image.ImageTag))
						continue
					}
				}
				customTags = append(customTags, aws.StringValue(image.ImageTag))
			}

			sort.Sort(sort.Reverse(sort.StringSlice(koderoverTags)))
			sortedTags = append(koderoverTags, customTags...)

			mutex.Lock()
			resp.Repos = append(resp.Repos, &Repo{
				Name: name,
				Tags: sortedTags,
			})
			mutex.Unlock()
		})

	}
	wg.Wait()

	return resp, nil
}

func (s *ecrService) GetImageInfo(option GetRepoImageDetailOption, log *zap.SugaredLogger) (di *commonmodels.DeliveryImage, err error) {
	svc, registryID, err := s.getECRService(option.Endpoint, log)
	if err != nil {
		return nil, err
	}
	input := &ecr.DescribeImagesInput{
		RegistryId: aws.String(registryID),
		ImageIds: []*ecr.ImageIdentifier{
			{
				ImageTag: aws.String(option.Tag),
			},
		},
		RepositoryName: aws.String(option.Image),
	}
	result, err := svc.DescribeImages(input)
	if err != nil {
		err = errors.Wrapf(err, "failed to get image info of %s:%s", option.Image, option.Tag)
		return
	}
	// since only one image tag is passed, only one image detail will be in this detail list
	// so only the first one will be used
	for _, imageDetail := range result.ImageDetails {
		return &commonmodels.DeliveryImage{
			RepoName:     option.Image,
			TagName:      option.Tag,
			CreationTime: imageDetail.ImagePushedAt.String(),
			ImageDigest:  aws.StringValue(imageDetail.ImageDigest),
			ImageSize:    aws.Int64Value(imageDetail.ImageSizeInBytes),
		}, nil
	}
	return &commonmodels.DeliveryImage{}, nil
}

func (s *ecrService) CheckImageExist(option CheckImageExistOption, log *zap.SugaredLogger) (bool, error) {
	svc, registryID, err := s.getECRService(option.Endpoint, log)
	if err != nil {
		log.Errorf("failed to create ECR client for image %s/%s (tag: %s, digest: %s): %v", option.Addr, option.Image, option.Tag, option.Digest, err)
		return false, err
	}
	imageID := &ecr.ImageIdentifier{}
	if option.Digest != "" {
		imageID.ImageDigest = aws.String(option.Digest)
	} else {
		imageID.ImageTag = aws.String(option.Tag)
	}
	result, err := svc.DescribeImages(&ecr.DescribeImagesInput{
		RegistryId:     aws.String(registryID),
		ImageIds:       []*ecr.ImageIdentifier{imageID},
		RepositoryName: aws.String(option.Image),
	})
	if err != nil {
		log.Errorf("failed to describe ECR image (registry: %s, repository: %s, tag: %s, digest: %s): %v", option.Addr, option.Image, option.Tag, option.Digest, err)
		if awsErr, ok := err.(awserr.Error); ok && awsErr.Code() == ecr.ErrCodeImageNotFoundException {
			return false, nil
		}
		return false, err
	}
	return len(result.ImageDetails) > 0, nil
}
