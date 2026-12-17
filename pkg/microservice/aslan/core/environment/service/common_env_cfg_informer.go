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

package service

import (
	"context"
	"sync"
	"time"

	"github.com/koderover/zadig/v2/pkg/tool/clientmanager"
	"golang.org/x/sync/singleflight"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/cache"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/tool/log"
)

var ClusterInformersMap sync.Map
var ClusterStopChanMap sync.Map

const (
	namespaceLabelCacheTTL             = 30 * time.Second
	namespaceLabelCacheCleanupInterval = 5 * time.Minute
	namespaceLabelCacheMaxEntries      = 2048
)

type namespaceLabelCacheEntry struct {
	isZadigCreated bool
	expiresAt      time.Time
}

type namespaceLabelTTLCache struct {
	mu          sync.RWMutex
	entries     map[string]namespaceLabelCacheEntry
	lastCleanup time.Time
	ttl         time.Duration
	cleanupInt  time.Duration
	maxEntries  int
	sf          singleflight.Group
	nowFn       func() time.Time
}

func newNamespaceLabelTTLCache(ttl, cleanupInterval time.Duration, maxEntries int) *namespaceLabelTTLCache {
	return &namespaceLabelTTLCache{
		entries:    make(map[string]namespaceLabelCacheEntry),
		ttl:        ttl,
		cleanupInt: cleanupInterval,
		maxEntries: maxEntries,
		nowFn:      time.Now,
	}
}

func (c *namespaceLabelTTLCache) get(key string, now time.Time) (bool, bool) {
	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) {
		return false, false
	}
	return entry.isZadigCreated, true
}

func (c *namespaceLabelTTLCache) getOrLoad(key string, fetch func() (bool, error)) (bool, error) {
	now := c.nowFn()
	if val, ok := c.get(key, now); ok {
		return val, nil
	}

	v, err, _ := c.sf.Do(key, func() (interface{}, error) {
		now := c.nowFn()
		if val, ok := c.get(key, now); ok {
			return val, nil
		}
		val, err := fetch()
		if err != nil {
			return false, err
		}
		c.set(key, val, c.nowFn())
		return val, nil
	})
	if err != nil {
		return false, err
	}
	return v.(bool), nil
}

func (c *namespaceLabelTTLCache) set(key string, val bool, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.entries == nil {
		c.entries = make(map[string]namespaceLabelCacheEntry)
	}
	c.entries[key] = namespaceLabelCacheEntry{
		isZadigCreated: val,
		expiresAt:      now.Add(c.ttl),
	}

	needCleanup := (c.cleanupInt > 0 && now.Sub(c.lastCleanup) >= c.cleanupInt) ||
		(c.maxEntries > 0 && len(c.entries) > c.maxEntries)
	if !needCleanup {
		return
	}
	for k, e := range c.entries {
		if !now.Before(e.expiresAt) {
			delete(c.entries, k)
		}
	}
	c.lastCleanup = now
	if c.maxEntries > 0 && len(c.entries) > c.maxEntries {
		for k := range c.entries {
			if k == key {
				continue
			}
			delete(c.entries, k)
			if len(c.entries) <= c.maxEntries {
				break
			}
		}
	}
}

var namespaceLabelCache = newNamespaceLabelTTLCache(
	namespaceLabelCacheTTL,
	namespaceLabelCacheCleanupInterval,
	namespaceLabelCacheMaxEntries,
)

func normalizeInformerClusterID(clusterID string) string {
	if clusterID == "" {
		return setting.LocalClusterID
	}
	return clusterID
}

func matchProductCluster(productClusterID, targetClusterID string) bool {
	if targetClusterID == "" {
		return true
	}
	return normalizeInformerClusterID(productClusterID) == normalizeInformerClusterID(targetClusterID)
}

func shouldHandleWorkloadUpdate(oldMeta, newMeta metav1.Object) bool {
	if newMeta.GetResourceVersion() == oldMeta.GetResourceVersion() {
		return false
	}
	// Spec changes increment Generation; skip pure status updates when the service label is unchanged.
	if newMeta.GetGeneration() > 0 &&
		newMeta.GetGeneration() == oldMeta.GetGeneration() &&
		newMeta.GetLabels()[setting.ServiceLabel] == oldMeta.GetLabels()[setting.ServiceLabel] {
		return false
	}
	return true
}

