/*
Copyright 2023 The KodeRover Authors.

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

package kube

import (
	"context"
	"fmt"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/hashicorp/go-multierror"
	pkgconfig "github.com/koderover/zadig/v2/pkg/config"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/tool/clientmanager"
	mongotool "github.com/koderover/zadig/v2/pkg/tool/mongo"
	helmclient "github.com/mittwald/go-helm-client"
	"github.com/pkg/errors"
	"go.uber.org/zap"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chart/loader"
	"helm.sh/helm/v3/pkg/release"
	"helm.sh/helm/v3/pkg/releaseutil"
	versionedclient "istio.io/client-go/pkg/clientset/versioned"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	templatemodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models/template"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	templaterepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb/template"
	helmservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/helm"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/notify"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/repository"
	commonutil "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/util"
	"github.com/koderover/zadig/v2/pkg/tool/cache"
	helmtool "github.com/koderover/zadig/v2/pkg/tool/helmclient"
	"github.com/koderover/zadig/v2/pkg/tool/kube/getter"
	kubeutil "github.com/koderover/zadig/v2/pkg/tool/kube/util"
	"github.com/koderover/zadig/v2/pkg/tool/log"
	"github.com/koderover/zadig/v2/pkg/types"
	"github.com/koderover/zadig/v2/pkg/util"
	"github.com/koderover/zadig/v2/pkg/util/fs"
)

type IntervalExecutorHandler func(data *ReleaseInstallParam, isRetry bool, log *zap.SugaredLogger) error
type DeploySvcFilter func(svc *commonmodels.ProductService) bool

type ReleaseInstallParam struct {
	ProductName    string
	Namespace      string
	ReleaseName    string
	MergedValues   string
	IsChartInstall bool
	RenderChart    *templatemodels.ServiceRender
	ServiceObj     *commonmodels.Service
	ProdService    *commonmodels.ProductService
	Timeout        int
	DryRun         bool
	Production     bool
	MaxHistory     int
	// SkipUpgradeCRDs skips upgrading the CRDs in the chart's crds/ directory; zero value keeps the default behavior.
	SkipUpgradeCRDs bool
}

// SkipUpgradeCRDsFunc decides per service whether to skip upgrading CRDs; nil keeps upgrading CRDs.
type SkipUpgradeCRDsFunc func(render *templatemodels.ServiceRender) bool

const defaultHelmDeployConcurrency = 5

func helmDeployConcurrency() int {
	concurrency := pkgconfig.HelmDeployConcurrency()
	if concurrency <= 0 {
		return defaultHelmDeployConcurrency
	}
	return concurrency
}

// SkipUpgradeCRDsForAll applies the same CRD upgrade decision to every service.
func SkipUpgradeCRDsForAll(skip bool) SkipUpgradeCRDsFunc {
	if !skip {
		return nil
	}
	return func(*templatemodels.ServiceRender) bool { return true }
}

const maxGlobalHelmUpgradeConcurrency = 6

var globalHelmUpgradeSem = make(chan struct{}, maxGlobalHelmUpgradeConcurrency)

func InstallOrUpgradeHelmChartWithValues(param *ReleaseInstallParam, isRetry bool, helmClient *helmtool.HelmClient) error {
	return InstallOrUpgradeHelmChartWithValuesWithContext(context.Background(), param, isRetry, helmClient)
}

func InstallOrUpgradeHelmChartWithValuesWithContext(ctx context.Context, param *ReleaseInstallParam, isRetry bool, helmClient *helmtool.HelmClient) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case globalHelmUpgradeSem <- struct{}{}:
		defer func() { <-globalHelmUpgradeSem }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Helm can continue in the background after cancellation. Only cancel while queued.
	ctx = context.WithoutCancel(ctx)

	namespace, valuesYaml, renderChart, serviceObj := param.Namespace, param.MergedValues, param.RenderChart, param.ServiceObj
	chartPath, err := PreLoadHelmServiceChart(serviceObj, param.Production, &chartInstantiateDeploy{
		ChartName:                renderChart.ChartName,
		ChartVersion:             renderChart.ChartVersion,
		isChartInstantiateDeploy: param.IsChartInstall,
	})
	if err != nil {
		return err
	}

	chartSpec := &helmclient.ChartSpec{
		ReleaseName:   param.ReleaseName,
		ChartName:     chartPath,
		Namespace:     namespace,
		Version:       renderChart.ChartVersion,
		ValuesYaml:    valuesYaml,
		UpgradeCRDs:   !param.SkipUpgradeCRDs,
		CleanupOnFail: true,
		MaxHistory:    param.MaxHistory,
	}
	if isRetry {
		chartSpec.Replace = true
	}
	if param.Timeout > 0 {
		chartSpec.Timeout = time.Second * time.Duration(param.Timeout)
	}

	stuckDeployments, stuckStatefulSets, err := getStuckWorkload(helmClient, chartSpec)
	if err != nil {
		return fmt.Errorf("failed to get stuck workloads: %s", err)
	}

	// If the target environment is a shared environment and a sub env, we need to clear the deployed K8s Service.
	err = EnsureDeletePreCreatedServices(ctx, param.ProductName, param.Namespace, chartSpec, helmClient)
	if err != nil {
		return fmt.Errorf("failed to ensure deleting pre-created K8s Services for product %q in namespace %q: %s", param.ProductName, param.Namespace, err)
	}

	var release *release.Release
	release, err = helmClient.InstallOrUpgradeChart(ctx, chartSpec, nil)
	if err != nil {
		err = errors.WithMessagef(
			err,
			"failed to install or upgrade helm chart %s/%s",
			namespace, serviceObj.ServiceName)
		return err
	} else {
		err = EnsureZadigServiceByManifest(ctx, param.ProductName, param.Namespace, release.Manifest)
		if err != nil {
			err = errors.WithMessagef(err, "failed to ensure Zadig Service, err: %s", err)
			return err
		}
	}

	if len(stuckDeployments) > 0 || len(stuckStatefulSets) > 0 {
		var clientSet *kubernetes.Clientset
		if helmClient.ClusterID != "" {
			clientSet, err = clientmanager.NewKubeClientManager().GetKubernetesClientSet(helmClient.ClusterID)
			if err != nil {
				log.Warnf("failed to get cached kubernetes client set for cluster %s, falling back to RestConfig: %v", helmClient.ClusterID, err)
			}
		}
		if clientSet == nil {
			restCfg := helmClient.RestConfig
			if restCfg == nil {
				return fmt.Errorf("failed to get kubernetes client set, err: helm client rest config is nil")
			}
			clientSet, err = kubernetes.NewForConfig(restCfg)
			if err != nil {
				return fmt.Errorf("failed to get kubernetes client set, err: %v", err)
			}
		}
		err = cleanupStuckWorkloads(clientSet, stuckDeployments, stuckStatefulSets, log.SugaredLogger())
		if err != nil {
			return fmt.Errorf("failed to cleanup stuck workloads, err: %v", err)
		}
	}

	return nil
}

func getStuckWorkload(helmClient *helmtool.HelmClient, chartSpec *helmclient.ChartSpec) ([]*appsv1.Deployment, []*appsv1.StatefulSet, error) {
	var templateOptions *helmclient.HelmTemplateOptions
	if helmClient != nil && helmClient.KubeVersion != nil {
		templateOptions = &helmclient.HelmTemplateOptions{KubeVersion: helmClient.KubeVersion}
	}

	manifestBytes, err := helmClient.TemplateChart(chartSpec, templateOptions)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to template chart %s/%s, err: %s", chartSpec.ReleaseName, chartSpec.ChartName, err)
	}

	_, resourceMap, err := ManifestToUnstructured(string(manifestBytes))
	if err != nil {
		return nil, nil, fmt.Errorf("failed to convert manifest to unstructured: %v", err)
	}

	kubeClient, err := helmClient.GetKubeClient()
	if err != nil {
		return nil, nil, fmt.Errorf("failed to get kube client: %s", err)
	}

	stuckDeployments := make([]*appsv1.Deployment, 0)
	stuckStatefulSets := make([]*appsv1.StatefulSet, 0)
	for _, resource := range resourceMap {
		if resource.Unstructured.GetKind() == setting.Deployment {
			existingDeploy, deployExists, getErr := getter.GetDeployment(chartSpec.Namespace, resource.Unstructured.GetName(), kubeClient)
			isStuck := false
			if getErr != nil {
				log.Warnf("Failed to get existing Deployment %s/%s: %v", chartSpec.Namespace, resource.Unstructured.GetName(), getErr)
			} else if deployExists {
				isStuck = IsDeploymentStuckInUpdate(existingDeploy, log.SugaredLogger())
				if isStuck {
					stuckDeployments = append(stuckDeployments, existingDeploy)
				}
			}
		} else if resource.Unstructured.GetKind() == setting.StatefulSet {
			existingSts, stsExists, getErr := getter.GetStatefulSet(chartSpec.Namespace, resource.Unstructured.GetName(), kubeClient)
			if getErr != nil {
				log.Warnf("Failed to get existing StatefulSet %s/%s: %v", chartSpec.Namespace, resource.Unstructured.GetName(), getErr)
			} else if stsExists {
				isStuck := IsStatefulSetStuckInUpdate(existingSts, log.SugaredLogger())
				if isStuck {
					stuckStatefulSets = append(stuckStatefulSets, existingSts)
				}
			}
		}
	}
	return stuckDeployments, stuckStatefulSets, nil
}

func cleanupStuckWorkloads(clientSet *kubernetes.Clientset, stuckDeployments []*appsv1.Deployment, stuckStatefulSets []*appsv1.StatefulSet, logger *zap.SugaredLogger) error {
	var err error
	for _, deploy := range stuckDeployments {
		err = HandleStuckDeployment(deploy, clientSet, logger)
		if err != nil {
			err = fmt.Errorf("failed to handle stuck deployment, name: %s, error: %v", deploy.Name, err)
			return err
		}
	}
	for _, sts := range stuckStatefulSets {
		err = HandleStuckStatefulSet(sts, clientSet, logger)
		if err != nil {
			err = fmt.Errorf("failed to handle stuck statefulset, name: %s, error: %v", sts.Name, err)
			return err
		}
	}
	return nil
}

type chartInstantiateDeploy struct {
	ChartName                string
	ChartVersion             string
	isChartInstantiateDeploy bool
}

func PreLoadHelmServiceChart(service *commonmodels.Service, production bool, chartInstantiateDeploy *chartInstantiateDeploy) (string, error) {
	base := config.LocalServicePathWithRevision(service.ProductName, service.ServiceName, fmt.Sprint(service.Revision), production)
	if chartInstantiateDeploy != nil && chartInstantiateDeploy.isChartInstantiateDeploy {
		base = config.LocalServicePathWithRevision(service.ProductName, service.ServiceName, chartInstantiateDeploy.ChartVersion, production)
	}
	if err := commonutil.PreloadServiceManifestsByRevision(base, service, production); err != nil {
		return "", fmt.Errorf("failed to load chart archive for service %s/%s revision %d, production %t: %w", service.ProductName, service.ServiceName, service.Revision, production, err)
	}

	chartFullPath := filepath.Join(base, service.ServiceName)
	if chartInstantiateDeploy != nil && chartInstantiateDeploy.isChartInstantiateDeploy {
		chartFullPath = filepath.Join(base, chartInstantiateDeploy.ChartName)
	}
	// Read the chart to ensure the archived files are readable and valid.
	var ch *chart.Chart
	err := helmtool.WithChartReadLock(chartFullPath, func() error {
		var loadErr error
		ch, loadErr = loader.Load(chartFullPath)
		return loadErr
	})
	if err != nil {
		return "", fmt.Errorf("failed to load chart for service %s/%s revision %d: %w", service.ProductName, service.ServiceName, service.Revision, err)
	}
	// Require the actual chart version to match the selected service template when a version is specified.
	if service.HelmChart != nil && service.HelmChart.Version != "" && ch.Metadata.Version != service.HelmChart.Version {
		return "", fmt.Errorf("chart version mismatch for service %s/%s revision %d: expected %s, got %s", service.ProductName, service.ServiceName, service.Revision, service.HelmChart.Version, ch.Metadata.Version)
	}
	chartPath, err := fs.RelativeToCurrentPath(chartFullPath)
	if err != nil {
		log.Errorf("Failed to get relative path %s, err: %s", chartFullPath, err)
		return "", err
	}
	return chartPath, err
}

func UninstallServiceByName(helmClient helmclient.Client, serviceName string, env *commonmodels.Product, revision int64, force bool) error {
	revisionSvc, err := repository.QueryTemplateService(&commonrepo.ServiceFindOption{
		ServiceName: serviceName,
		Revision:    revision,
		ProductName: env.ProductName,
	}, env.Production)
	if err != nil {
		return fmt.Errorf("failed to find service: %s with revision: %d, err: %s", serviceName, revision, err)
	}
	return UninstallService(helmClient, env, revisionSvc, force)
}

// UninstallService uninstall release deployed by zadig
func UninstallService(helmClient helmclient.Client, env *commonmodels.Product, revisionSvc *commonmodels.Service, force bool) error {
	releaseName := util.GeneReleaseName(revisionSvc.GetReleaseNaming(), env.ProductName, env.Namespace, env.EnvName, revisionSvc.ServiceName)

	err := EnsureDeleteZadigServiceByHelmRelease(context.TODO(), env, releaseName, helmClient)
	if err != nil {
		return fmt.Errorf("failed to ensure delete Zadig Service by helm release: %s", err)
	}

	return helmClient.UninstallRelease(&helmclient.ChartSpec{
		ReleaseName: releaseName,
		Namespace:   env.Namespace,
		Wait:        true,
		Force:       force,
		Timeout:     time.Second * 10,
	})
}

// UninstallService uninstall release deployed by zadig
func UninstallRelease(helmClient helmclient.Client, env *commonmodels.Product, releaseName string, force bool) error {
	err := EnsureDeleteZadigServiceByHelmRelease(context.TODO(), env, releaseName, helmClient)
	if err != nil {
		return fmt.Errorf("failed to ensure delete Zadig Service by helm release: %s", err)
	}

	return helmClient.UninstallRelease(&helmclient.ChartSpec{
		ReleaseName: releaseName,
		Namespace:   env.Namespace,
		Wait:        true,
		Force:       force,
		Timeout:     time.Second * 10,
	})
}

// 1. Uninstall related resources
// 2. Delete service info from database
func DeleteHelmReleaseFromEnv(userName, requestID string, productInfo *commonmodels.Product, releaseNames []string, isDelete bool, log *zap.SugaredLogger) error {

	helmSvcOfflineLock := cache.NewRedisLock(fmt.Sprintf("product_svc_offline:%s:%s", productInfo.ProductName, productInfo.EnvName))

	helmSvcOfflineLock.Lock()
	defer helmSvcOfflineLock.Unlock()

	log.Infof("remove releases from env, releaseNames: %v", releaseNames)

	helmClient, err := helmtool.NewClientFromNamespace(productInfo.ClusterID, productInfo.Namespace)
	if err != nil {
		return err
	}

	ctx := context.TODO()
	kclient, err := clientmanager.NewKubeClientManager().GetControllerRuntimeClient(productInfo.ClusterID)
	if err != nil {
		return err
	}

	istioClient, err := clientmanager.NewKubeClientManager().GetIstioClientSet(productInfo.ClusterID)
	if err != nil {
		return err
	}

	releaseNameSet := sets.NewString(releaseNames...)
	prodSvcMap := productInfo.GetServiceMap()
	prodChartSvcMap := productInfo.GetChartServiceMap()
	releaseToServiceNameMap, err := commonutil.GetReleaseNameToServiceNameMap(productInfo)
	if err != nil {
		return fmt.Errorf("failed to get release name to service name map, err: %s", err)
	}
	serviceNameToProdSvcMap := make(map[string]*commonmodels.ProductService)
	releaseNameToChartProdSvcMap := make(map[string]*commonmodels.ProductService)
	for releaseName, serviceName := range releaseToServiceNameMap {
		if !releaseNameSet.Has(releaseName) {
			continue
		}
		if prodSvcMap[serviceName] == nil {
			releaseNameToChartProdSvcMap[releaseName] = prodChartSvcMap[releaseName]
		} else {
			if prodSvcMap[serviceName] == nil {
				return fmt.Errorf("failed to find service %s(release %s) in product %s", serviceName, releaseName, productInfo.ProductName)
			}
			serviceNameToProdSvcMap[serviceName] = prodSvcMap[serviceName]
		}
	}

	newSevices := make([][]*commonmodels.ProductService, 0)
	for _, serviceGroup := range productInfo.Services {
		var group []*commonmodels.ProductService
		for _, service := range serviceGroup {
			if !service.FromZadig() {
				if _, ok := releaseNameToChartProdSvcMap[service.ReleaseName]; !ok {
					group = append(group, service)
				}
			} else {
				if _, ok := serviceNameToProdSvcMap[service.ServiceName]; !ok {
					group = append(group, service)
				}
			}
		}
		newSevices = append(newSevices, group)
	}
	productInfo.Services = newSevices
	err = helmservice.UpdateAllServicesInEnv(productInfo.ProductName, productInfo.EnvName, productInfo.Services, productInfo.Production, userName)
	if err != nil {
		log.Errorf("UpdateHelmProductServices error: %v", err)
		return err
	}

	// services deployed by zadig
	for _, prodSvc := range serviceNameToProdSvcMap {
		if !commonutil.ServiceIsDeployed(prodSvc.ServiceName, productInfo.ServiceDeployStrategy) {
			continue
		}
		delete(productInfo.ServiceDeployStrategy, prodSvc.ServiceName)
	}

	for _, prodSvc := range releaseNameToChartProdSvcMap {
		if !commonutil.ReleaseDeployed(prodSvc.ReleaseName, productInfo.ServiceDeployStrategy) {
			continue
		}
		delete(productInfo.ServiceDeployStrategy, commonutil.GetReleaseDeployStrategyKey(prodSvc.ReleaseName))
	}

	err = commonrepo.NewProductColl().UpdateDeployStrategy(productInfo.EnvName, productInfo.ProductName, productInfo.ServiceDeployStrategy, userName)
	if err != nil {
		log.Errorf("failed to update product deploy strategy, err: %s", err)
	}

	go func() {
		failedServices := sync.Map{}
		wg := sync.WaitGroup{}

		for _, prodSvc := range serviceNameToProdSvcMap {
			if !commonutil.ServiceIsDeployed(prodSvc.ServiceName, productInfo.ServiceDeployStrategy) || !isDelete {
				continue
			}
			wg.Add(1)
			go func(product *models.Product, prodSvc *commonmodels.ProductService) {
				defer wg.Done()
				templateSvc, err := repository.QueryTemplateService(&commonrepo.ServiceFindOption{ServiceName: prodSvc.ServiceName, Revision: prodSvc.Revision, ProductName: product.ProductName}, productInfo.Production)
				if err != nil {
					failedServices.Store(prodSvc.ServiceName, err.Error())
					return
				}
				if errUninstall := UninstallService(helmClient, productInfo, templateSvc, false); errUninstall != nil {
					errStr := fmt.Sprintf("helm uninstall service %s err: %s", prodSvc.ServiceName, errUninstall)
					failedServices.Store(prodSvc.ServiceName, errStr)
					log.Error(errStr)
				}
			}(productInfo, prodSvc)
		}
		for releaseName, prodSvc := range releaseNameToChartProdSvcMap {
			if !commonutil.ReleaseDeployed(prodSvc.ReleaseName, productInfo.ServiceDeployStrategy) || !isDelete {
				continue
			}
			wg.Add(1)
			go func(product *models.Product, releaseName string) {
				defer wg.Done()
				if errUninstall := UninstallRelease(helmClient, productInfo, releaseName, false); errUninstall != nil {
					errStr := fmt.Sprintf("helm uninstall release %s err: %s", releaseName, errUninstall)
					failedServices.Store(releaseName, errStr)
					log.Error(errStr)
				}
			}(productInfo, releaseName)
		}
		wg.Wait()
		errList := make([]string, 0)
		failedServices.Range(func(key, value interface{}) bool {
			errList = append(errList, value.(string))
			return true
		})
		// send err message to user
		if len(errList) > 0 {
			title := fmt.Sprintf("[%s] 的 [%s] 环境服务删除失败", productInfo.ProductName, productInfo.EnvName)
			notify.SendErrorMessage(userName, title, requestID, errors.New(strings.Join(errList, "\n")), log)
		}

		if productInfo.ShareEnv.Enable && !productInfo.ShareEnv.IsBase {
			err = EnsureGrayEnvConfig(ctx, productInfo, kclient, istioClient)
			if err != nil {
				log.Errorf("Failed to ensure gray env config: %s", err)
			}
		} else if productInfo.IstioGrayscale.Enable && !productInfo.IstioGrayscale.IsBase {
			err = EnsureFullPathGrayScaleConfig(ctx, productInfo, kclient, istioClient)
			if err != nil {
				log.Errorf("Failed to ensure full path gray scale config: %s", err)
			}
		}
	}()
	return nil
}

// DeleteHelmServiceFromEnv deletes the service from the environment
// 1. Uninstall related resources
// 2. Delete service info from database
func DeleteHelmServiceFromEnv(userName, requestID string, productInfo *commonmodels.Product, serviceNames []string, isDelete bool, log *zap.SugaredLogger) error {
	helmSvcOfflineLock := cache.NewRedisLock(fmt.Sprintf("product_svc_offline:%s:%s", productInfo.ProductName, productInfo.EnvName))

	helmSvcOfflineLock.Lock()
	defer helmSvcOfflineLock.Unlock()

	log.Infof("remove svc from env, svc: %v", serviceNames)

	helmClient, err := helmtool.NewClientFromNamespace(productInfo.ClusterID, productInfo.Namespace)
	if err != nil {
		return err
	}

	ctx := context.TODO()
	kclient, err := clientmanager.NewKubeClientManager().GetControllerRuntimeClient(productInfo.ClusterID)
	if err != nil {
		return err
	}

	istioClient, err := clientmanager.NewKubeClientManager().GetIstioClientSet(productInfo.ClusterID)
	if err != nil {
		return err
	}

	deleteServiceSet := sets.NewString(serviceNames...)
	deletedSvcRevision := make(map[string]int64)

	newServices := make([][]*commonmodels.ProductService, 0)
	for _, serviceGroup := range productInfo.Services {
		var group []*commonmodels.ProductService
		for _, service := range serviceGroup {
			if !deleteServiceSet.Has(service.ServiceName) {
				group = append(group, service)
			} else {
				deletedSvcRevision[service.ServiceName] = service.Revision
			}
		}
		newServices = append(newServices, group)
	}
	productInfo.Services = newServices
	err = helmservice.UpdateAllServicesInEnv(productInfo.ProductName, productInfo.EnvName, productInfo.Services, productInfo.Production, userName)
	if err != nil {
		err = fmt.Errorf("UpdateHelmProductServices error: %v", err)
		log.Error(err)
		return err
	}

	// services deployed by zadig
	deployedSvcs := sets.NewString()
	for _, svc := range serviceNames {
		if !commonutil.ServiceIsDeployed(svc, productInfo.ServiceDeployStrategy) {
			continue
		}
		deployedSvcs.Insert(svc)
	}

	for _, singleName := range serviceNames {
		delete(productInfo.ServiceDeployStrategy, singleName)
	}
	err = commonrepo.NewProductColl().UpdateDeployStrategy(productInfo.EnvName, productInfo.ProductName, productInfo.ServiceDeployStrategy, userName)
	if err != nil {
		log.Errorf("failed to update product deploy strategy, err: %s", err)
	}

	go func() {
		failedServices := sync.Map{}
		wg := sync.WaitGroup{}
		for service, revision := range deletedSvcRevision {
			if !deployedSvcs.Has(service) || !isDelete {
				continue
			}
			wg.Add(1)
			go func(product *models.Product, serviceName string, revision int64) {
				defer wg.Done()
				templateSvc, err := repository.QueryTemplateService(&commonrepo.ServiceFindOption{ServiceName: serviceName, Revision: revision, ProductName: product.ProductName}, productInfo.Production)
				if err != nil {
					failedServices.Store(serviceName, err.Error())
					return
				}
				if errUninstall := UninstallService(helmClient, productInfo, templateSvc, false); errUninstall != nil {
					errStr := fmt.Sprintf("helm uninstall service %s err: %s", serviceName, errUninstall)
					failedServices.Store(serviceName, errStr)
					log.Error(errStr)
				}
			}(productInfo, service, revision)
		}
		wg.Wait()
		errList := make([]string, 0)
		failedServices.Range(func(key, value interface{}) bool {
			errList = append(errList, value.(string))
			return true
		})
		// send err message to user
		if len(errList) > 0 {
			title := fmt.Sprintf("[%s] 的 [%s] 环境服务删除失败", productInfo.ProductName, productInfo.EnvName)
			notify.SendErrorMessage(userName, title, requestID, errors.New(strings.Join(errList, "\n")), log)
		}

		if productInfo.ShareEnv.Enable && !productInfo.ShareEnv.IsBase {
			err = EnsureGrayEnvConfig(ctx, productInfo, kclient, istioClient)
			if err != nil {
				log.Errorf("Failed to ensure gray env config: %s", err)
			}
		}
	}()
	return nil
}

func EnsureDeleteZadigServiceByHelmRelease(ctx context.Context, env *commonmodels.Product, releaseName string, helmClient helmclient.Client) error {
	if !env.ShareEnv.Enable && !env.IstioGrayscale.Enable {
		return nil
	}

	release, err := helmClient.GetRelease(releaseName)
	if err != nil {
		return fmt.Errorf("failed to get release %q in namespace %q: %s", releaseName, env.Namespace, err)
	}

	svcNames, err := kubeutil.GetSvcNamesFromManifest(release.Manifest)
	if err != nil {
		return fmt.Errorf("failed to get Service names from manifest: %s", err)
	}

	kclient, err := clientmanager.NewKubeClientManager().GetControllerRuntimeClient(env.ClusterID)
	if err != nil {
		return fmt.Errorf("failed to get kube client: %s", err)
	}

	istioClient, err := clientmanager.NewKubeClientManager().GetIstioClientSet(env.ClusterID)
	if err != nil {
		return fmt.Errorf("failed to get istio client: %s", err)
	}

	for _, svcName := range svcNames {
		err = EnsureDeleteZadigServiceBySvcName(ctx, env, svcName, kclient, istioClient)
		if err != nil {
			return fmt.Errorf("failed to ensure deleting Zadig service by service name %q for env %q of product %q: %s", svcName, env.EnvName, env.ProductName, err)
		}
	}

	return nil
}

func EnsureDeleteK8sService(ctx context.Context, ns, svcName string, kclient client.Client, systemCreatedOnly bool) error {
	svc := &corev1.Service{}
	err := kclient.Get(ctx, client.ObjectKey{
		Name:      svcName,
		Namespace: ns,
	}, svc)
	if apierrors.IsNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}

	if systemCreatedOnly && !(svc.Labels != nil && svc.Labels[types.ZadigLabelKeyGlobalOwner] == types.Zadig) {
		return nil
	}

	deleteOption := metav1.DeletePropagationBackground
	return kclient.Delete(ctx, svc, &client.DeleteOptions{
		PropagationPolicy: &deleteOption,
	})
}

func EnsureDeleteZadigServiceBySvcName(ctx context.Context, env *commonmodels.Product, svcName string, kclient client.Client, istioClient versionedclient.Interface) error {
	svc := &corev1.Service{}
	err := kclient.Get(ctx, client.ObjectKey{
		Name:      svcName,
		Namespace: env.Namespace,
	}, svc)
	if err != nil {
		return fmt.Errorf("failed to find Service %q in namespace %q: %s", svcName, env.Namespace, err)
	}

	if env.ShareEnv.Enable {
		return EnsureDeleteZadigService(ctx, env, svc, kclient, istioClient)
	} else if env.IstioGrayscale.Enable {
		return EnsureDeleteGrayscaleService(ctx, env, svc, kclient, istioClient)
	}
	return nil
}
func DeploySingleHelmRelease(product *commonmodels.Product, productSvc *commonmodels.ProductService,
	svcTemp *commonmodels.Service, images []string, maxHistory, timeout int, user string, skipUpgradeCRDs bool) error {
	return DeploySingleHelmReleaseWithContext(context.Background(), product, productSvc, svcTemp, images, maxHistory, timeout, user, skipUpgradeCRDs)
}

func DeploySingleHelmReleaseWithContext(ctx context.Context, product *commonmodels.Product, productSvc *commonmodels.ProductService,
	svcTemp *commonmodels.Service, images []string, maxHistory, timeout int, user string, skipUpgradeCRDs bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	chartInfo := productSvc.GetServiceRender()

	var (
		err                      error
		releaseName              string
		replacedMergedValuesYaml string
	)

	if productSvc.DeployStrategy == setting.ServiceDeployStrategyDraft {
		return helmservice.UpdateServiceInEnv(product, productSvc, user, config.EnvOperationDefault, "", "")
	}

	releaseName = productSvc.ReleaseName
	var chartValues string
	if productSvc.FromZadig() {
		chartValues, err = svcTemp.GetHelmChartValues()
		if err != nil {
			return err
		}
		releaseName = util.GeneReleaseName(svcTemp.GetReleaseNaming(), svcTemp.ProductName, product.Namespace, product.EnvName, svcTemp.ServiceName)
	}

	err = CheckReleaseDuplicate(productSvc.ServiceName, releaseName, product)
	if err != nil {
		return err
	}

	err = CheckReleaseInstalledByOtherEnv(sets.NewString(releaseName), product)
	if err != nil {
		return err
	}

	if productSvc.FromZadig() {
		replacedMergedValuesYaml, err = helmservice.NewHelmDeployService().GenMergedValues(productSvc, chartValues, product.DefaultValues, images)
		if err != nil {
			return fmt.Errorf("failed to gene merged values, err: %s", err)
		}
	} else {
		releaseName := productSvc.ReleaseName
		svcTemp = GeneFakeInstantiateService(releaseName, product.ProductName, chartInfo.ChartRepo, chartInfo.ChartName, chartInfo.ChartVersion)

		replacedMergedValuesYaml, err = helmservice.NewHelmDeployService().GenMergedValues(productSvc, "", product.DefaultValues, nil)
		if err != nil {
			return fmt.Errorf("failed to gene merged values, err: %s", err)
		}

		err = DownloadInstantiateChart(product.ProductName, chartInfo.ChartRepo, chartInfo.ChartName, chartInfo.ChartVersion, releaseName, product.Production)
		if err != nil {
			return fmt.Errorf("failed to download instantiate chart, productName: %s, chartRepo: %s, chartName: %s, chartVersion: %s, releaseName: %s, production: %v, err: %s", product.ProductName, chartInfo.ChartRepo, chartInfo.ChartName, chartInfo.ChartVersion, releaseName, product.Production, err)
		}
	}

	helmClient, err := helmtool.NewClientFromNamespace(product.ClusterID, product.Namespace)
	if err != nil {
		return err
	}

	param := &ReleaseInstallParam{
		ProductName:     svcTemp.ProductName,
		Namespace:       product.Namespace,
		ReleaseName:     releaseName,
		MergedValues:    replacedMergedValuesYaml,
		RenderChart:     chartInfo,
		ServiceObj:      svcTemp,
		Timeout:         timeout,
		Production:      product.Production,
		MaxHistory:      maxHistory,
		SkipUpgradeCRDs: skipUpgradeCRDs,
	}
	if !productSvc.FromZadig() {
		param.IsChartInstall = true
	}

	ensureUpgrade := func() error {
		hrs, errHistory := helmClient.ListReleaseHistory(param.ReleaseName, 10)
		if errHistory != nil {
			// list history should not block deploy operation, error will be logged instead of returned
			return nil
		}
		if len(hrs) == 0 {
			return nil
		}
		releaseutil.Reverse(hrs, releaseutil.SortByRevision)
		rel := hrs[0]

		if rel.Info.Status.IsPending() {
			return fmt.Errorf("failed to upgrade release: %s with exceptional status: %s", param.ReleaseName, rel.Info.Status)
		}
		return nil
	}

	err = ensureUpgrade()
	if err != nil {
		return err
	}

	// when replace image, should not wait
	err = InstallOrUpgradeHelmChartWithValuesWithContext(ctx, param, false, helmClient)
	if err != nil {
		return err
	}

	err = helmservice.UpdateServiceInEnv(product, productSvc, user, config.EnvOperationDefault, "", "")
	return err
}

func GeneFakeInstantiateService(releaseName string, projectName string, chartRepo, chartName, chartVersion string) *commonmodels.Service {
	templateSvc := &commonmodels.Service{
		ServiceName: releaseName,
		ProductName: projectName,
		HelmChart: &commonmodels.HelmChart{
			Name:    chartName,
			Repo:    chartRepo,
			Version: chartVersion,
		},
	}
	return templateSvc
}

func DownloadInstantiateChart(projectName, chartRepo, chartName, chartVersion, releaseName string, production bool) error {
	chartRepoEntry, err := commonrepo.NewHelmRepoColl().Find(&commonrepo.HelmRepoFindOption{RepoName: chartRepo})
	if err != nil {
		return fmt.Errorf("failed to query chart-repo info, productName: %s, repoName: %s", projectName, chartRepo)
	}

	chartRef := fmt.Sprintf("%s/%s", chartRepo, chartName)
	localPath := config.LocalServicePathWithRevision(projectName, releaseName, chartVersion, production)

	hClient, err := commonutil.NewHelmClient(chartRepoEntry)
	if err != nil {
		return err
	}

	err = hClient.DownloadChart(commonutil.GeneHelmRepo(chartRepoEntry), chartRef, chartVersion, localPath, true)
	if err != nil {
		return fmt.Errorf("failed to download chart, chartName: %s, chartRepo: %+v, err: %s", chartName, chartRepo, err)
	}
	return nil
}

func DeployMultiHelmRelease(productResp *commonmodels.Product, helmClient *helmtool.HelmClient, filter DeploySvcFilter, user string, skipUpgradeCRDs SkipUpgradeCRDsFunc, log *zap.SugaredLogger) error {
	productName, envName := productResp.ProductName, productResp.EnvName

	session := mongotool.Session()
	defer session.EndSession(context.TODO())

	err := mongotool.StartTransaction(session)
	if err != nil {
		return err
	}

	templateProduct, err := templaterepo.NewProductColl().Find(productResp.ProductName)
	if err != nil {
		mongotool.AbortTransaction(session)
		return fmt.Errorf("failed to find template project %s, error: %v", productResp.ProductName, err)
	}

	workerPool := newHelmWorkerClientPool(helmClient, nil)
	refreshCRDsIfChanged := func() {
		if helmClient == nil || !helmClient.ConsumeCRDsChanged() {
			return
		}
		if err := helmClient.RefreshCapabilities(); err != nil {
			log.Warnf("failed to refresh helm discovery/capabilities after CRD change in %s/%s: %v", productName, envName, err)
		}
		workerPool.syncCapabilitiesFromBase()
	}

	var (
		sessionMu      sync.Mutex
		postDeployMu   sync.Mutex
		postDeployErrs []error
	)

	handler := func(workerID int, param *ReleaseInstallParam, isRetry bool, log *zap.SugaredLogger) (retErr error) {
		start := time.Now()
		deploySucceeded := false
		defer func() {
			cost := time.Since(start).Seconds()
			log.Debugf("deploy helm service: %s, cost: %v", param.ServiceObj.ServiceName, cost)

			if param.ProdService != nil && !deploySucceeded {
				if retErr != nil {
					param.ProdService.Error = retErr.Error()
				} else if param.ProdService.Error == "" {
					param.ProdService.Error = "helm deploy aborted unexpectedly"
				}
			}
		}()

		if !param.ProdService.FromZadig() {
			chartRepo, err := commonrepo.NewHelmRepoColl().Find(&commonrepo.HelmRepoFindOption{RepoName: param.RenderChart.ChartRepo})
			if err != nil {
				return fmt.Errorf("failed to query chart-repo info, productName: %s, repoName: %s", productResp.ProductName, param.RenderChart.ChartRepo)
			}

			chartRef := fmt.Sprintf("%s/%s", param.RenderChart.ChartRepo, param.RenderChart.ChartName)
			localPath := config.LocalServicePathWithRevision(param.ProductName, param.ReleaseName, param.RenderChart.ChartVersion, param.Production)

			hClient, err := commonutil.NewHelmClient(chartRepo)
			if err != nil {
				return err
			}

			err = hClient.DownloadChart(commonutil.GeneHelmRepo(chartRepo), chartRef, param.RenderChart.ChartVersion, localPath, true)
			if err != nil {
				return fmt.Errorf("failed to download chart, chartName: %s, chartRepo: %+v, err: %s", param.RenderChart.ChartName, chartRepo.RepoName, err)
			}
		}

		workerClient := workerPool.client(workerID)
		if errInstall := InstallOrUpgradeHelmChartWithValues(param, isRetry, workerClient); errInstall != nil {
			log.Errorf("failed to upgrade service: %s, namespace: %s, isRetry: %v, err: %s", param.ServiceObj.ServiceName, productResp.Namespace, isRetry, errInstall)
			return fmt.Errorf("failed to upgrade service %s, err: %s", param.ServiceObj.ServiceName, errInstall)
		}

		deploySucceeded = true
		if param.ProdService != nil {
			param.ProdService.Error = ""
			// Persist service version independently so DB errors do not trigger
			// redundant Helm upgrades via the deploy retry loop; serialize access to
			// the shared MongoDB session across concurrent workers.
			errVer := createEnvServiceVersionWithRetry(func() error {
				sessionMu.Lock()
				defer sessionMu.Unlock()
				return commonutil.CreateEnvServiceVersion(productResp, param.ProdService, user, config.EnvOperationDefault, "", "", session, log)
			}, 2, 200*time.Millisecond)
			if errVer != nil {
				log.Errorf("failed to create service version for %s after helm upgrade succeeded, err: %v", param.ServiceObj.ServiceName, errVer)
				postDeployMu.Lock()
				postDeployErrs = append(postDeployErrs, fmt.Errorf("failed to create service version for %s, err: %w", param.ServiceObj.ServiceName, errVer))
				postDeployMu.Unlock()
			}
		}
		return nil
	}

	productResp.LintServices()
	errList := new(multierror.Error)
	for groupIndex, groupServices := range productResp.Services {
		installParamList := make([]*ReleaseInstallParam, 0)
		// only services handled by this operation are written back
		handledServices := make([]*commonmodels.ProductService, 0)
		for _, prodSvc := range groupServices {
			chartInfo := findRenderChartFromList(prodSvc, productResp.ServiceRenders)
			if chartInfo == nil {
				continue
			}
			if filter != nil && !filter(prodSvc) {
				continue
			}
			handledServices = append(handledServices, prodSvc)
			if !commonutil.ChartDeployed(chartInfo, productResp.ServiceDeployStrategy) {
				// no need to deploy

				// update import services' images in container and values yaml
				chartValues := ""
				if prodSvc.FromZadig() {
					templateSvc, err := repository.QueryTemplateService(&commonrepo.ServiceFindOption{
						ServiceName: prodSvc.ServiceName,
						ProductName: prodSvc.ProductName,
						Type:        prodSvc.Type,
						Revision:    prodSvc.Revision,
					}, productResp.Production)
					if err != nil {
						mongotool.AbortTransaction(session)
						return err
					}
					chartValues, err = templateSvc.GetHelmChartValues()
					if err != nil {
						mongotool.AbortTransaction(session)
						return err
					}
				}
				_, err = helmservice.NewHelmDeployService().GenMergedValues(prodSvc, chartValues, productResp.DefaultValues, nil)
				if err != nil {
					err = fmt.Errorf("failed to gene merged values, err: %s", err)
					mongotool.AbortTransaction(session)
					log.Error(err)
					return err
				}

				prodSvc.Render = chartInfo
				prodSvc.UpdateTime = time.Now().Unix()

				err = commonutil.CreateEnvServiceVersion(productResp, prodSvc, user, config.EnvOperationDefault, "", "", session, log)
				if err != nil {
					log.Errorf("failed to create service version, err: %v", err)
				}

				continue
			}

			param, err := BuildInstallParam(productResp.DefaultValues, productResp, chartInfo, prodSvc, templateProduct.ReleaseMaxHistory)
			if err != nil {
				log.Errorf("failed to generate install param, service: %s, namespace: %s, err: %s", prodSvc.ServiceName, productResp.Namespace, err)
				mongotool.AbortTransaction(session)
				return err
			}
			if param == nil {
				log.Warnf("skip deploying service %s in namespace %s: install param is empty", prodSvc.ServiceName, productResp.Namespace)
				continue
			}
			param.SkipUpgradeCRDs = skipUpgradeCRDs != nil && skipUpgradeCRDs(chartInfo)
			prodSvc.Render = chartInfo
			prodSvc.UpdateTime = time.Now().Unix()
			installParamList = append(installParamList, param)

		}
		concurrency := helmDeployConcurrency()
		if concurrency > 1 && len(installParamList) > 1 {
			// Warm cluster capabilities once on the base client before cloning per-worker
			// clients synchronously, so workers inherit Capabilities and never race on base.
			if err := helmClient.WarmCapabilities(); err != nil {
				log.Debugf("failed to warm helm capabilities for %s/%s: %v", productName, envName, err)
			}
			workerCount := concurrency
			if workerCount > len(installParamList) {
				workerCount = len(installParamList)
			}
			if err := workerPool.ensureWorkers(workerCount); err != nil {
				mongotool.AbortTransaction(session)
				return fmt.Errorf("failed to prepare concurrent helm clients: %w", err)
			}
		}
		groupStart := time.Now()
		groupServiceErr := batchExecutorWithRetryConcurrentWorkers(3, concurrency, installParamList, handler, refreshCRDsIfChanged, log)
		if len(installParamList) > 0 {
			log.Infof("deploy helm group %d (%d services, concurrency=%d) in %s/%s finished in %s",
				groupIndex, len(installParamList), concurrency, productName, envName, time.Since(groupStart))
		}
		if groupServiceErr != nil {
			errList = multierror.Append(errList, groupServiceErr...)
		}
		postDeployMu.Lock()
		if len(postDeployErrs) > 0 {
			errList = multierror.Append(errList, postDeployErrs...)
			postDeployErrs = nil
		}
		postDeployMu.Unlock()

		err := helmservice.MergeServicesInEnv(productName, envName, groupIndex, groupServices, handledServices, productResp.Production, user)
		if err != nil {
			log.Errorf("failed to UpdateHelmProductServices %s/%s, error: %v", productName, envName, err)
			mongotool.AbortTransaction(session)
			return err
		}

		if groupIndex < len(productResp.Services)-1 {
			refreshCRDsIfChanged()
		}
	}
	err = mongotool.CommitTransaction(session)
	if err != nil {
		return err
	}
	return errList.ErrorOrNil()
}

func findRenderChartFromList(svc *commonmodels.ProductService, renderCharts []*templatemodels.ServiceRender) *templatemodels.ServiceRender {
	for _, rChart := range renderCharts {
		if rChart.DeployedFromZadig() && svc.FromZadig() && rChart.ServiceName == svc.ServiceName {
			return rChart
		}
		if !rChart.DeployedFromZadig() && !svc.FromZadig() && rChart.ReleaseName == svc.ReleaseName {
			return rChart
		}
	}
	return nil
}

func BuildInstallParam(defaultValues string, productInfo *commonmodels.Product, renderChart *templatemodels.ServiceRender, productSvc *commonmodels.ProductService, maxHistory int) (*ReleaseInstallParam, error) {
	productName, namespace, envName := productInfo.ProductName, productInfo.Namespace, productInfo.EnvName
	productSvc.Render = renderChart

	ret := &ReleaseInstallParam{
		ProductName:    productName,
		Namespace:      namespace,
		RenderChart:    renderChart,
		ProdService:    productSvc,
		IsChartInstall: renderChart.IsHelmChartDeploy,
		MaxHistory:     maxHistory,
	}

	chartValues := ""
	if productSvc.FromZadig() {
		opt := &commonrepo.ServiceFindOption{
			ServiceName: productSvc.ServiceName,
			Type:        productSvc.Type,
			Revision:    productSvc.Revision,
			ProductName: productName,
		}
		templateSvc, err := repository.QueryTemplateService(opt, productInfo.Production)
		if err != nil {
			log.Errorf("failed to find service %s, err %s", productSvc.ServiceName, err.Error())
			return nil, nil
		}
		chartValues, err = templateSvc.GetHelmChartValues()
		if err != nil {
			return ret, err
		}
		tmplContainers, _, err := repository.ResolveServiceModules(context.Background(), templateSvc.ProductName, templateSvc.ServiceName, productInfo.Production, templateSvc.Revision)
		if err != nil {
			return ret, fmt.Errorf("failed to resolve modules for %s/%s rev %d: %w", templateSvc.ProductName, templateSvc.ServiceName, templateSvc.Revision, err)
		}
		productSvc.Containers = helmservice.MergeHelmContainers(productSvc.Containers, tmplContainers)
		ret.ServiceObj = templateSvc
		ret.ReleaseName = util.GeneReleaseName(templateSvc.GetReleaseNaming(), templateSvc.ProductName, namespace, envName, templateSvc.ServiceName)
	} else {
		serviceObj := &commonmodels.Service{
			ServiceName: renderChart.ReleaseName,
			ProductName: productName,
			HelmChart: &commonmodels.HelmChart{
				Name:    renderChart.ChartName,
				Repo:    renderChart.ChartRepo,
				Version: renderChart.ChartVersion,
			},
		}
		ret.ServiceObj = serviceObj
		ret.ReleaseName = renderChart.ReleaseName
	}

	helmDeploySvc := helmservice.NewHelmDeployService()
	finalValues, err := helmDeploySvc.GenMergedValues(productSvc, chartValues, defaultValues, nil)
	if err != nil {
		return ret, err
	}

	ret.MergedValues = finalValues
	ret.Production = productInfo.Production
	return ret, nil
}

type workerExecutorHandler func(workerID int, data *ReleaseInstallParam, isRetry bool, log *zap.SugaredLogger) error

type helmWorkerClientPool struct {
	clients []*helmtool.HelmClient
	cloneFn func(*helmtool.HelmClient) (*helmtool.HelmClient, error)
}

func newHelmWorkerClientPool(base *helmtool.HelmClient, cloneFn func(*helmtool.HelmClient) (*helmtool.HelmClient, error)) *helmWorkerClientPool {
	if cloneFn == nil {
		cloneFn = func(c *helmtool.HelmClient) (*helmtool.HelmClient, error) {
			return c.CloneWithSharedDiscovery()
		}
	}
	return &helmWorkerClientPool{
		clients: []*helmtool.HelmClient{base},
		cloneFn: cloneFn,
	}
}

// ensureWorkers pre-allocates one HelmClient per worker goroutine synchronously
// (reusing the base client for worker 0) so concurrent workers never share an
// ActionConfig or race on lazy initialization.
func (p *helmWorkerClientPool) ensureWorkers(workerCount int) error {
	for len(p.clients) < workerCount {
		cloned, err := p.cloneFn(p.clients[0])
		if err != nil {
			return fmt.Errorf("failed to clone helm client for worker %d: %w", len(p.clients), err)
		}
		p.clients = append(p.clients, cloned)
	}
	return nil
}

func (p *helmWorkerClientPool) client(workerID int) *helmtool.HelmClient {
	if workerID < 0 || workerID >= len(p.clients) {
		return p.clients[0]
	}
	return p.clients[workerID]
}

// syncCapabilitiesFromBase copies the refreshed Capabilities (or nil if refresh
// failed) from worker 0 to all cloned workers between service groups.
func (p *helmWorkerClientPool) syncCapabilitiesFromBase() {
	if len(p.clients) <= 1 || p.clients[0] == nil || p.clients[0].HelmClient == nil || p.clients[0].ActionConfig == nil {
		return
	}
	baseCaps := p.clients[0].ActionConfig.Capabilities
	for _, c := range p.clients[1:] {
		if c == nil || c.HelmClient == nil || c.ActionConfig == nil {
			continue
		}
		if baseCaps != nil {
			c.ActionConfig.Capabilities = baseCaps.Copy()
		} else {
			c.ActionConfig.Capabilities = nil
		}
	}
}

func createEnvServiceVersionWithRetry(fn func() error, maxRetries uint64, interval time.Duration) error {
	if maxRetries == 0 {
		return fn()
	}
	retryBo := backoff.WithMaxRetries(backoff.NewConstantBackOff(interval), maxRetries)
	return backoff.Retry(fn, retryBo)
}

func invokeWorkerHandler(workerID int, data *ReleaseInstallParam, isRetry bool, handler workerExecutorHandler, log *zap.SugaredLogger) (err error) {
	defer func() {
		if r := recover(); r != nil {
			svcName := ""
			if data != nil && data.ServiceObj != nil {
				svcName = data.ServiceObj.ServiceName
			}
			if log != nil {
				log.Errorf("panic while deploying helm service %s (worker %d): %v\n%s", svcName, workerID, r, string(debug.Stack()))
			}
			err = fmt.Errorf("panic while deploying helm service %s: %v", svcName, r)
			if data != nil && data.ProdService != nil {
				data.ProdService.Error = err.Error()
			}
		}
	}()
	return handler(workerID, data, isRetry, log)
}

func BatchExecutorWithRetryConcurrent(retryCount uint64, concurrency int, paramList []*ReleaseInstallParam, handler IntervalExecutorHandler, log *zap.SugaredLogger) []error {
	return batchExecutorWithRetryConcurrentWorkers(retryCount, concurrency, paramList, func(_ int, data *ReleaseInstallParam, isRetry bool, log *zap.SugaredLogger) error {
		return handler(data, isRetry, log)
	}, nil, log)
}

func batchExecutorWithRetryConcurrentWorkers(retryCount uint64, concurrency int, paramList []*ReleaseInstallParam, handler workerExecutorHandler, beforeRetry func(), log *zap.SugaredLogger) []error {
	if len(paramList) == 0 {
		return nil
	}
	bo := backoff.NewConstantBackOff(time.Second * 3)
	retryBo := backoff.WithMaxRetries(bo, retryCount)
	errList := make([]error, 0)
	isRetry := false
	_ = backoff.Retry(func() error {
		if isRetry && beforeRetry != nil {
			beforeRetry()
		}
		failedParams := make([]*ReleaseInstallParam, 0)
		errList = batchExecutorConcurrentWorkers(concurrency, paramList, &failedParams, isRetry, handler, log)
		if len(errList) == 0 {
			return nil
		}
		log.Infof("%d services waiting to retry", len(failedParams))
		paramList = failedParams
		isRetry = true
		return fmt.Errorf("%d services apply failed", len(errList))
	}, retryBo)
	return errList
}

func batchExecutorConcurrentWorkers(concurrency int, serviceList []*ReleaseInstallParam, failedParams *[]*ReleaseInstallParam, isRetry bool, handler workerExecutorHandler, log *zap.SugaredLogger) []error {
	if len(serviceList) == 0 {
		return nil
	}
	if concurrency <= 1 || len(serviceList) == 1 {
		errList := make([]error, 0)
		for _, data := range serviceList {
			if err := invokeWorkerHandler(0, data, isRetry, handler, log); err != nil {
				errList = append(errList, err)
				*failedParams = append(*failedParams, data)
				log.Errorf("service:%s apply failed, err %s", data.ServiceObj.ServiceName, err)
			}
		}
		return errList
	}

	workerCount := concurrency
	if workerCount > len(serviceList) {
		workerCount = len(serviceList)
	}

	jobs := make(chan *ReleaseInstallParam, len(serviceList))
	for _, data := range serviceList {
		jobs <- data
	}
	close(jobs)

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		errList = make([]error, 0)
	)

	for i := 0; i < workerCount; i++ {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for data := range jobs {
				if err := invokeWorkerHandler(workerID, data, isRetry, handler, log); err != nil {
					mu.Lock()
					errList = append(errList, err)
					*failedParams = append(*failedParams, data)
					mu.Unlock()
					log.Errorf("service:%s apply failed, err %s", data.ServiceObj.ServiceName, err)
				}
			}
		}(i)
	}

	wg.Wait()
	return errList
}

func BatchExecutorWithRetry(retryCount uint64, interval time.Duration, paramList []*ReleaseInstallParam, handler IntervalExecutorHandler, log *zap.SugaredLogger) []error {
	bo := backoff.NewConstantBackOff(time.Second * 3)
	retryBo := backoff.WithMaxRetries(bo, retryCount)
	errList := make([]error, 0)
	isRetry := false
	_ = backoff.Retry(func() error {
		failedParams := make([]*ReleaseInstallParam, 0)
		errList = batchExecutor(interval, paramList, &failedParams, isRetry, handler, log)
		if len(errList) == 0 {
			return nil
		}
		log.Infof("%d services waiting to retry", len(failedParams))
		paramList = failedParams
		isRetry = true
		return fmt.Errorf("%d services apply failed", len(errList))
	}, retryBo)
	return errList
}

func batchExecutor(interval time.Duration, serviceList []*ReleaseInstallParam, failedParams *[]*ReleaseInstallParam, isRetry bool, handler IntervalExecutorHandler, log *zap.SugaredLogger) []error {
	if len(serviceList) == 0 {
		return nil
	}
	errList := make([]error, 0)
	for _, data := range serviceList {
		err := handler(data, isRetry, log)
		if err != nil {
			errList = append(errList, err)
			*failedParams = append(*failedParams, data)
			log.Errorf("service:%s apply failed, err %s", data.ServiceObj.ServiceName, err)
		}
		time.Sleep(interval)
	}
	return errList
}

type HelmManifestFile struct {
	Source  string `json:"source"`
	Content string `json:"content"`
}

func GetHelmChartManifest(env *commonmodels.Product, service *commonmodels.Service, valuesYaml, chartName, chartVersion string, production bool, isChartInstantiateDeploy bool, helmClient *helmtool.HelmClient) ([]*HelmManifestFile, error) {
	chartPath, err := PreLoadHelmServiceChart(service, production, &chartInstantiateDeploy{
		ChartName:                chartName,
		ChartVersion:             chartVersion,
		isChartInstantiateDeploy: isChartInstantiateDeploy,
	})
	if err != nil {
		return nil, fmt.Errorf("failed to pre load helm service chart, serviceName: %s, chartName: %s, chartVersion: %s, err: %s", service.ServiceName, chartName, chartVersion, err)
	}

	releaseName := util.GeneReleaseName(service.GetReleaseNaming(), env.ProductName, env.Namespace, env.EnvName, service.ServiceName)
	variableRegexp := regexp.MustCompile(config.VariableRegEx)
	placeholderRegexp := regexp.MustCompile(config.ReplacedTempVariableRegEx)
	chartSpec := &helmclient.ChartSpec{
		ReleaseName: releaseName,
		ChartName:   chartPath,
		Version:     chartVersion,
		// A chart may render a value without quoting it. Mask unresolved workflow
		// expressions while Helm validates the manifest, then restore them below.
		ValuesYaml: variableRegexp.ReplaceAllString(valuesYaml, "TEMP_PLACEHOLDER_$1"),
	}

	var templateOptions *helmclient.HelmTemplateOptions
	if helmClient != nil && helmClient.KubeVersion != nil {
		templateOptions = &helmclient.HelmTemplateOptions{KubeVersion: helmClient.KubeVersion}
	}

	manifestBytes, err := helmClient.TemplateChart(chartSpec, templateOptions)
	if err != nil {
		return nil, fmt.Errorf("failed to template chart %s/%s, chartPath: %s, err: %s", chartName, chartVersion, chartPath, err)
	}
	manifestBytes = placeholderRegexp.ReplaceAll(manifestBytes, []byte("{{.$1}}"))

	sourceContentMap := map[string]string{}
	manifestFiles := make([]*HelmManifestFile, 0)
	manifests := strings.Split(string(manifestBytes), "---")
	for _, manifest := range manifests {
		manifest = strings.TrimSpace(manifest)
		if manifest == "" {
			continue
		}

		sourceStr := strings.Split(manifest, "\n")[0]
		if strings.HasPrefix(sourceStr, "# Source: ") {
			source := strings.TrimPrefix(sourceStr, "# Source: ")
			manifest = strings.TrimPrefix(manifest, sourceStr+"\n")

			if sourceContentMap[source] == "" {
				sourceContentMap[source] = manifest

				manifestFiles = append(manifestFiles, &HelmManifestFile{
					Source: source,
				})
			} else {
				sourceContentMap[source] += fmt.Sprintf("\n---\n%s", manifest)
			}
		} else {
			log.Errorf("failed to get source from manifest, sourceStr: %s, manifest: %s", sourceStr, manifest)
		}
	}

	for _, manifestFile := range manifestFiles {
		manifestFile.Content = sourceContentMap[manifestFile.Source]
	}

	return manifestFiles, nil
}
