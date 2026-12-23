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
	"errors"
	"sort"
	"time"

	"go.uber.org/zap"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/tool/cache"
	"github.com/koderover/zadig/v2/pkg/tool/clientmanager"
	"github.com/koderover/zadig/v2/pkg/tool/kube/getter"
	"github.com/koderover/zadig/v2/pkg/tool/kube/updater"
)

const (
	cleanJobCronLockKey       = "CleanJobCronLock"
	cleanConfigmapCronLockKey = "CleanConfigmapCronLock"
	cronCleanListPageSize     = 500
)

func CleanJobCronJob(log *zap.SugaredLogger) {
	lock := cache.NewRedisTryLock(cleanJobCronLockKey, 30*time.Minute)
	if err := lock.TryLock(); err != nil {
		if cache.IsLockTaken(err) {
			log.Infof("clean job cron is already running, skip duplicate trigger")
			return
		}
		log.Errorf("failed to acquire clean job cron lock: %v", err)
		return
	}
	defer lock.Unlock()

	log.Infof("start clean job...")
	manager := clientmanager.NewKubeClientManager()
	kubeClient, err := manager.GetControllerRuntimeClient("")
	if err != nil {
		log.Errorf("failed to create kubernetes client, error: %s", err)
		return
	}
	apiReader, err := manager.GetControllerRuntimeAPIReader("")
	if err != nil {
		log.Errorf("failed to get kubernetes API reader: %s", err)
		return
	}

	cleanExpiredResources(config.Namespace(), batchv1.SchemeGroupVersion.WithKind("Job"), 24*time.Hour, time.Minute, apiReader, kubeClient, log)
	cleanServiceJob("", kubeClient, log)
	log.Infof("finnish clean job...")
}

func CleanConfigmapCronJob(log *zap.SugaredLogger) {
	lock := cache.NewRedisTryLock(cleanConfigmapCronLockKey, 30*time.Minute)
	if err := lock.TryLock(); err != nil {
		if cache.IsLockTaken(err) {
			log.Infof("clean configmap cron is already running, skip duplicate trigger")
			return
		}
		log.Errorf("failed to acquire clean configmap cron lock: %v", err)
		return
	}
	defer lock.Unlock()

	log.Infof("start clean configmap...")
	manager := clientmanager.NewKubeClientManager()
	kubeClient, err := manager.GetControllerRuntimeClient("")
	if err != nil {
		log.Errorf("failed to create kubernetes client, error: %s", err)
		return
	}
	apiReader, err := manager.GetControllerRuntimeAPIReader("")
	if err != nil {
		log.Errorf("failed to get kubernetes API reader: %s", err)
		return
	}

	cleanExpiredResources(config.Namespace(), corev1.SchemeGroupVersion.WithKind("ConfigMap"), 7*24*time.Hour, 20*time.Second, apiReader, kubeClient, log)
	cleanServiceConfigmap("", kubeClient, log)
	log.Infof("finnish clean configmap...")
}

type expiredResource struct {
	name string
	uid  types.UID
}

func cleanExpiredResources(namespace string, gvk schema.GroupVersionKind, retention, deleteTimeout time.Duration, apiReader client.Reader, cl client.Client, log *zap.SugaredLogger) {
	ctx := context.Background()
	cutoff := time.Now().Add(-retention).Unix()
	for _, pType := range []string{"workflow", "single", "test", "artifact"} {
		// Finish paging before waiting for deletions so the continue token stays valid.
		resources, err := listExpiredResources(ctx, apiReader, namespace, gvk, pType, cutoff)
		if apierrors.IsResourceExpired(err) {
			log.Warnf("[%s] %s list expired for p-type=%s, restarting once", namespace, gvk.Kind, pType)
			resources, err = listExpiredResources(ctx, apiReader, namespace, gvk, pType, cutoff)
		}
		if err != nil {
			log.Errorf("[%s] failed to list %s for p-type=%s: %v", namespace, gvk.Kind, pType, err)
			continue
		}

		for _, resource := range resources {
			obj := &metav1.PartialObjectMetadata{}
			obj.SetGroupVersionKind(gvk)
			obj.Namespace, obj.Name = namespace, resource.name
			err := cl.Delete(ctx, obj, client.Preconditions{UID: &resource.uid}, client.PropagationPolicy(metav1.DeletePropagationForeground))
			if apierrors.IsNotFound(err) {
				continue
			}
			if apierrors.IsConflict(err) {
				log.Debugf("[%s][%s] skip deleting %s due to conflict: %v", namespace, resource.name, gvk.Kind, err)
				continue
			}
			if err != nil {
				log.Errorf("[%s][%s] delete %s error: %v", namespace, resource.name, gvk.Kind, err)
				continue
			}

			key := client.ObjectKeyFromObject(obj)
			var lastGetErr error
			err = wait.PollUntilContextTimeout(ctx, time.Second, deleteTimeout, true, func(ctx context.Context) (bool, error) {
				err := apiReader.Get(ctx, key, obj)
				if apierrors.IsNotFound(err) {
					return true, nil
				}
				if err != nil {
					if apierrors.IsForbidden(err) || apierrors.IsUnauthorized(err) {
						return false, err
					}
					lastGetErr = err
					return false, nil
				}
				lastGetErr = nil
				return obj.UID != resource.uid, nil
			})
			if err != nil {
				if lastGetErr != nil {
					log.Errorf("[%s][%s] wait for %s deletion failed: %v (last get error: %v)", namespace, resource.name, gvk.Kind, err, lastGetErr)
				} else {
					log.Errorf("[%s][%s] wait for %s deletion failed: %v", namespace, resource.name, gvk.Kind, err)
				}
				continue
			}
			log.Infof("[%s][%s] deleted %s", namespace, resource.name, gvk.Kind)
		}
	}
}

