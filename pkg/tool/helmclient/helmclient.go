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

package helmclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/ioutil"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	hc "github.com/mittwald/go-helm-client"
	"github.com/pkg/errors"
	"github.com/spf13/viper"
	"helm.sh/helm/v3/pkg/action"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	helmchartutil "helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/cli"
	"helm.sh/helm/v3/pkg/downloader"
	"helm.sh/helm/v3/pkg/getter"
	"helm.sh/helm/v3/pkg/plugin"
	"helm.sh/helm/v3/pkg/registry"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/releaseutil"
	"helm.sh/helm/v3/pkg/repo"
	"helm.sh/helm/v3/pkg/storage"
	"helm.sh/helm/v3/pkg/storage/driver"
	"helm.sh/helm/v3/pkg/strvals"
	v1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	"k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1beta1"
	"k8s.io/apiextensions-apiserver/pkg/client/clientset/clientset"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	"github.com/koderover/zadig/v2/pkg/tool/clientmanager"
	"github.com/koderover/zadig/v2/pkg/tool/kube/updater"
	"github.com/koderover/zadig/v2/pkg/tool/log"
	"github.com/koderover/zadig/v2/pkg/util"
	yamlutil "github.com/koderover/zadig/v2/pkg/util/yaml"
)

const HelmPluginsDirectory = "/app/.helm/helmplugin"

var repoInfo *repo.File
var repoConfigMu sync.Mutex // guards in-memory repoInfo and atomic repositories.yaml writes
var acrEnvMu sync.Mutex     // guards process-wide HELM_REPO_USERNAME/PASSWORD for acr:// repos only
var repoLocks sync.Map      // map[string]*sync.Mutex; serializes per-repo index.yaml updates and pulls
var generalSettings *cli.EnvSettings
var helmVariableRegexp = regexp.MustCompile(config.VariableRegEx)

// enable support of oci registry
func init() {
	_ = os.Setenv("HELM_EXPERIMENTAL_OCI", "1")
	_ = os.Setenv("HELM_PLUGINS", HelmPluginsDirectory)
	repoInfo = &repo.File{}
	generalSettings = cli.New()
	generalSettings.PluginsDirectory = HelmPluginsDirectory
}

type HelmClient struct {
	*hc.HelmClient
	kubeClient       client.Client
	ClusterID        string
	Namespace        string
	KubeVersion      *helmchartutil.KubeVersion
	lock             *sync.Mutex
	RestConfig       *rest.Config
	RegistryClient   *registry.Client
	Transport        *http.Transport
	restClientGetter *cachedRESTClientGetter
	crdsChanged      atomic.Bool
}

// NewClient returns a Helm client for repository operations and chart downloads.
// It is not bound to a target cluster and leaves KubeVersion unset, so template
// rendering uses Helm's default Kubernetes version. Use NewClientFromNamespace
// when rendering charts for a target cluster to honor its Kubernetes version.
func NewClient() (*HelmClient, error) {
	hcClient, err := hc.New(&hc.Options{
		RepositoryConfig: generalSettings.RepositoryConfig,
		RepositoryCache:  generalSettings.RepositoryCache,
	})

	if err != nil {
		return nil, err
	}
	helmClient := hcClient.(*hc.HelmClient)
	helmClient.Settings = generalSettings
	return &HelmClient{
		HelmClient:     helmClient,
		kubeClient:     nil,
		Namespace:      "",
		KubeVersion:    nil,
		lock:           &sync.Mutex{},
		RestConfig:     nil,
		RegistryClient: nil,
	}, nil
}

// NewClientFromNamespace returns a new Helm client constructed with the provided clusterID and namespace.
// A kubeClient will be initialized to support necessary k8s operations when install/upgrade helm charts.
func NewClientFromNamespace(clusterID, namespace string) (*HelmClient, error) {
	kubeManager := clientmanager.NewKubeClientManager()

	restConfig, err := kubeManager.GetRestConfig(clusterID)
	if err != nil {
		return nil, err
	}

	kubeClient, err := kubeManager.GetControllerRuntimeClient(clusterID)
	if err != nil {
		return nil, err
	}

	helmClient, err := NewClientFromRestConf(restConfig, namespace)
	if err != nil {
		return nil, err
	}

	clientset, err := kubeManager.GetKubernetesClientSet(clusterID)
	if err != nil {
		return nil, fmt.Errorf("failed to get kubernetes clientset for cluster %s: %v", clusterID, err)
	}

	versionInfo, err := clientset.Discovery().ServerVersion()
	if err != nil {
		return nil, fmt.Errorf("failed to get kubernetes server version for cluster %s: %v", clusterID, err)
	}

	kubeVersion, err := helmchartutil.ParseKubeVersion(versionInfo.GitVersion)
	if err != nil {
		return nil, fmt.Errorf("failed to parse kubernetes server version %q for cluster %s: %v", versionInfo.GitVersion, clusterID, err)
	}

	helmClient.kubeClient = kubeClient
	helmClient.ClusterID = clusterID
	helmClient.KubeVersion = kubeVersion
	return helmClient, nil
}

// NewClientFromRestConf returns a new Helm client constructed with the provided REST config options
// kubeClient is nil until supplied by NewClientFromNamespace or Clone.
func NewClientFromRestConf(restConfig *rest.Config, ns string) (*HelmClient, error) {
	return newClientFromRestConfWithGetter(restConfig, ns, nil)
}

func newClientFromRestConfWithGetter(restConfig *rest.Config, ns string, sharedGetter *cachedRESTClientGetter) (*HelmClient, error) {
	helmClientQPS := viper.GetInt("HELM_CLIENT_QPS")
	if helmClientQPS <= 0 {
		helmClientQPS = 50
	}
	helmClientBurst := viper.GetInt("HELM_CLIENT_BURST")
	if helmClientBurst <= 0 {
		helmClientBurst = 300
	}

	// Keep Helm's rate limits separate from the shared Kubernetes clients.
	restConfig = rest.CopyConfig(restConfig)
	restConfig.QPS = float32(helmClientQPS)
	restConfig.Burst = helmClientBurst
	restConfig.RateLimiter = nil

	hcClient, err := hc.NewClientFromRestConf(&hc.RestConfClientOptions{
		Options: &hc.Options{
			Namespace: ns,
			DebugLog:  log.Debugf,
		},
		RestConfig: restConfig,
	})
	if err != nil {
		return nil, err
	}

	helmClient := hcClient.(*hc.HelmClient)
	// Use a thread-safe cached RESTClientGetter instead of go-helm-client's getter,
	// which resets discovery Burst to 100 in place and recreates discovery clients per call.
	getter := sharedGetter
	if getter == nil {
		getter = newCachedRESTClientGetter(ns, restConfig)
	}
	if err := helmClient.ActionConfig.Init(getter, ns, os.Getenv("HELM_DRIVER"), log.Debugf); err != nil {
		return nil, err
	}

	return &HelmClient{
		HelmClient:       helmClient,
		kubeClient:       nil,
		Namespace:        ns,
		KubeVersion:      nil,
		lock:             &sync.Mutex{},
		RestConfig:       restConfig,
		RegistryClient:   nil,
		restClientGetter: getter,
	}, nil
}

