/*
Copyright 2026 The KodeRover Authors.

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
	"fmt"
	"strings"

	"go.uber.org/zap"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/kube"
	commonutil "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/util"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/tool/clientmanager"
	"github.com/koderover/zadig/v2/pkg/tool/kube/getter"
)

// refreshECRRegistrySecrets refreshes the pull secrets of the ECR registries in the namespace of the env.
// images are the images the current operation will pull. When the credential of a registry cannot be fetched,
// it fails if any of the images is stored in that registry, otherwise the registry is skipped so that an
// unrelated registry does not block the operation.
func refreshECRRegistrySecrets(product *commonmodels.Product, images []string, log *zap.SugaredLogger) error {
	regs, err := commonservice.ListRegistryNamespaces("", false, log)
	if err != nil {
		return fmt.Errorf("failed to list registries, error: %w", err)
	}

	for _, reg := range regs {
		if reg.RegProvider != config.RegistryTypeAWS {
			continue
		}
		if _, err := commonutil.DecodeRegistry(reg); err != nil {
			if registryHostsAnyImage(reg, images) {
				return fmt.Errorf("failed to get credential of registry %s, error: %w", reg.RegAddr, err)
			}
			log.Errorf("failed to get credential of registry %s(%s), it is not used by the current operation and is skipped, error: %s", reg.RegAddr, reg.ID.Hex(), err)
			continue
		}
		if err := kube.CreateOrUpdateRegistrySecret(product.Namespace, product.ClusterID, reg, false); err != nil {
			return fmt.Errorf("failed to update pull secret for registry: %s, the error is: %w", reg.ID.Hex(), err)
		}
	}
	return nil
}

// serviceImages returns the images of the service in the env, the container named excludeContainer is left out.
func serviceImages(product *commonmodels.Product, serviceName, excludeContainer string) []string {
	images := make([]string, 0)
	for _, svc := range product.GetSvcList() {
		if svc == nil || svc.ServiceName != serviceName {
			continue
		}
		for _, container := range svc.Containers {
			if container == nil || container.Image == "" || (excludeContainer != "" && container.Name == excludeContainer) {
				continue
			}
			images = append(images, container.Image)
		}
	}
	return images
}

// workloadImages returns the images of the containers and init containers of the workload.
func workloadImages(product *commonmodels.Product, workloadType, name string) ([]string, error) {
	kubeClient, err := clientmanager.NewKubeClientManager().GetControllerRuntimeClient(product.ClusterID)
	if err != nil {
		return nil, err
	}

	var podSpec *corev1.PodSpec
	var found bool
	switch workloadType {
	case setting.Deployment:
		var obj *appsv1.Deployment
		obj, found, err = getter.GetDeployment(product.Namespace, name, kubeClient)
		if found {
			podSpec = &obj.Spec.Template.Spec
		}
	case setting.StatefulSet:
		var obj *appsv1.StatefulSet
		obj, found, err = getter.GetStatefulSet(product.Namespace, name, kubeClient)
		if found {
			podSpec = &obj.Spec.Template.Spec
		}
	case setting.DaemonSet:
		var obj *appsv1.DaemonSet
		obj, found, err = getter.GetDaemonSet(product.Namespace, name, kubeClient)
		if found {
			podSpec = &obj.Spec.Template.Spec
		}
	}
	if err != nil {
		return nil, err
	}
	return podSpecImages(podSpec), nil
}

// podSpecImages returns the images of the containers and init containers in the pod spec.
func podSpecImages(podSpec *corev1.PodSpec) []string {
	if podSpec == nil {
		return nil
	}
	images := make([]string, 0, len(podSpec.InitContainers)+len(podSpec.Containers))
	for _, c := range podSpec.InitContainers {
		images = append(images, c.Image)
	}
	for _, c := range podSpec.Containers {
		images = append(images, c.Image)
	}
	return images
}

// registryHostsAnyImage returns whether any of the images is stored in the registry.
func registryHostsAnyImage(reg *commonmodels.RegistryNamespace, images []string) bool {
	addr, err := reg.GetRegistryAddress()
	if err != nil {
		return false
	}
	prefix := strings.TrimSuffix(addr, "/")
	if namespace := strings.Trim(reg.Namespace, "/"); namespace != "" {
		prefix = prefix + "/" + namespace
	}
	prefix += "/"
	for _, image := range images {
		if strings.HasPrefix(image, prefix) {
			return true
		}
	}
	return false
}