func matchK8sProductService(product *models.Product, workloadName, svcName string) bool {
	if product == nil {
		return false
	}
	for _, psvc := range product.GetServiceMap() {
		if psvc.Type == setting.K8SDeployType && (psvc.ServiceName == workloadName || psvc.ServiceName == svcName) {
			return true
		}
	}
	return false
}

func isZadigCreatedNamespace(clusterID, namespace string) bool {
	clusterID = normalizeInformerClusterID(clusterID)
	cacheKey := clusterID + "/" + namespace
	isZadig, err := namespaceLabelCache.getOrLoad(cacheKey, func() (bool, error) {
		clientset, err := clientmanager.NewKubeClientManager().GetKubernetesClientSet(clusterID)
		if err != nil {
			log.Errorf("failed to create kubernetes clientset for clusterID: %s, the error is: %s", clusterID, err)
			return false, err
		}
		ns, err := clientset.CoreV1().Namespaces().Get(context.Background(), namespace, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		nsLabels := ns.GetLabels()
		val, ok := nsLabels[setting.EnvCreatedBy]
		return ok && val == setting.EnvCreator, nil
	})
	if err != nil {
		return false
	}
	return isZadig
}

func NewClusterInformerFactory(clusterID string, cls *kubernetes.Clientset) (informers.SharedInformerFactory, error) {
	clusterID = normalizeInformerClusterID(clusterID)
	if informer, ok := ClusterInformersMap.Load(clusterID); ok {
		return informer.(informers.SharedInformerFactory), nil
	}

	informerFactory := informers.NewSharedInformerFactoryWithOptions(cls, time.Minute)
	informerFactory.Apps().V1().Deployments().Lister()
	informerFactory.Apps().V1().Deployments().Informer().AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			go onDeploymentAddAndUpdate(clusterID, obj)
		},
		UpdateFunc: func(oldObj interface{}, newObj interface{}) {
			newDeploy := newObj.(*appsv1.Deployment)
			oldDeploy := oldObj.(*appsv1.Deployment)
			if !shouldHandleWorkloadUpdate(oldDeploy, newDeploy) {
				return
			}
			go onDeploymentAddAndUpdate(clusterID, newObj)
		},
		DeleteFunc: func(obj interface{}) {
			onDeploymentDelete(clusterID, obj)
		},
	})

	informerFactory.Apps().V1().StatefulSets().Lister()
	informerFactory.Apps().V1().StatefulSets().Informer().AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			go onStatefulSetAddAndUpdate(clusterID, obj)
		},
		UpdateFunc: func(oldObj interface{}, newObj interface{}) {
			newSts := newObj.(*appsv1.StatefulSet)
			oldSts := oldObj.(*appsv1.StatefulSet)
			if !shouldHandleWorkloadUpdate(oldSts, newSts) {
				return
			}
			go onStatefulSetAddAndUpdate(clusterID, newObj)
		},
		DeleteFunc: func(obj interface{}) {
			onStatefulSetDelete(clusterID, obj)
		},
	})

	informerFactory.Apps().V1().DaemonSets().Lister()
	informerFactory.Apps().V1().DaemonSets().Informer().AddEventHandler(cache.ResourceEventHandlerFuncs{
		AddFunc: func(obj interface{}) {
			go onDaemonSetAddAndUpdate(clusterID, obj)
		},
		UpdateFunc: func(oldObj interface{}, newObj interface{}) {
			newDaemonSet := newObj.(*appsv1.DaemonSet)
			oldDaemonSet := oldObj.(*appsv1.DaemonSet)
			if !shouldHandleWorkloadUpdate(oldDaemonSet, newDaemonSet) {
				return
			}
			go onDaemonSetAddAndUpdate(clusterID, newObj)
		},
		DeleteFunc: func(obj interface{}) {
			onDaemonSetDelete(clusterID, obj)
		},
	})

	stopchan := make(chan struct{})
	informerFactory.Start(stopchan)
	informerFactory.WaitForCacheSync(make(chan struct{}))
	if _, ok := ClusterInformersMap.Load(clusterID); ok {
		if stopchan, ok := ClusterStopChanMap.Load(clusterID); ok {
			close(stopchan.(chan struct{}))
			ClusterStopChanMap.Delete(clusterID)
		}
	}
	ClusterInformersMap.Store(clusterID, informerFactory)
	ClusterStopChanMap.Store(clusterID, stopchan)
	return informerFactory, nil
}