type cachedRESTClientGetter struct {
	namespace   string
	restConfig  *rest.Config
	crdsChanged atomic.Bool

	mu              sync.Mutex
	discoveryClient discovery.CachedDiscoveryInterface
	restMapper      meta.RESTMapper
}

func newCachedRESTClientGetter(namespace string, restConfig *rest.Config) *cachedRESTClientGetter {
	return &cachedRESTClientGetter{
		namespace:  namespace,
		restConfig: rest.CopyConfig(restConfig),
	}
}

func (c *cachedRESTClientGetter) ToRESTConfig() (*rest.Config, error) {
	return rest.CopyConfig(c.restConfig), nil
}

func (c *cachedRESTClientGetter) ToDiscoveryClient() (discovery.CachedDiscoveryInterface, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.discoveryClient == nil {
		dc, err := discovery.NewDiscoveryClientForConfig(rest.CopyConfig(c.restConfig))
		if err != nil {
			return nil, err
		}
		c.discoveryClient = memory.NewMemCacheClient(dc)
	}
	return c.discoveryClient, nil
}

func (c *cachedRESTClientGetter) ToRESTMapper() (meta.RESTMapper, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.restMapper == nil {
		if c.discoveryClient == nil {
			dc, err := discovery.NewDiscoveryClientForConfig(rest.CopyConfig(c.restConfig))
			if err != nil {
				return nil, err
			}
			c.discoveryClient = memory.NewMemCacheClient(dc)
		}
		mapper := restmapper.NewDeferredDiscoveryRESTMapper(c.discoveryClient)
		c.restMapper = restmapper.NewShortcutExpander(mapper, c.discoveryClient, nil)
	}
	return c.restMapper, nil
}

func (c *cachedRESTClientGetter) InvalidateDiscovery() {
	c.mu.Lock()
	rm := c.restMapper
	dc := c.discoveryClient
	c.mu.Unlock()

	if resettable, ok := rm.(meta.ResettableRESTMapper); ok {
		resettable.Reset()
		return
	}
	if dc != nil {
		dc.Invalidate()
	}
}

func (c *cachedRESTClientGetter) markCRDsChanged() {
	c.crdsChanged.Store(true)
}

func (c *cachedRESTClientGetter) consumeCRDsChanged() bool {
	return c.crdsChanged.Swap(false)
}

func (c *cachedRESTClientGetter) ToRawKubeConfigLoader() clientcmd.ClientConfig {
	loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
	loadingRules.DefaultClientConfig = &clientcmd.DefaultClientConfig
	overrides := &clientcmd.ConfigOverrides{ClusterDefaults: clientcmd.ClusterDefaults}
	overrides.Context.Namespace = c.namespace
	return clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loadingRules, overrides)
}

type KV struct {
	Key   string      `json:"key"`
	Value interface{} `json:"value"`
}

// @note when should set valuesYaml? for return all values of the chart?
// MergeOverrideValues merge override yaml and override kvs
// defaultValues overrideYaml used for -f option
// overrideValues used for --set option
func MergeOverrideValues(valuesYaml, defaultValues, overrideYaml, overrideValues string, imageKvs []*KV) (string, error) {

	// merge files for helm -f option
	// precedence from low to high: images valuesYaml defaultValues overrideYaml

	var imageRelatedValues []byte
	if len(imageKvs) > 0 {
		imageValuesMap := make(map[string]interface{})
		imageKvStr := make([]string, 0)
		// image related values
		for _, imageKv := range imageKvs {
			imageKvStr = append(imageKvStr, fmt.Sprintf("%s=%v", imageKv.Key, imageKv.Value))
		}
		err := strvals.ParseInto(strings.Join(imageKvStr, ","), imageValuesMap)
		if err != nil {
			return "", err
		}
		imageRelatedValues, err = yaml.Marshal(imageValuesMap)
		if err != nil {
			return "", err
		}
	}

	valuesMap, err := yamlutil.MergeAndUnmarshal([][]byte{[]byte(valuesYaml), []byte(defaultValues), []byte(overrideYaml), imageRelatedValues})
	if err != nil {
		return "", err
	}

	// merge kv values for helm --set option
	if overrideValues != "" {
		kvList := make([]*KV, 0)
		err = json.Unmarshal([]byte(overrideValues), &kvList)
		if err != nil {
			return "", err
		}
		for _, kv := range kvList {
			value := fmt.Sprintf("%v", kv.Value)
			if stringValue, ok := kv.Value.(string); ok && helmVariableRegexp.MatchString(stringValue) {
				err = strvals.ParseLiteralInto(fmt.Sprintf("%s=%s", kv.Key, stringValue), valuesMap)
			} else {
				err = strvals.ParseInto(fmt.Sprintf("%s=%s", kv.Key, value), valuesMap)
			}
			if err != nil {
				return "", err
			}
		}
	}

	bs, err := yaml.Marshal(valuesMap)
	if err != nil {
		return "", err
	}
	return string(bs), nil
}

// upgradeCRDs upgrades the CRDs of the provided chart and reports whether any CRD was updated.
func (hClient *HelmClient) upgradeCRDs(ctx context.Context, chartInstance *chart.Chart) (bool, error) {
	cfg, err := hClient.ActionConfig.RESTClientGetter.ToRESTConfig()
	if err != nil {
		return false, err
	}

	k8sClient, err := clientset.NewForConfig(cfg)
	if err != nil {
		return false, err
	}

	updated := false
	for _, crd := range chartInstance.CRDObjects() {
		crdUpdated, err := hClient.upgradeCRD(ctx, k8sClient, crd)
		if err != nil {
			return updated, err
		}
		if crdUpdated {
			updated = true
		}
		hClient.DebugLog("CRD %s upgraded successfully for chart: %s", crd.Name, chartInstance.Metadata.Name)
	}

	return updated, nil
}

