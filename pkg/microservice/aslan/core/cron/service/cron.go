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

	"github.com/koderover/zadig/v2/pkg/tool/clientmanager"
	"go.uber.org/zap"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/labels"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/tool/cache"
	"github.com/koderover/zadig/v2/pkg/tool/kube/getter"
	"github.com/koderover/zadig/v2/pkg/tool/kube/updater"
)

const (
	cleanJobCronLockKey       = "CleanJobCronLock"
	cleanConfigmapCronLockKey = "CleanConfigmapCronLock"
	cronCleanListPageSize     = 500
)

func CleanJobCronJob(log *zap.SugaredLogger) {
	lock := cache.NewRedisLockWithExpiry(cleanJobCronLockKey, 30*time.Minute)
	if err := lock.TryLock(); err != nil {
		log.Infof("clean job cron is already running, skip duplicate trigger")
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

	workflowSelector := labels.Set{"p-type": "workflow"}.AsSelector()
	singleSelector := labels.Set{"p-type": "single"}.AsSelector()
	testSelector := labels.Set{"p-type": "test"}.AsSelector()
	artifactSelector := labels.Set{"p-type": "artifact"}.AsSelector()
	cleanJob(config.Namespace(), workflowSelector, "", apiReader, log)
	cleanJob(config.Namespace(), singleSelector, "", apiReader, log)
	cleanJob(config.Namespace(), testSelector, "", apiReader, log)
	cleanJob(config.Namespace(), artifactSelector, "", apiReader, log)
	cleanServiceJob("", kubeClient, log)
	log.Infof("finnish clean job...")
}

func CleanConfigmapCronJob(log *zap.SugaredLogger) {
	lock := cache.NewRedisLockWithExpiry(cleanConfigmapCronLockKey, 30*time.Minute)
	if err := lock.TryLock(); err != nil {
		log.Infof("clean configmap cron is already running, skip duplicate trigger")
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

	workflowSelector := labels.Set{"p-type": "workflow"}.AsSelector()
	singleSelector := labels.Set{"p-type": "single"}.AsSelector()
	testSelector := labels.Set{"p-type": "test"}.AsSelector()
	artifactSelector := labels.Set{"p-type": "artifact"}.AsSelector()
	cleanConfigmap(config.Namespace(), "", workflowSelector, apiReader, kubeClient, log)
	cleanConfigmap(config.Namespace(), "", singleSelector, apiReader, kubeClient, log)
	cleanConfigmap(config.Namespace(), "", testSelector, apiReader, kubeClient, log)
	cleanConfigmap(config.Namespace(), "", artifactSelector, apiReader, kubeClient, log)
	cleanServiceConfigmap("", kubeClient, log)
	log.Infof("finnish clean configmap...")
}

func cleanJob(namespace string, selector labels.Selector, clusterID string, apiReader client.Reader, log *zap.SugaredLogger) {
	cutoff := time.Now().Unix() - 60*60*24
	continueToken := ""
	for {
		jobList := &batchv1.JobList{}
		opts := []client.ListOption{
			client.InNamespace(namespace),
			client.MatchingLabelsSelector{Selector: selector},
			client.Limit(cronCleanListPageSize),
		}
		if continueToken != "" {
			opts = append(opts, client.Continue(continueToken))
		}
		if err := apiReader.List(context.TODO(), jobList, opts...); err != nil {
			log.Infof("[%s]list jobs error: %v", namespace, err)
			return
		}
		for i := range jobList.Items {
			job := &jobList.Items[i]
			if job.CreationTimestamp.Unix() < cutoff {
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
		continueToken = jobList.Continue
		if continueToken == "" {
			break
		}
	}
}

func cleanConfigmap(namespace, clusterID string, selector labels.Selector, apiReader client.Reader, cl client.Client, log *zap.SugaredLogger) {
	cutoff := time.Now().Unix() - 60*60*24*7
	continueToken := ""
	for {
		cmList := &corev1.ConfigMapList{}
		opts := []client.ListOption{
			client.InNamespace(namespace),
			client.MatchingLabelsSelector{Selector: selector},
			client.Limit(cronCleanListPageSize),
		}
		if continueToken != "" {
			opts = append(opts, client.Continue(continueToken))
		}
		if err := apiReader.List(context.TODO(), cmList, opts...); err != nil {
			log.Infof("[%s]list configmaps error: %v", namespace, err)
			return
		}

		for i := range cmList.Items {
			configmap := &cmList.Items[i]
			// configmap 保留七天
			if configmap.CreationTimestamp.Unix() < cutoff {
				name := configmap.Name
				log.Infof("[%s][%s]deleting configmap", namespace, name)
				err := ensureDeleteConfigmap(namespace, name, clusterID, cl, log)
				if err != nil {
					log.Infof("[%s][%s]delete configmap error: %v", namespace, name, err)
				} else {
					log.Infof("[%s][%s]delete configmap", namespace, name)
				}
			}
		}
		continueToken = cmList.Continue
		if continueToken == "" {
			break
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
