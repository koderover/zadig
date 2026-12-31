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

package getter

import (
	"time"

	"github.com/patrickmn/go-cache"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/koderover/zadig/v2/pkg/setting"
)

const (
	GatewayAPIVersionV1 = "v1"
	GatewayAPIV1Beta1   = "v1beta1"
)

// GatewayAPIGVKs maps Gateway API Kind -> discovered GroupVersionKind (read-only once cached).
type GatewayAPIGVKs map[string]schema.GroupVersionKind

var gatewayAPIDiscoveryCache = cache.New(5*time.Minute, 10*time.Minute)

// DiscoverGatewayAPIGVKs checks whether Gateway API CRDs (Gateway, HTTPRoute) exist in the cluster,
// preferring v1 and falling back to v1beta1. Results are cached per clusterID only when discovery succeeds
// cleanly (including explicit 404 NotFound); transient errors are returned and not cached.
func DiscoverGatewayAPIGVKs(clusterID string, disc discovery.DiscoveryInterface) (GatewayAPIGVKs, error) {
	if disc == nil {
		return nil, nil
	}
	if clusterID != "" {
		if cached, ok := gatewayAPIDiscoveryCache.Get(clusterID); ok {
			return cached.(GatewayAPIGVKs), nil
		}
	}

	gvks := make(GatewayAPIGVKs)
	var transientErr error
	for _, ver := range []string{GatewayAPIVersionV1, GatewayAPIV1Beta1} {
		gv := setting.GatewayAPIGroup + "/" + ver
		resList, err := disc.ServerResourcesForGroupVersion(gv)
		if err != nil {
			if !apierrors.IsNotFound(err) && transientErr == nil {
				transientErr = err
			}
			continue
		}
		if resList == nil {
			continue
		}
		for _, r := range resList.APIResources {
			switch r.Kind {
			case setting.Gateway, setting.HTTPRoute:
				if _, exists := gvks[r.Kind]; !exists {
					gvks[r.Kind] = schema.GroupVersionKind{
						Group:   setting.GatewayAPIGroup,
						Version: ver,
						Kind:    r.Kind,
					}
				}
			}
		}
	}

	if clusterID != "" && transientErr == nil {
		gatewayAPIDiscoveryCache.SetDefault(clusterID, gvks)
	}
	return gvks, transientErr
}

// ListUnstructuredGatewayRoutes lists HTTPRoute objects in namespace via reader
// and returns the discovered GVK map so callers can reuse it for subsequent Gateway lookups.
func ListUnstructuredGatewayRoutes(clusterID, namespace string, reader client.Reader, disc discovery.DiscoveryInterface) ([]*unstructured.Unstructured, GatewayAPIGVKs, error) {
	gvks, firstErr := DiscoverGatewayAPIGVKs(clusterID, disc)

	res := make([]*unstructured.Unstructured, 0)
	gvk := gvks[setting.HTTPRoute]
	if gvk.Kind == "" {
		return res, gvks, firstErr
	}
	listGVK := schema.GroupVersionKind{
		Group:   gvk.Group,
		Version: gvk.Version,
		Kind:    gvk.Kind + "List",
	}
	items, err := ListUnstructuredResourceInCache(namespace, nil, nil, listGVK, reader)
	if err != nil {
		if firstErr == nil {
			firstErr = err
		}
		return res, gvks, firstErr
	}
	for _, item := range items {
		if item.GetKind() == "" {
			item.SetGroupVersionKind(gvk)
		}
		res = append(res, item)
	}
	return res, gvks, firstErr
}

// ListUnstructuredGateways lists Gateway objects in namespace via reader.
func ListUnstructuredGateways(clusterID, namespace string, reader client.Reader, disc discovery.DiscoveryInterface) ([]*unstructured.Unstructured, error) {
	gvks, firstErr := DiscoverGatewayAPIGVKs(clusterID, disc)
	gvk := gvks[setting.Gateway]
	if gvk.Kind == "" {
		return make([]*unstructured.Unstructured, 0), firstErr
	}
	listGVK := schema.GroupVersionKind{
		Group:   gvk.Group,
		Version: gvk.Version,
		Kind:    gvk.Kind + "List",
	}
	items, err := ListUnstructuredResourceInCache(namespace, nil, nil, listGVK, reader)
	if err != nil {
		if firstErr == nil {
			firstErr = err
		}
		return make([]*unstructured.Unstructured, 0), firstErr
	}
	for _, item := range items {
		if item.GetKind() == "" {
			item.SetGroupVersionKind(gvk)
		}
	}
	return items, firstErr
}

// GetUnstructuredGatewayByGVK fetches a single Gateway API object using an already-discovered GVK.
func GetUnstructuredGatewayByGVK(namespace, name string, gvk schema.GroupVersionKind, reader client.Reader) (*unstructured.Unstructured, bool, error) {
	if gvk.Kind == "" {
		return nil, false, nil
	}
	u := &unstructured.Unstructured{}
	u.SetGroupVersionKind(gvk)
	found, err := GetResourceInCache(namespace, name, u, reader)
	if err != nil || !found {
		return nil, false, err
	}
	if u.GetKind() == "" {
		u.SetGroupVersionKind(gvk)
	}
	return u, true, nil
}

// GetUnstructuredGatewayResource fetches a single HTTPRoute or Gateway by namespace, name, and kind.
func GetUnstructuredGatewayResource(clusterID, namespace, name, kind string, reader client.Reader, disc discovery.DiscoveryInterface) (*unstructured.Unstructured, bool, error) {
	gvks, err := DiscoverGatewayAPIGVKs(clusterID, disc)
	gvk := gvks[kind]
	if gvk.Kind == "" {
		return nil, false, err
	}
	return GetUnstructuredGatewayByGVK(namespace, name, gvk, reader)
}