// upgradeCRDV1 upgrades a CRD of the v1 API version using the provided k8s client and CRD yaml.
func (hClient *HelmClient) upgradeCRDV1(ctx context.Context, cl *clientset.Clientset, rawCRD []byte) (bool, error) {
	var crdObj v1.CustomResourceDefinition
	if err := yaml.Unmarshal(rawCRD, &crdObj); err != nil {
		return false, err
	}

	existingCRDObj, err := cl.ApiextensionsV1().CustomResourceDefinitions().Get(ctx, crdObj.Name, metav1.GetOptions{})
	if err != nil {
		return false, err
	}

	// Check to ensure that no previously existing API version is deleted through the upgrade.
	if len(existingCRDObj.Spec.Versions) > len(crdObj.Spec.Versions) {
		hClient.DebugLog("WARNING: new version of CRD %q would remove an existing API version, skipping upgrade", crdObj.Name)
		return false, nil
	}

	// Check that the storage version does not change through the update.
	oldStorageVersion := v1.CustomResourceDefinitionVersion{}

	for _, oldVersion := range existingCRDObj.Spec.Versions {
		if oldVersion.Storage {
			oldStorageVersion = oldVersion
		}
	}

	i := 0

	for _, newVersion := range crdObj.Spec.Versions {
		if newVersion.Storage {
			i++
			if newVersion.Name != oldStorageVersion.Name {
				return false, fmt.Errorf("ERROR: storage version of CRD %q changed, aborting upgrade", crdObj.Name)
			}
		}
		if i > 1 {
			return false, fmt.Errorf("ERROR: more than one storage version set on CRD %q, aborting upgrade", crdObj.Name)
		}
	}

	if reflect.DeepEqual(existingCRDObj.Spec.Versions, crdObj.Spec.Versions) {
		hClient.DebugLog("INFO: new version of CRD %q contains no changes, skipping upgrade", crdObj.Name)
		return false, nil
	}

	crdObj.ResourceVersion = existingCRDObj.ResourceVersion
	if _, err := cl.ApiextensionsV1().CustomResourceDefinitions().Update(ctx, &crdObj, metav1.UpdateOptions{DryRun: []string{"All"}}); err != nil {
		return false, err
	}
	hClient.DebugLog("upgrade ran successful for CRD (dry run): %s", crdObj.Name)

	if _, err := cl.ApiextensionsV1().CustomResourceDefinitions().Update(ctx, &crdObj, metav1.UpdateOptions{}); err != nil {
		return false, err
	}
	hClient.markCRDsChanged()
	hClient.DebugLog("upgrade ran successful for CRD: %s", crdObj.Name)

	return true, nil
}

// upgradeCRDV1Beta1 upgrades a CRD of the v1beta1 API version using the provided k8s client and CRD yaml.
func (hClient *HelmClient) upgradeCRDV1Beta1(ctx context.Context, cl *clientset.Clientset, rawCRD []byte) (bool, error) {
	var crdObj v1beta1.CustomResourceDefinition
	if err := yaml.Unmarshal(rawCRD, &crdObj); err != nil {
		return false, err
	}
	existingCRDObj, err := cl.ApiextensionsV1beta1().CustomResourceDefinitions().Get(ctx, crdObj.Name, metav1.GetOptions{})
	if err != nil {
		return false, err
	}

	// Check that the storage version does not change through the update.
	oldStorageVersion := v1beta1.CustomResourceDefinitionVersion{}

	for _, oldVersion := range existingCRDObj.Spec.Versions {
		if oldVersion.Storage {
			oldStorageVersion = oldVersion
		}
	}

	i := 0

	for _, newVersion := range crdObj.Spec.Versions {
		if newVersion.Storage {
			i++
			if newVersion.Name != oldStorageVersion.Name {
				return false, fmt.Errorf("ERROR: storage version of CRD %q changed, aborting upgrade", crdObj.Name)
			}
		}
		if i > 1 {
			return false, fmt.Errorf("ERROR: more than one storage version set on CRD %q, aborting upgrade", crdObj.Name)
		}
	}

	if reflect.DeepEqual(existingCRDObj.Spec.Versions, crdObj.Spec.Versions) {
		hClient.DebugLog("INFO: new version of CRD %q contains no changes, skipping upgrade", crdObj.Name)
		return false, nil
	}

	crdObj.ResourceVersion = existingCRDObj.ResourceVersion
	if _, err := cl.ApiextensionsV1beta1().CustomResourceDefinitions().Update(ctx, &crdObj, metav1.UpdateOptions{DryRun: []string{"All"}}); err != nil {
		return false, err
	}
	hClient.DebugLog("upgrade ran successful for CRD (dry run): %s", crdObj.Name)

	if _, err = cl.ApiextensionsV1beta1().CustomResourceDefinitions().Update(ctx, &crdObj, metav1.UpdateOptions{}); err != nil {
		return false, err
	}
	hClient.markCRDsChanged()
	hClient.DebugLog("upgrade ran successful for CRD: %s", crdObj.Name)

	return true, nil
}

// upgradeCRD upgrades the CRD 'crd' using the provided k8s client and reports whether it was updated.
func (hClient *HelmClient) upgradeCRD(ctx context.Context, k8sClient *clientset.Clientset, crd chart.CRD) (bool, error) {
	var typeMeta metav1.TypeMeta
	err := yaml.Unmarshal(crd.File.Data, &typeMeta)
	if err != nil {
		return false, err
	}

	switch typeMeta.APIVersion {
	case "apiextensions.k8s.io/v1beta1":
		return hClient.upgradeCRDV1Beta1(ctx, k8sClient, crd.File.Data)
	case "apiextensions.k8s.io/v1":
		return hClient.upgradeCRDV1(ctx, k8sClient, crd.File.Data)
	default:
		return false, fmt.Errorf("WARNING: failed to upgrade CRD %q: unsupported api-version %q", crd.Name, typeMeta.APIVersion)
	}
}

// check weather to install or upgrade chart by current status
// return error if neither install nor upgrade action is legal
func (hClient *HelmClient) isInstallOperation(spec *hc.ChartSpec) (bool, error) {
	historyReleaseCount := 10
	if spec.MaxHistory > 0 {
		historyReleaseCount = spec.MaxHistory
	}
	// find history of particular release
	releases, err := hClient.ListReleaseHistory(spec.ReleaseName, historyReleaseCount)
	if errors.Is(err, driver.ErrReleaseNotFound) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	// An empty history does not prove that the release does not exist. Helm may have skipped an undecodable release.
	if len(releases) == 0 {
		return false, fmt.Errorf("no revision for release %q", spec.ReleaseName)
	}

	releaseutil.Reverse(releases, releaseutil.SortByRevision)
	lastRelease := releases[0]

	// pending status
	if lastRelease.Info.Status.IsPending() {
		return false, errors.New("another operation (install/upgrade/rollback) is in progress, please try later")
	}

	if lastRelease.Info.Status == release.StatusUninstalled {
		spec.Replace = true
		return true, nil
	}

	// find deployed revision with status deployed from history, would be upgrade operation
	for _, rel := range releases {
		if rel.Info.Status == release.StatusDeployed {
			return false, nil
		}
	}

	// release with failed/superseded status: legal upgrade operation
	if lastRelease.Info.Status == release.StatusFailed || lastRelease.Info.Status == release.StatusSuperseded {
		return false, hClient.ensureUpgrade(historyReleaseCount, spec.ReleaseName, releases)
	}

	// if replace set to true, install will be a legal operation
	if st := lastRelease.Info.Status; spec.Replace && (st == release.StatusUninstalled || st == release.StatusFailed) {
		return true, nil
	}

	return false, fmt.Errorf("can't install or upgrade chart with status: %s", lastRelease.Info.Status)
}