func DeleteClusterInformer(clusterID string) {
	if _, ok := ClusterInformersMap.Load(clusterID); ok {
		if stopchan, ok := ClusterStopChanMap.Load(clusterID); ok {
			close(stopchan.(chan struct{}))
			ClusterStopChanMap.Delete(clusterID)
		}
	}
	ClusterInformersMap.Delete(clusterID)
}

func onDeploymentAddAndUpdate(clusterID string, obj interface{}) {
	deploy := obj.(*appsv1.Deployment)
	labels := deploy.GetLabels()
	serviceName := labels[setting.ServiceLabel]
	product, continueFlag := GetProductAndFilterNsWithCluster(clusterID, deploy.Namespace, deploy.Name, serviceName)
	if !continueFlag {
		return
	}

	configMaps, secrets, pvcs := VisitDeployment(deploy)
	envSvcDepend := &models.EnvSvcDepend{
		ProductName:   product.ProductName,
		EnvName:       product.EnvName,
		Namespace:     deploy.Namespace,
		ServiceName:   serviceName,
		ServiceModule: deploy.Name,
		WorkloadType:  setting.Deployment,
		ConfigMaps:    configMaps.List(),
		Pvcs:          pvcs.List(),
		Secrets:       secrets.List(),
	}
	if err := commonrepo.NewEnvSvcDependColl().CreateOrUpdate(envSvcDepend); err != nil {
		log.Error("onDeploymentAdd EnvSvcDepend CreateOrUpdate error:", err)
	}
}

func onDeploymentDelete(clusterID string, obj interface{}) {
	deploy, ok := obj.(*appsv1.Deployment)
	if !ok {
		tombstone, ok := obj.(cache.DeletedFinalStateUnknown)
		if !ok {
			return
		}
		deploy, ok = tombstone.Obj.(*appsv1.Deployment)
		if !ok {
			return
		}
	}
	labels := deploy.GetLabels()
	serviceName := labels[setting.ServiceLabel]
	product, continueFlag := GetProductAndFilterNsWithCluster(clusterID, deploy.Namespace, deploy.Name, serviceName)
	if !continueFlag {
		return
	}
	opts := &commonrepo.DeleteEnvSvcDependOption{
		ProductName:   product.ProductName,
		EnvName:       product.EnvName,
		ServiceName:   serviceName,
		ServiceModule: deploy.Name,
	}
	if err := commonrepo.NewEnvSvcDependColl().Delete(opts); err != nil {
		log.Error("onDeploymentDelete EnvSvcDepend Delete error:", err)
	}
}

func VisitDeployment(deployment *appsv1.Deployment) (sets.String, sets.String, sets.String) {
	cfgSets := sets.NewString()
	secretSets := sets.NewString()
	pvcSets := sets.NewString()
	for _, initCon := range deployment.Spec.Template.Spec.InitContainers {
		cfg, sec := visitContainerConfigmapAndSecretNames(initCon)
		cfgSets = cfgSets.Union(cfg)
		secretSets = secretSets.Union(sec)
	}
	for _, con := range deployment.Spec.Template.Spec.Containers {
		cfg, sec := visitContainerConfigmapAndSecretNames(con)
		cfgSets = cfgSets.Union(cfg)
		secretSets = secretSets.Union(sec)
	}
	for _, ephemeralCon := range deployment.Spec.Template.Spec.EphemeralContainers {
		cfg, sec := visitContainerConfigmapAndSecretNames(corev1.Container(ephemeralCon.DeepCopy().EphemeralContainerCommon))
		cfgSets = cfgSets.Union(cfg)
		secretSets = secretSets.Union(sec)
	}
	for _, volume := range deployment.Spec.Template.Spec.Volumes {
		cfg, sec, pvc := visitVolumeConfigmapAndSecretAndPvcNames(volume)
		cfgSets = cfgSets.Union(cfg)
		secretSets = secretSets.Union(sec)
		pvcSets = pvcSets.Union(pvc)
	}
	for _, sec := range deployment.Spec.Template.Spec.ImagePullSecrets {
		secretSets.Insert(sec.Name)
	}
	return cfgSets, secretSets, pvcSets
}