func listExpiredResources(ctx context.Context, apiReader client.Reader, namespace string, gvk schema.GroupVersionKind, pType string, cutoff int64) ([]expiredResource, error) {
	var resources []expiredResource
	var token string
	for {
		page := &metav1.PartialObjectMetadataList{}
		page.SetGroupVersionKind(gvk.GroupVersion().WithKind(gvk.Kind + "List"))
		err := apiReader.List(ctx, page, client.InNamespace(namespace), client.MatchingLabels{"p-type": pType},
			client.Limit(cronCleanListPageSize), client.Continue(token))
		if err != nil {
			return nil, err
		}
		for i := range page.Items {
			item := &page.Items[i]
			if item.CreationTimestamp.Unix() < cutoff {
				resources = append(resources, expiredResource{name: item.Name, uid: item.UID})
			}
		}
		token = page.Continue
		if token == "" {
			return resources, nil
		}
	}
}

func cleanServiceJob(clusterID string, client client.Client, log *zap.SugaredLogger) {
	taskServiceMap, err := commonservice.GetServiceTasks(log)
	if err != nil {
		log.Infof("cleanServiceJob getServiceTasks error: %v", err)
		return
	}
	for namespace, serviceNames := range taskServiceMap {
		for _, serviceName := range serviceNames {
			selector := labels.Set{setting.ServiceLabel: serviceName}.AsSelector()
			log.Infof("[%s][%+v] cleanServiceJob", namespace, selector)
			jobList, err := getter.ListJobs(namespace, selector, client)
			if err != nil {
				log.Infof("[%s][%s]list jobs error: %v", namespace, serviceName, err)
				continue
			}
			sort.SliceStable(jobList, func(i, j int) bool {
				return jobList[i].CreationTimestamp.Unix() > jobList[j].CreationTimestamp.Unix()
			})

			for index, job := range jobList {
				if index > 0 && job.CreationTimestamp.Unix() < time.Now().Unix()-60*60*24 {
					name := job.Name
					log.Infof("[%s][%s]deleting job", namespace, name)
					err := ensureDeleteJob(namespace, name, clusterID, log)
					if err != nil {
						log.Infof("[%s][%s]delete job error: %v", namespace, name, err)
					} else {
						log.Infof("[%s][%s]deleted job", namespace, name)
					}
				}
			}
		}
	}
}

func cleanServiceConfigmap(clusterID string, client client.Client, log *zap.SugaredLogger) {
	taskServiceMap, err := commonservice.GetServiceTasks(log)
	if err != nil {
		log.Infof("cleanServiceConfigmap getServiceTasks error: %v", err)
		return
	}
	for namespace, serviceNames := range taskServiceMap {
		for _, serviceName := range serviceNames {
			selector := labels.Set{setting.ServiceLabel: serviceName}.AsSelector()
			log.Infof("[%s][%v] cleanServiceJob", namespace, selector)
			configmaps, err := getter.ListConfigMaps(namespace, selector, client)
			if err != nil {
				log.Infof("[%s][%s]list configmaps error: %v", namespace, serviceName, err)
				continue
			}
			sort.SliceStable(configmaps, func(i, j int) bool {
				return configmaps[i].CreationTimestamp.Unix() > configmaps[j].CreationTimestamp.Unix()
			})

			for index, configmap := range configmaps {
				// configmap 保留七天
				if index > 0 && configmap.CreationTimestamp.Unix() < time.Now().Unix()-60*60*24*7 {
					name := configmap.Name
					log.Infof("[%s][%s]deleting configmap", namespace, name)
					err := ensureDeleteConfigmap(namespace, name, clusterID, client, log)
					if err != nil {
						log.Infof("[%s][%s]delete configmap error: %v", namespace, name, err)
					} else {
						log.Infof("[%s][%s]delete configmap", namespace, name)
					}
				}
			}
		}
	}
}

func ensureDeleteJob(namespace, jobName, clusterID string, log *zap.SugaredLogger) error {
	return updater.DeleteJobAndWaitV2(context.TODO(), clusterID, namespace, jobName)
}

func ensureDeleteConfigmap(namespace, configmapName, clusterID string, client client.Client, log *zap.SugaredLogger) error {

	_, found, err := getter.GetConfigMap(namespace, configmapName, client)
	if err == nil && found {
		updater.DeleteConfigMapV2(context.TODO(), clusterID, namespace, configmapName)
	}

	deadline := time.Now().Add(20 * time.Second)
	for {
		if time.Now().After(deadline) {
			return errors.New("wait job to be delete timeout")
		}

		_, found, err := getter.GetConfigMap(namespace, configmapName, client)
		if err != nil {
			log.Errorf("[ensureDeleteConfigmap] error: %v", err)
		} else if !found {
			return nil
		}

		time.Sleep(time.Second)
	}
}