// ensure new release revision can be saved
func (hClient *HelmClient) ensureUpgrade(maxHistoryCount int, releaseName string, releases []*release.Release) error {
	if maxHistoryCount <= 0 || len(releases) < maxHistoryCount {
		return nil
	}
	secretName := fmt.Sprintf("%s.%s.v%d", storage.HelmStorageType, releaseName, releases[len(releases)-1].Version)
	return updater.DeleteSecretWithNameV2(context.TODO(), hClient.ClusterID, hClient.Namespace, secretName)
}

// getChart returns a chart matching the provided chart name and options.
func (hClient *HelmClient) getChart(chartName string, chartPathOptions *action.ChartPathOptions) (*chart.Chart, string, error) {
	var helmChart *chart.Chart
	var chartPath string
	err := WithChartReadLock(chartName, func() error {
		var err error
		chartPath, err = chartPathOptions.LocateChart(chartName, hClient.HelmClient.Settings)
		if err != nil {
			return err
		}
		helmChart, err = loader.Load(chartPath)
		return err
	})
	if err == nil && helmChart.Metadata.Deprecated {
		hClient.HelmClient.DebugLog("WARNING: This chart (%q) is deprecated", helmChart.Metadata.Name)
	}
	return helmChart, chartPath, err
}

func (hClient *HelmClient) TemplateChart(spec *hc.ChartSpec, options *hc.HelmTemplateOptions) ([]byte, error) {
	var manifest []byte
	err := WithChartReadLock(spec.ChartName, func() error {
		// TemplateChart runs helm install in ClientOnly mode, which mutates
		// ActionConfig.KubeClient / Releases / Capabilities in place.
		// Copy HelmClient with a lightweight ActionConfig so callers can reuse
		// the original HelmClient without cloning K8s clients and discovery caches.
		tmpClient := *hClient.HelmClient
		actionCfg := &action.Configuration{}
		if hClient.HelmClient.ActionConfig != nil {
			actionCfg.RegistryClient = hClient.HelmClient.ActionConfig.RegistryClient
			actionCfg.Log = hClient.HelmClient.ActionConfig.Log
		}
		tmpClient.ActionConfig = actionCfg

		var err error
		manifest, err = tmpClient.TemplateChart(spec, options)
		return err
	})
	return manifest, err
}

func (hClient *HelmClient) installChart(ctx context.Context, spec *hc.ChartSpec) (*release.Release, error) {
	c := hClient.HelmClient
	install := action.NewInstall(c.ActionConfig)
	mergeInstallOptions(spec, install)

	if install.Version == "" {
		install.Version = ">0.0.0-0"
	}

	helmChart, chartPath, err := hClient.getChart(spec.ChartName, &install.ChartPathOptions)
	if err != nil {
		return nil, err
	}

	if helmChart.Metadata.Type != "" && helmChart.Metadata.Type != "application" {
		return nil, fmt.Errorf(
			"chart %q has an unsupported type and is not installable: %q",
			helmChart.Metadata.Name,
			helmChart.Metadata.Type,
		)
	}

	if req := helmChart.Metadata.Dependencies; req != nil {
		if err := action.CheckDependencies(helmChart, req); err != nil {
			if !install.DependencyUpdate {
				return nil, err
			}
			man := &downloader.Manager{
				ChartPath:        chartPath,
				Keyring:          install.ChartPathOptions.Keyring,
				SkipUpdate:       false,
				Getters:          c.Providers,
				RepositoryConfig: generalSettings.RepositoryConfig,
				RepositoryCache:  generalSettings.RepositoryCache,
			}
			if err := man.Update(); err != nil {
				return nil, err
			}
		}
	}

	values, err := spec.GetValuesMap(nil)
	if err != nil {
		return nil, err
	}

	hasCRDsToInstall := !spec.SkipCRDs && len(helmChart.CRDObjects()) > 0
	if hasCRDsToInstall {
		// Helm's installCRDs() invalidates discovery but keeps a pre-warmed
		// ActionConfig.Capabilities; clear it so getCapabilities() re-discovers CRDs
		// installed by this chart before rendering templates (.Capabilities.APIVersions.Has).
		hClient.invalidateBeforeTemplateRender()
	}
	rel, err := install.RunWithContext(ctx, helmChart, values)
	if hasCRDsToInstall || (rel != nil && containsCRDManifest(rel.Manifest)) {
		// Helm installs CRDs before creating release resources, so mark CRDs changed
		// even if a later resource step fails.
		hClient.markCRDsChanged()
	}
	if err != nil {
		return rel, err
	}

	c.DebugLog("release installed successfully: %s/%s-%s", rel.Name, rel.Chart.Metadata.Name, rel.Chart.Metadata.Version)

	return rel, nil
}

func (hClient *HelmClient) upgradeChart(ctx context.Context, spec *hc.ChartSpec) (*release.Release, error) {
	c := hClient.HelmClient
	upgrade := action.NewUpgrade(c.ActionConfig)
	mergeUpgradeOptions(spec, upgrade)

	if upgrade.Version == "" {
		upgrade.Version = ">0.0.0-0"
	}

	helmChart, chartPath, err := hClient.getChart(spec.ChartName, &upgrade.ChartPathOptions)
	if err != nil {
		return nil, err
	}

	if req := helmChart.Metadata.Dependencies; req != nil {
		if err := action.CheckDependencies(helmChart, req); err != nil {
			return nil, err
		}
	}

	values, err := spec.GetValuesMap(nil)
	if err != nil {
		return nil, err
	}

	if !spec.SkipCRDs && spec.UpgradeCRDs {
		crdChart, err := hClient.loadChartForCRDUpgrade(chartPath, spec.ReleaseName, values)
		if err != nil {
			return nil, err
		}
		c.DebugLog("upgrading crds")
		crdsUpdated, err := hClient.upgradeCRDs(ctx, crdChart)
		if err != nil {
			return nil, err
		}
		if crdsUpdated {
			// Invalidate discovery/RESTMapper and clear pre-warmed Capabilities before
			// template rendering so .Capabilities.APIVersions sees updated CRD versions.
			hClient.invalidateBeforeTemplateRender()
		}
	}

	rel, err := upgrade.RunWithContext(ctx, spec.ReleaseName, helmChart, values)
	if rel != nil && containsCRDManifest(rel.Manifest) {
		hClient.markCRDsChanged()
	}
	if err != nil {
		return rel, err
	}
	c.DebugLog("release upgraded successfully: %s/%s-%s", rel.Name, rel.Chart.Metadata.Name, rel.Chart.Metadata.Version)
	return rel, nil
}