func onStatefulSetAddAndUpdate(clusterID string, obj interface{}) {
	sts := obj.(*appsv1.StatefulSet)
	labels := sts.GetLabels()
	serviceName := labels[setting.ServiceLabel]
	product, continueFlag := GetProductAndFilterNsWithCluster(clusterID, sts.Namespace, sts.Name, serviceName)
	if !continueFlag {
		return
	}

	configMaps, secrets, pvcs := VisitStatefulSet(sts)
	envSvcDepend := &models.EnvSvcDepend{
		ProductName:   product.ProductName,
		EnvName:       product.EnvName,
		Namespace:     sts.Namespace,
		ServiceName:   serviceName,
		ServiceModule: sts.Name,
		WorkloadType:  setting.StatefulSet,
		ConfigMaps:    configMaps.List(),
		Pvcs:          pvcs.List(),
		Secrets:       secrets.List(),
	}

	if err := commonrepo.NewEnvSvcDependColl().CreateOrUpdate(envSvcDepend); err != nil {
		log.Error("onStatefulSetAdd EnvSvcDepend CreateOrUpdate error:", err)
	}
}

func onStatefulSetDelete(clusterID string, obj interface{}) {
	sts, ok := obj.(*appsv1.StatefulSet)
	if !ok {
		tombstone, ok := obj.(cache.DeletedFinalStateUnknown)
		if !ok {
			return
		}
		sts, ok = tombstone.Obj.(*appsv1.StatefulSet)
		if !ok {
			return
		}
	}
	labels := sts.GetLabels()
	serviceName := labels[setting.ServiceLabel]
	product, continueFlag := GetProductAndFilterNsWithCluster(clusterID, sts.Namespace, sts.Name, serviceName)
	if !continueFlag {
		return
	}
	opts := &commonrepo.DeleteEnvSvcDependOption{
		ProductName:   product.ProductName,
		EnvName:       product.EnvName,
		ServiceName:   serviceName,
		ServiceModule: sts.Name,
	}
	if err := commonrepo.NewEnvSvcDependColl().Delete(opts); err != nil {
		log.Error("onStatefulSetDelete EnvSvcDepend Delete error:", err)
	}
}

func VisitStatefulSet(sts *appsv1.StatefulSet) (sets.String, sets.String, sets.String) {
	cfgSets := sets.NewString()
	secretSets := sets.NewString()
	pvcSets := sets.NewString()
	for _, initCon := range sts.Spec.Template.Spec.InitContainers {
		cfg, sec := visitContainerConfigmapAndSecretNames(initCon)
		cfgSets = cfgSets.Union(cfg)
		secretSets = secretSets.Union(sec)
	}
	for _, con := range sts.Spec.Template.Spec.Containers {
		cfg, sec := visitContainerConfigmapAndSecretNames(con)
		cfgSets = cfgSets.Union(cfg)
		secretSets = secretSets.Union(sec)
	}
	for _, ephemeralCon := range sts.Spec.Template.Spec.EphemeralContainers {
		cfg, sec := visitContainerConfigmapAndSecretNames(corev1.Container(ephemeralCon.DeepCopy().EphemeralContainerCommon))
		cfgSets = cfgSets.Union(cfg)
		secretSets = secretSets.Union(sec)
	}
	for _, volume := range sts.Spec.Template.Spec.Volumes {
		cfg, sec, pvc := visitVolumeConfigmapAndSecretAndPvcNames(volume)
		cfgSets = cfgSets.Union(cfg)
		secretSets = secretSets.Union(sec)
		pvcSets = pvcSets.Union(pvc)
	}
	for _, sec := range sts.Spec.Template.Spec.ImagePullSecrets {
		secretSets.Insert(sec.Name)
	}
	return cfgSets, secretSets, pvcSets
}