// loadChartForCRDUpgrade filters dependencies on a separate chart so Helm can
// still process aliases and imported values on the original chart during upgrade.
// ponytail: callers use default value options; add reuse/reset handling if enabled.
func (hClient *HelmClient) loadChartForCRDUpgrade(chartPath, releaseName string, values map[string]interface{}) (*chart.Chart, error) {
	var helmChart *chart.Chart
	err := WithChartReadLock(chartPath, func() error {
		var err error
		helmChart, err = loader.Load(chartPath)
		return err
	})
	if err != nil {
		return nil, err
	}

	// Helm implicitly reuses the current release's config when input is empty.
	if len(values) == 0 {
		current, err := hClient.ActionConfig.Releases.Last(releaseName)
		if err != nil {
			return nil, err
		}
		if current.Info.Status != release.StatusDeployed {
			deployed, err := hClient.ActionConfig.Releases.Deployed(releaseName)
			if err != nil {
				if !errors.Is(err, driver.ErrNoDeployedReleases) ||
					(current.Info.Status != release.StatusFailed && current.Info.Status != release.StatusSuperseded) {
					return nil, err
				}
			} else {
				current = deployed
			}
		}
		values = current.Config
	}

	if err := helmchartutil.ProcessDependenciesWithMerge(helmChart, values); err != nil {
		return nil, err
	}
	return helmChart, nil
}

// InstallOrUpgradeChart install or upgrade helm chart, use the same rule with helm to determine weather to install or upgrade
func (hClient *HelmClient) InstallOrUpgradeChart(ctx context.Context, spec *hc.ChartSpec, opts *hc.GenericHelmOptions) (*release.Release, error) {
	operationSpec := *spec
	install, err := hClient.isInstallOperation(&operationSpec)
	if err != nil {
		return nil, err
	}

	if install {
		return hClient.installChart(ctx, &operationSpec)
	} else {
		return hClient.upgradeChart(ctx, &operationSpec)
	}
}

func (hClient *HelmClient) newGetter(providers getter.Providers, repoUrl string) (getter.Getter, error) {
	u, err := url.Parse(repoUrl)
	if err != nil {
		return nil, errors.Errorf("invalid chart URL format: %s", repoUrl)
	}

	for _, pp := range providers {
		if pp.Provides(u.Scheme) {
			return pp.New(getter.WithTransport(hClient.Transport))
		}
	}
	return nil, errors.Errorf("scheme %q not supported", u.Scheme)
}

func getRepoLock(repoName string) *sync.Mutex {
	mu, _ := repoLocks.LoadOrStore(repoName, &sync.Mutex{})
	return mu.(*sync.Mutex)
}

func updateRepoInfoAtomically(repoEntry *repo.Entry, configPath string) error {
	repoConfigMu.Lock()
	defer repoConfigMu.Unlock()

	repoInfo.Update(repoEntry)

	dir := filepath.Dir(configPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(dir, ".repositories-*.yaml")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := repoInfo.WriteFile(tmpPath, 0o644); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	if err := os.Rename(tmpPath, configPath); err != nil {
		_ = os.Remove(tmpPath)
		return err
	}
	return nil
}

// lockACREnv acquires acrEnvMu and sets HELM_REPO_USERNAME/HELM_REPO_PASSWORD
// only for acr:// repos; non-ACR repos incur zero global locking.
func lockACREnv(repoEntry *repo.Entry, alwaysSet bool) (func(), error) {
	repoUrl, err := url.Parse(repoEntry.URL)
	if err != nil {
		return nil, fmt.Errorf("failed to parse repo url: %s, err: %w", repoEntry.URL, err)
	}
	if repoUrl.Scheme != "acr" {
		return func() {}, nil
	}
	acrEnvMu.Lock()
	if !alwaysSet && repoEntry.Username == "" && repoEntry.Password == "" {
		return func() { acrEnvMu.Unlock() }, nil
	}
	prevUser, hadUser := os.LookupEnv("HELM_REPO_USERNAME")
	prevPass, hadPass := os.LookupEnv("HELM_REPO_PASSWORD")
	_ = os.Setenv("HELM_REPO_USERNAME", repoEntry.Username)
	_ = os.Setenv("HELM_REPO_PASSWORD", repoEntry.Password)
	return func() {
		if hadUser {
			_ = os.Setenv("HELM_REPO_USERNAME", prevUser)
		} else {
			_ = os.Unsetenv("HELM_REPO_USERNAME")
		}
		if hadPass {
			_ = os.Setenv("HELM_REPO_PASSWORD", prevPass)
		} else {
			_ = os.Unsetenv("HELM_REPO_PASSWORD")
		}
		acrEnvMu.Unlock()
	}, nil
}

// UpdateChartRepo works like executing `helm repo update`
// environment `HELM_REPO_USERNAME` and `HELM_REPO_PASSWORD` are only required for ali acr repos
func (hClient *HelmClient) UpdateChartRepo(repoEntry *repo.Entry) (string, error) {
	releaseACR, err := lockACREnv(repoEntry, true)
	if err != nil {
		return "", err
	}
	defer releaseACR()

	repoMu := getRepoLock(repoEntry.Name)
	repoMu.Lock()
	defer repoMu.Unlock()
	return hClient.updateChartRepoLocked(repoEntry)
}

func (hClient *HelmClient) updateChartRepoLocked(repoEntry *repo.Entry) (string, error) {
	chartRepo, err := repo.NewChartRepository(repoEntry, hClient.Providers)
	if err != nil {
		return "", fmt.Errorf("failed to new chart repo: %s, err: %w", repoEntry.Name, err)
	}
	chartRepo.Client, err = hClient.newGetter(hClient.Providers, repoEntry.URL)
	if err != nil {
		return "", fmt.Errorf("failed to new getter for repo: %s, err: %w", repoEntry.URL, err)
	}
	chartRepo.CachePath = hClient.Settings.RepositoryCache

	// download index.yaml under per-repo lock (different repos run in parallel)
	indexFilePath, err := chartRepo.DownloadIndexFile()
	if err != nil {
		return "", err
	}

	if err := updateRepoInfoAtomically(repoEntry, hClient.Settings.RepositoryConfig); err != nil {
		return "", err
	}
	return indexFilePath, nil
}

// FetchIndexYaml fetch index.yaml from remote chart repo
// `helm repo add` and `helm repo update` will be executed
func (hClient *HelmClient) FetchIndexYaml(repoEntry *repo.Entry) (*repo.IndexFile, error) {
	hClient.lock.Lock()
	defer hClient.lock.Unlock()

	if registry.IsOCI(repoEntry.URL) {
		return &repo.IndexFile{
			Entries: make(map[string]repo.ChartVersions),
		}, nil
	}

	releaseACR, err := lockACREnv(repoEntry, true)
	if err != nil {
		return nil, err
	}
	defer releaseACR()

	repoMu := getRepoLock(repoEntry.Name)
	repoMu.Lock()
	defer repoMu.Unlock()

	indexFilePath, err := hClient.updateChartRepoLocked(repoEntry)
	if err != nil {
		return nil, err
	}
	// Read the index file for the repository to get chart information and return chart URL
	repoIndex, err := repo.LoadIndexFile(indexFilePath)
	return repoIndex, err
}

// DownloadChart works like executing `helm pull repoName/chartName --version=version'
// since pulling from OCI Registry is still considered as an EXPERIMENTAL feature
// we DO NOT support pulling charts by pulling OCI Artifacts from OCI Registry
// NOTE consider using os.execCommand('helm pull') to reduce code complexity of offering compatibility since third-party plugins CANNOT be used as SDK
// if unTar is true, no need to mkdir for destDir
// if unTar is no, your need to mkdir for destDir yourself
func (hClient *HelmClient) DownloadChart(repoEntry *repo.Entry, chartRef string, chartVersion string, destDir string, unTar bool) error {
	if unTar {
		return hClient.WithDownloadedChart(repoEntry, chartRef, chartVersion, destDir, nil)
	}
	return hClient.downloadChart(context.Background(), repoEntry, chartRef, chartVersion, destDir, false)
}

func (hClient *HelmClient) downloadChart(ctx context.Context, repoEntry *repo.Entry, chartRef string, chartVersion string, destDir string, unTar bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	hClient.lock.Lock()
	defer hClient.lock.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}

	// download chart from ocr registry
	if registry.IsOCI(repoEntry.URL) {
		log.Infof("start download chart from oci registry, chartRef: %s", chartRef)
		chartNameStr := strings.Split(chartRef, "/")
		if len(chartNameStr) < 2 {
			return fmt.Errorf("chart name is not valid")
		}
		chartRef = fmt.Sprintf("%s/%s", repoEntry.URL, chartNameStr[len(chartNameStr)-1])
		return hClient.downloadOCIChart(ctx, repoEntry, chartRef, chartVersion, destDir, unTar)
	}

	releaseACR, err := lockACREnv(repoEntry, true)
	if err != nil {
		return err
	}
	defer releaseACR()

	repoMu := getRepoLock(repoEntry.Name)
	repoMu.Lock()
	defer repoMu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}

	_, err = hClient.updateChartRepoLocked(repoEntry)
	if err != nil {
		return err
	}

	pull := action.NewPullWithOpts(action.WithConfig(&action.Configuration{}))
	pull.Username = repoEntry.Username
	pull.Password = repoEntry.Password
	pull.Version = chartVersion
	pull.Settings = generalSettings
	pull.DestDir = destDir
	pull.UntarDir = destDir
	pull.Untar = unTar
	_, err = hClient.runPull(ctx, pull, chartRef)
	return err
}

func (hClient *HelmClient) downloadOCIChart(ctx context.Context, repoEntry *repo.Entry, chartRef string, chartVersion string, destDir string, unTar bool) error {
	pullConfig := &action.Configuration{}
	var err error
	pullConfig.RegistryClient, err = registry.NewClient(
		registry.ClientOptEnableCache(true),
		registry.ClientOptDebug(true),
		registry.ClientOptWriter(os.Stdout),
	)
	if err != nil {
		return err
	}
	hostUrl := strings.TrimPrefix(repoEntry.URL, fmt.Sprintf("%s://", registry.OCIScheme))
	err = pullConfig.RegistryClient.Login(hostUrl, registry.LoginOptBasicAuth(repoEntry.Username, repoEntry.Password))
	if err != nil {
		return err
	}
	pull := action.NewPullWithOpts(action.WithConfig(pullConfig))
	pull.Username = repoEntry.Username
	pull.Password = repoEntry.Password
	pull.Version = chartVersion
	pull.Settings = generalSettings
	pull.DestDir = destDir
	pull.UntarDir = destDir
	pull.Untar = unTar
	_, err = hClient.runPull(ctx, pull, chartRef)
	return err
}

// rewrite Pull.Run in helm.sh/helm/v3/pkg/action to support proxy
func (hClient *HelmClient) runPull(ctx context.Context, p *action.Pull, chartRef string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	var out strings.Builder

	c := downloader.ChartDownloader{
		Out:     &out,
		Keyring: p.Keyring,
		Verify:  downloader.VerifyNever,
		Getters: getter.All(p.Settings),
		Options: []getter.Option{
			getter.WithBasicAuth(p.Username, p.Password),
			getter.WithPassCredentialsAll(p.PassCredentialsAll),
			getter.WithTLSClientConfig(p.CertFile, p.KeyFile, p.CaFile),
			getter.WithInsecureSkipVerifyTLS(p.InsecureSkipTLSverify),
		},
		RegistryClient:   hClient.RegistryClient,
		RepositoryConfig: p.Settings.RepositoryConfig,
		RepositoryCache:  p.Settings.RepositoryCache,
	}
	c.Options = append(c.Options, getter.WithTransport(hClient.Transport))

	if registry.IsOCI(chartRef) {
		c.Options = append(c.Options,
			getter.WithRegistryClient(hClient.RegistryClient))
	}

	if p.Verify {
		c.Verify = downloader.VerifyAlways
	} else if p.VerifyLater {
		c.Verify = downloader.VerifyLater
	}

	// If untar is set, we fetch to a tempdir, then untar and copy after
	// verification.
	dest := p.DestDir
	if p.Untar {
		var err error
		dest, err = ioutil.TempDir("", "helm-")
		if err != nil {
			return out.String(), errors.Wrap(err, "failed to untar")
		}
		defer func() {
			if err := os.RemoveAll(dest); err != nil {
				log.Warnf("Failed to clean chart download directory %s: %v", dest, err)
			}
		}()
	}

	if p.RepoURL != "" {
		chartURL, err := repo.FindChartInAuthAndTLSAndPassRepoURL(p.RepoURL, p.Username, p.Password, chartRef, p.Version, p.CertFile, p.KeyFile, p.CaFile, p.InsecureSkipTLSverify, p.PassCredentialsAll, getter.All(p.Settings))
		if err != nil {
			return out.String(), err
		}
		chartRef = chartURL
	}

	if err := ctx.Err(); err != nil {
		return out.String(), err
	}
	// shortcut: Helm DownloadTo cannot interrupt an in-flight pull; use a context-aware downloader if needed.
	saved, v, err := c.DownloadTo(chartRef, p.Version, dest)
	if ctxErr := ctx.Err(); ctxErr != nil {
		return out.String(), ctxErr
	}
	if err != nil {
		return out.String(), err
	}

	if p.Verify {
		for name := range v.SignedBy.Identities {
			fmt.Fprintf(&out, "Signed by: %v\n", name)
		}
		fmt.Fprintf(&out, "Using Key With Fingerprint: %X\n", v.SignedBy.PrimaryKey.Fingerprint)
		fmt.Fprintf(&out, "Chart Hash Verified: %s\n", v.FileHash)
	}

	// After verification, untar the chart into the requested directory.
	if p.Untar {
		ud := p.UntarDir
		if !filepath.IsAbs(ud) {
			ud = filepath.Join(p.DestDir, ud)
		}
		return out.String(), expandDownloadedChart(ctx, saved, ud)
	}
	return out.String(), nil
}

func (hClient *HelmClient) pushAcrChart(repoEntry *repo.Entry, chartPath string) error {
	base := filepath.Join(hClient.Settings.PluginsDirectory, "helm-acr")
	prog := exec.Command(filepath.Join(base, "bin/helm-cm-push"), chartPath, repoEntry.Name)
	plugin.SetupPluginEnv(hClient.Settings, "cm-push", base)
	prog.Env = os.Environ()
	buf := bytes.NewBuffer(nil)
	prog.Stdout = buf
	prog.Stderr = buf
	if err := prog.Run(); err != nil {
		if eErr, ok := err.(*exec.ExitError); ok {
			return fmt.Errorf("plugin exited with error: %s %s", string(eErr.Stderr), buf.String())
		}
		return fmt.Errorf("%s %s", err, buf.String())
	}
	return nil
}