func onDaemonSetAddAndUpdate(clusterID string, obj interface{}) {
	daemonSet := obj.(*appsv1.DaemonSet)
	serviceName := daemonSet.GetLabels()[setting.ServiceLabel]
	product, continueFlag := GetProductAndFilterNsWithCluster(clusterID, daemonSet.Namespace, daemonSet.Name, serviceName)
	if !continueFlag {
		return
	}

	configMaps, secrets, pvcs := VisitDaemonSet(daemonSet)
	envSvcDepend := &models.EnvSvcDepend{
		ProductName:   product.ProductName,
		EnvName:       product.EnvName,
		Namespace:     daemonSet.Namespace,
		ServiceName:   serviceName,
		ServiceModule: daemonSet.Name,
		WorkloadType:  setting.DaemonSet,
		ConfigMaps:    configMaps.List(),
		Pvcs:          pvcs.List(),
		Secrets:       secrets.List(),
	}
	if err := commonrepo.NewEnvSvcDependColl().CreateOrUpdate(envSvcDepend); err != nil {
		log.Error("onDaemonSetAddAndUpdate EnvSvcDepend CreateOrUpdate error:", err)
	}
}

func onDaemonSetDelete(clusterID string, obj interface{}) {
	daemonSet, ok := obj.(*appsv1.DaemonSet)
	if !ok {
		tombstone, ok := obj.(cache.DeletedFinalStateUnknown)
		if !ok {
			return
		}
		daemonSet, ok = tombstone.Obj.(*appsv1.DaemonSet)
		if !ok {
			return
		}
	}
	serviceName := daemonSet.GetLabels()[setting.ServiceLabel]
	product, continueFlag := GetProductAndFilterNsWithCluster(clusterID, daemonSet.Namespace, daemonSet.Name, serviceName)
	if !continueFlag {
		return
	}
	opts := &commonrepo.DeleteEnvSvcDependOption{
		ProductName:   product.ProductName,
		EnvName:       product.EnvName,
		ServiceName:   serviceName,
		ServiceModule: daemonSet.Name,
	}
	if err := commonrepo.NewEnvSvcDependColl().Delete(opts); err != nil {
		log.Error("onDaemonSetDelete EnvSvcDepend Delete error:", err)
	}
}

func VisitDaemonSet(daemonSet *appsv1.DaemonSet) (sets.String, sets.String, sets.String) {
	cfgSets := sets.NewString()
	secretSets := sets.NewString()
	pvcSets := sets.NewString()
	for _, initCon := range daemonSet.Spec.Template.Spec.InitContainers {
		cfg, sec := visitContainerConfigmapAndSecretNames(initCon)
		cfgSets = cfgSets.Union(cfg)
		secretSets = secretSets.Union(sec)
	}
	for _, con := range daemonSet.Spec.Template.Spec.Containers {
		cfg, sec := visitContainerConfigmapAndSecretNames(con)
		cfgSets = cfgSets.Union(cfg)
		secretSets = secretSets.Union(sec)
	}
	for _, ephemeralCon := range daemonSet.Spec.Template.Spec.EphemeralContainers {
		cfg, sec := visitContainerConfigmapAndSecretNames(corev1.Container(ephemeralCon.DeepCopy().EphemeralContainerCommon))
		cfgSets = cfgSets.Union(cfg)
		secretSets = secretSets.Union(sec)
	}
	for _, volume := range daemonSet.Spec.Template.Spec.Volumes {
		cfg, sec, pvc := visitVolumeConfigmapAndSecretAndPvcNames(volume)
		cfgSets = cfgSets.Union(cfg)
		secretSets = secretSets.Union(sec)
		pvcSets = pvcSets.Union(pvc)
	}
	for _, sec := range daemonSet.Spec.Template.Spec.ImagePullSecrets {
		secretSets.Insert(sec.Name)
	}
	return cfgSets, secretSets, pvcSets
}

func GetProductAndFilterNs(namespace, workloadName, svcName string) (*models.Product, bool) {
	return GetProductAndFilterNsWithCluster("", namespace, workloadName, svcName)
}