const chartMuseumPushTimeout = 10 * time.Minute

func loadChartMuseumContextPath(indexFilePath string) (string, error) {
	index, err := repo.LoadIndexFile(indexFilePath)
	if err != nil {
		return "", fmt.Errorf("failed to load chart repo index: %w", err)
	}

	contextPathValue, ok := index.ServerInfo["contextPath"]
	if !ok {
		return "", nil
	}
	contextPath, ok := contextPathValue.(string)
	if !ok {
		return "", fmt.Errorf("invalid chart repo context path: expected string, got %T", contextPathValue)
	}
	return contextPath, nil
}

func (hClient *HelmClient) pushChartMuseum(ctx context.Context, repoEntry *repo.Entry, chartPath, contextPath string, proxy *Proxy) error {
	chartClient := &http.Client{Timeout: chartMuseumPushTimeout}
	if proxy.Enabled {
		transport, err := util.NewTransport(proxy.URL, "", "", "", false, proxy.ProxyURL)
		if err != nil {
			return fmt.Errorf("failed to new transport, err: %s", err)
		}
		chartClient.Transport = transport
	}

	u, err := url.Parse(repoEntry.URL)
	if err != nil {
		return err
	}
	u.Path = path.Join(contextPath, "api", strings.TrimPrefix(u.Path, contextPath), "charts")

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("chart", chartPath)
	if err != nil {
		return err
	}
	chartFile, err := os.Open(chartPath)
	if err != nil {
		return err
	}
	if _, err = io.Copy(part, chartFile); err != nil {
		chartFile.Close()
		return err
	}
	if err = chartFile.Close(); err != nil {
		return err
	}
	if err = writer.Close(); err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	if repoEntry.Username != "" && repoEntry.Password != "" {
		req.SetBasicAuth(repoEntry.Username, repoEntry.Password)
	}

	resp, err := chartClient.Do(req)
	if err != nil {
		return fmt.Errorf("failed to prepare pushing chart: %s, error: %w", chartPath, err)

	}

	defer resp.Body.Close()
	err = handlePushResponse(resp)
	if err != nil {
		return fmt.Errorf("failed to push chart: %s, error: %w", chartPath, err)
	}
	return nil
}

func (hClient *HelmClient) pushOCIRegistry(repoEntry *repo.Entry, chartPath string) error {
	var err error

	// From https://github.com/google/go-containerregistry/blob/31786c6cbb82d6ec4fb8eb79cd9387905130534e/pkg/v1/remote/options.go#L87
	transport := &http.Transport{
		DialContext: (&net.Dialer{
			// By default we wrap the transport in retries, so reduce the
			// default dial timeout to 5s to avoid 5x 30s of connection
			// timeouts when doing the "ping" on certain http registries.
			Timeout:   5 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          100,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}

	if hClient.Transport != nil {
		transport.Proxy = hClient.Transport.Proxy
		transport.TLSClientConfig = hClient.Transport.TLSClientConfig
	}

	// copy from helm.sh/helm/v3/pkg/registry
	httpclient := &http.Client{
		Transport: transport,
	}

	pushConfig := &action.Configuration{}
	pushConfig.RegistryClient, err = registry.NewClient(
		registry.ClientOptEnableCache(true),
		registry.ClientOptDebug(true),
		registry.ClientOptWriter(os.Stdout),
		registry.ClientOptHTTPClient(httpclient),
	)

	hostUrl := strings.TrimPrefix(repoEntry.URL, fmt.Sprintf("%s://", registry.OCIScheme))
	err = pushConfig.RegistryClient.Login(hostUrl, registry.LoginOptBasicAuth(repoEntry.Username, repoEntry.Password))
	if err != nil {
		return err
	}

	push := action.NewPushWithOpts(action.WithPushConfig(pushConfig))
	push.Settings = generalSettings
	_, err = push.Run(chartPath, repoEntry.URL)
	return err
}

func getChartmuseumError(b []byte, code int) error {
	var er struct {
		Error string `json:"error"`
	}
	err := json.Unmarshal(b, &er)
	if err != nil || er.Error == "" {
		return fmt.Errorf("%d: could not properly parse response JSON: %s", code, string(b))
	}
	return fmt.Errorf("chart museum errCode: %d, err: %s", code, er.Error)
}

func handlePushResponse(resp *http.Response) error {
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusAccepted {
		b, err := ioutil.ReadAll(resp.Body)
		if err != nil {
			return err
		}
		return getChartmuseumError(b, resp.StatusCode)
	}
	log.Info("push chart to chart repo done")
	return nil
}

func (hClient *HelmClient) PushChart(repoEntry *repo.Entry, chartPath string, proxy *Proxy) error {
	hClient.lock.Lock()
	defer hClient.lock.Unlock()
	repoUrl, err := url.Parse(repoEntry.URL)
	if err != nil {
		return fmt.Errorf("failed to parse repo url: %s, err: %w", repoEntry.URL, err)
	}
	if repoUrl.Scheme == "acr" {
		releaseACR, err := lockACREnv(repoEntry, false)
		if err != nil {
			return err
		}
		defer releaseACR()
		return hClient.pushAcrChart(repoEntry, chartPath)
	} else if repoUrl.Scheme == registry.OCIScheme {
		return hClient.pushOCIRegistry(repoEntry, chartPath)
	} else {
		repoMu := getRepoLock(repoEntry.Name)
		repoMu.Lock()
		indexFilePath, err := hClient.updateChartRepoLocked(repoEntry)
		if err != nil {
			repoMu.Unlock()
			return err
		}
		contextPath, err := loadChartMuseumContextPath(indexFilePath)
		repoMu.Unlock()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), chartMuseumPushTimeout)
		defer cancel()
		return hClient.pushChartMuseum(ctx, repoEntry, chartPath, contextPath, proxy)
	}
}

func (hClient *HelmClient) GetChartValues(repoEntry *repo.Entry, projectName, releaseName, chartRepo, chartName, chartVersion string, isProduction bool) (string, error) {
	dest := config.LocalServicePathWithRevision(projectName, releaseName, chartVersion, isProduction)
	var values []byte
	err := hClient.WithDownloadedChart(repoEntry, chartRepo+"/"+chartName, chartVersion, dest, func(ctx context.Context, chartPath string) error {
		var err error
		values, err = util.ReadValuesYAML(os.DirFS(dest), chartName, log.SugaredLogger())
		return err
	})
	return string(values), err
}