func GetProductAndFilterNsWithCluster(clusterID, namespace, workloadName, svcName string) (*models.Product, bool) {
	opt := &commonrepo.ProductListOptions{Namespace: namespace}
	if clusterID != "" && clusterID != setting.LocalClusterID {
		opt.ClusterID = clusterID
	}
	products, err := commonrepo.NewProductColl().List(opt)
	if err != nil {
		if !commonrepo.IsErrNoDocuments(err) {
			log.Error("GetProductAndFilterNs err:", err)
		}
		return nil, false
	}

	for _, product := range products {
		if !matchProductCluster(product.ClusterID, clusterID) {
			continue
		}
		if !matchK8sProductService(product, workloadName, svcName) {
			continue
		}
		if !product.IsExisted && !isZadigCreatedNamespace(normalizeInformerClusterID(product.ClusterID), namespace) {
			continue
		}
		return product, true
	}
	return nil, false
}

func visitContainerConfigmapAndSecretNames(container corev1.Container) (sets.String, sets.String) {
	cfgSets := sets.NewString()
	secretSets := sets.NewString()
	for _, env := range container.EnvFrom {
		if env.ConfigMapRef != nil {
			cfgSets.Insert(env.ConfigMapRef.Name)
		}
		if env.SecretRef != nil {
			secretSets.Insert(env.SecretRef.Name)
		}
	}
	for _, envVar := range container.Env {
		if envVar.ValueFrom != nil && envVar.ValueFrom.ConfigMapKeyRef != nil {
			cfgSets.Insert(envVar.ValueFrom.ConfigMapKeyRef.Name)
		}
		if envVar.ValueFrom != nil && envVar.ValueFrom.SecretKeyRef != nil {
			secretSets.Insert(envVar.ValueFrom.SecretKeyRef.Name)
		}
	}
	return cfgSets, secretSets
}

func visitVolumeConfigmapAndSecretAndPvcNames(volume corev1.Volume) (sets.String, sets.String, sets.String) {
	cfgSets := sets.NewString()
	secretSets := sets.NewString()
	pvcSets := sets.NewString()
	source := &volume.VolumeSource
	switch {
	case source.Projected != nil:
		for j := range source.Projected.Sources {
			if source.Projected.Sources[j].ConfigMap != nil {
				cfgSets.Insert(source.Projected.Sources[j].ConfigMap.Name)
			}
			if source.Projected.Sources[j].Secret != nil {
				secretSets.Insert(source.Projected.Sources[j].Secret.Name)
			}
		}
	case source.ConfigMap != nil:
		cfgSets.Insert(source.ConfigMap.Name)
	case source.Secret != nil:
		secretSets.Insert(source.Secret.SecretName)
	case source.PersistentVolumeClaim != nil:
		pvcSets.Insert(source.PersistentVolumeClaim.ClaimName)
	}
	return cfgSets, secretSets, pvcSets
}

func StartClusterInformer() {
	for {
		k8sClusters, err := mongodb.NewK8SClusterColl().List(nil)
		if err != nil && !mongodb.IsErrNoDocuments(err) {
			log.Error("StartClusterInformer list cluster error:%s", err)
			return
		}

		for _, cluster := range k8sClusters {
			if cluster.Status != setting.Normal {
				DeleteClusterInformer(cluster.ID.Hex())
				continue
			}
			clientset, err := clientmanager.NewKubeClientManager().GetKubernetesClientSet(cluster.ID.Hex())
			if err != nil {
				log.Errorf("failed to create kubernetes clientset for clusterID: %s, the error is: %s", cluster.ID.Hex(), err)
				continue
			}

			_, err = NewClusterInformerFactory(cluster.ID.Hex(), clientset)
			if err != nil {
				log.Errorf("failed to NewClusterInformerFactory clusterID: %s, the error is: %s", cluster.ID.Hex(), err)
				continue
			}
		}

		deleteClustInf := func(key, value interface{}) bool {
			for _, cluster := range k8sClusters {
				if key.(string) == cluster.ID.Hex() {
					return true
				}
			}
			DeleteClusterInformer(key.(string))
			return true
		}
		ClusterInformersMap.Range(deleteClustInf)

		time.Sleep(5 * time.Second)
	}
}