// WarmCapabilities pre-populates ActionConfig.Capabilities once so cloned worker
// clients can inherit a copy without repeating cluster API discovery.
func (hClient *HelmClient) WarmCapabilities() error {
	if hClient == nil || hClient.HelmClient == nil || hClient.ActionConfig == nil {
		return nil
	}
	if hClient.ActionConfig.Capabilities != nil || hClient.ActionConfig.RESTClientGetter == nil {
		return nil
	}
	dc, err := hClient.ActionConfig.RESTClientGetter.ToDiscoveryClient()
	if err != nil {
		return errors.Wrap(err, "could not get Kubernetes discovery client")
	}
	dc.Invalidate()
	kubeVersion, err := dc.ServerVersion()
	if err != nil {
		return errors.Wrap(err, "could not get server version from Kubernetes")
	}
	apiVersions, err := action.GetVersionSet(dc)
	if err != nil && !discovery.IsGroupDiscoveryFailedError(err) {
		return errors.Wrap(err, "could not get apiVersions from Kubernetes")
	}
	hClient.ActionConfig.Capabilities = &helmchartutil.Capabilities{
		APIVersions: apiVersions,
		KubeVersion: helmchartutil.KubeVersion{
			Version: kubeVersion.GitVersion,
			Major:   kubeVersion.Major,
			Minor:   kubeVersion.Minor,
		},
		HelmVersion: helmchartutil.DefaultCapabilities.HelmVersion,
	}
	return nil
}

func containsCRDManifest(manifest string) bool {
	if !strings.Contains(manifest, "CustomResourceDefinition") {
		return false
	}
	for _, line := range strings.Split(manifest, "\n") {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "kind:") {
			continue
		}
		val := strings.TrimSpace(strings.TrimPrefix(trimmed, "kind:"))
		val = strings.Trim(val, `"'`)
		if val == "CustomResourceDefinition" {
			return true
		}
	}
	return false
}

func (hClient *HelmClient) markCRDsChanged() {
	if hClient == nil {
		return
	}
	if hClient.restClientGetter != nil {
		hClient.restClientGetter.markCRDsChanged()
		return
	}
	hClient.crdsChanged.Store(true)
}

// ConsumeCRDsChanged reports whether this client or any clone sharing its
// discovery cache installed or upgraded CRDs since the last check, resetting the flag.
func (hClient *HelmClient) ConsumeCRDsChanged() bool {
	if hClient == nil {
		return false
	}
	if hClient.restClientGetter != nil {
		return hClient.restClientGetter.consumeCRDsChanged()
	}
	return hClient.crdsChanged.Swap(false)
}

// RefreshCapabilities invalidates cached discovery and RESTMapper state and
// re-populates ActionConfig.Capabilities from the cluster.
func (hClient *HelmClient) RefreshCapabilities() error {
	if hClient == nil || hClient.HelmClient == nil || hClient.ActionConfig == nil {
		return nil
	}
	hClient.invalidateBeforeTemplateRender()
	return hClient.WarmCapabilities()
}

func (hClient *HelmClient) invalidateBeforeTemplateRender() {
	if hClient == nil {
		return
	}
	if hClient.restClientGetter != nil {
		hClient.restClientGetter.InvalidateDiscovery()
	}
	if hClient.HelmClient != nil && hClient.ActionConfig != nil {
		hClient.ActionConfig.Capabilities = nil
	}
}

// NOTE: When using this method, pay attention to whether restConfig is present in the original client.
func (hClient *HelmClient) Clone() (*HelmClient, error) {
	return hClient.cloneWithGetter(nil)
}

// CloneWithSharedDiscovery clones a worker HelmClient with independent ActionConfig,
// KubeClient, Releases, and Capabilities copy, while sharing the batch's thread-safe
// cached Discovery client, RESTMapper, and CRD change tracker.
func (hClient *HelmClient) CloneWithSharedDiscovery() (*HelmClient, error) {
	return hClient.cloneWithGetter(hClient.restClientGetter)
}

func (hClient *HelmClient) cloneWithGetter(sharedGetter *cachedRESTClientGetter) (*HelmClient, error) {
	ret, err := newClientFromRestConfWithGetter(hClient.RestConfig, hClient.Namespace, sharedGetter)
	if err != nil {
		return nil, err
	}
	ret.kubeClient = hClient.kubeClient
	ret.ClusterID = hClient.ClusterID
	ret.KubeVersion = hClient.KubeVersion
	if hClient.HelmClient != nil && hClient.ActionConfig != nil && hClient.ActionConfig.Capabilities != nil && ret.ActionConfig != nil {
		ret.ActionConfig.Capabilities = hClient.ActionConfig.Capabilities.Copy()
	}
	return ret, nil
}

func (hClient *HelmClient) GetKubeClient() (client.Client, error) {
	if hClient.kubeClient == nil {
		return nil, fmt.Errorf("kubeClient is not initialized")
	}
	return hClient.kubeClient, nil
}

// mergeInstallOptions merges values of the provided chart to helm install options used by the client.
func mergeInstallOptions(chartSpec *hc.ChartSpec, installOptions *action.Install) {
	installOptions.CreateNamespace = chartSpec.CreateNamespace
	installOptions.DisableHooks = chartSpec.DisableHooks
	installOptions.Replace = chartSpec.Replace
	installOptions.Wait = chartSpec.Wait
	installOptions.DependencyUpdate = chartSpec.DependencyUpdate
	installOptions.Timeout = chartSpec.Timeout
	installOptions.Namespace = chartSpec.Namespace
	installOptions.ReleaseName = chartSpec.ReleaseName
	installOptions.Version = chartSpec.Version
	installOptions.GenerateName = chartSpec.GenerateName
	installOptions.NameTemplate = chartSpec.NameTemplate
	installOptions.Atomic = chartSpec.Atomic
	installOptions.SkipCRDs = chartSpec.SkipCRDs
	installOptions.DryRun = chartSpec.DryRun
	installOptions.SubNotes = chartSpec.SubNotes
}

// mergeUpgradeOptions merges values of the provided chart to helm upgrade options used by the client.
func mergeUpgradeOptions(chartSpec *hc.ChartSpec, upgradeOptions *action.Upgrade) {
	upgradeOptions.Version = chartSpec.Version
	upgradeOptions.Namespace = chartSpec.Namespace
	upgradeOptions.Timeout = chartSpec.Timeout
	upgradeOptions.Wait = chartSpec.Wait
	upgradeOptions.DisableHooks = chartSpec.DisableHooks
	upgradeOptions.Force = chartSpec.Force
	upgradeOptions.ResetValues = chartSpec.ResetValues
	upgradeOptions.ReuseValues = chartSpec.ReuseValues
	upgradeOptions.Recreate = chartSpec.Recreate
	upgradeOptions.MaxHistory = chartSpec.MaxHistory
	upgradeOptions.Atomic = chartSpec.Atomic
	upgradeOptions.CleanupOnFail = chartSpec.CleanupOnFail
	upgradeOptions.DryRun = chartSpec.DryRun
	upgradeOptions.SubNotes = chartSpec.SubNotes
}

type Proxy struct {
	Enabled  bool
	URL      string
	ProxyURL string
}
