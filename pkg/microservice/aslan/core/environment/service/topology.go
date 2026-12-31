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
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	jsonpatch "github.com/evanphx/json-patch/v5"
	"helm.sh/helm/v3/pkg/storage/driver"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/sets"
	"k8s.io/apimachinery/pkg/util/strategicpatch"
	"k8s.io/apimachinery/pkg/version"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	templatemodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models/template"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	commonservice "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/kube"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/repository"
	commonutil "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/util"
	"github.com/koderover/zadig/v2/pkg/setting"
	kubeclient "github.com/koderover/zadig/v2/pkg/shared/kube/client"
	"github.com/koderover/zadig/v2/pkg/tool/cache"
	"github.com/koderover/zadig/v2/pkg/tool/clientmanager"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	helmtool "github.com/koderover/zadig/v2/pkg/tool/helmclient"
	"github.com/koderover/zadig/v2/pkg/tool/kube/getter"
	"github.com/koderover/zadig/v2/pkg/util"
	"go.uber.org/zap"
)

const (
	TopologySyncStatusSynced    = "synced"
	TopologySyncStatusSyncing   = "syncing"
	TopologySyncStatusOutOfSync = "out_of_sync"
	TopologySyncStatusUnknown   = "unknown"

	TopologyHealthStatusHealthy     = "healthy"
	TopologyHealthStatusProgressing = "progressing"
	TopologyHealthStatusDegraded    = "degraded"
	TopologyHealthStatusUnknown     = "unknown"

	TopologyActionViewYAML    = "view_yaml"
	TopologyActionViewEvents  = "view_events"
	TopologyActionViewLogs    = "view_logs"
	TopologyActionSyncNode    = "sync_node"
	TopologyActionViewDiff    = "view_diff"
	TopologyActionRefreshNode = "refresh_node"
	TopologyActionRestartPod  = "restart_pod"

	podNotReadyDegradedGraceDuration = 2 * time.Minute
)

type TopologyArgs struct {
	ProjectName string
	EnvName     string
	Production  bool
	ServiceName string
	NodeID      string
	Refresh     bool
}

type TopologySyncRequest struct {
	ServiceNames []string `json:"service_names"`
	Strategy     string   `json:"strategy"`
}

type TopologySyncResponse struct {
	Triggered        bool   `json:"triggered"`
	AffectedServices int    `json:"affected_services"`
	Message          string `json:"message"`
}

type TopologyResponse struct {
	Env      *TopologyEnvSummary `json:"env"`
	Summary  *TopologySummary    `json:"summary"`
	Nodes    []*TopologyNode     `json:"nodes"`
	Warnings []*TopologyWarning  `json:"warnings"`
	Edges    []*TopologyEdge     `json:"edges"`
}

type TopologyEnvSummary struct {
	ProjectName     string `json:"project_name"`
	EnvName         string `json:"env_name"`
	Production      bool   `json:"production"`
	Namespace       string `json:"namespace"`
	SyncStatus      string `json:"sync_status"`
	HealthStatus    string `json:"health_status"`
	DisplayStatus   string `json:"display_status"`
	Reason          string `json:"reason"`
	Message         string `json:"message"`
	LastSyncTime    int64  `json:"last_sync_time"`
	LastSyncStatus  string `json:"last_sync_status"`
	LastRefreshTime int64  `json:"last_refresh_time"`
}

type TopologySummary struct {
	TotalNodes      int `json:"total_nodes"`
	Synced          int `json:"synced"`
	Syncing         int `json:"syncing"`
	OutOfSync       int `json:"out_of_sync"`
	Unknown         int `json:"unknown"`
	Healthy         int `json:"healthy"`
	Progressing     int `json:"progressing"`
	Degraded        int `json:"degraded"`
	RestartablePods int `json:"restartable_pods"`
}

type TopologyNode struct {
	ID            string   `json:"id"`
	ServiceName   string   `json:"service_name"`
	Kind          string   `json:"kind"`
	Group         string   `json:"group"`
	Version       string   `json:"version"`
	Namespace     string   `json:"namespace"`
	Name          string   `json:"name"`
	ParentIDs     []string `json:"parent_ids"`
	ChildIDs      []string `json:"child_ids"`
	SyncStatus    string   `json:"sync_status"`
	HealthStatus  string   `json:"health_status"`
	DisplayStatus string   `json:"display_status"`
	Ready         string   `json:"ready"`
	Reason        string   `json:"reason"`
	Message       string   `json:"message"`
	Actions       []string `json:"actions"`
}

type TopologyEdge struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Relation string `json:"relation"`
}

type TopologyWarning struct {
	Type          string   `json:"type"`
	Message       string   `json:"message"`
	AffectedNodes []string `json:"affected_nodes"`
}

type TopologyNodeResponse struct {
	Node        *TopologyNode `json:"node"`
	RefreshedAt int64         `json:"refreshed_at"`
}

type TopologyDiffResponse struct {
	NodeID       string `json:"node_id"`
	ServiceName  string `json:"service_name"`
	ExpectedYAML string `json:"expected_yaml"`
	LiveYAML     string `json:"live_yaml"`
	SyncStatus   string `json:"sync_status"`
	Message      string `json:"message"`
}

// readerBackedKubeClient delegates Get/List to a direct API reader so refresh=true bypasses informer cache.
type readerBackedKubeClient struct {
	client.Client
	reader client.Reader
}

func (c *readerBackedKubeClient) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	return c.reader.Get(ctx, key, obj, opts...)
}

func (c *readerBackedKubeClient) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	return c.reader.List(ctx, list, opts...)
}

type topologyBuilder struct {
	args          *TopologyArgs
	product       *commonmodels.Product
	kubeClient    client.Client
	apiReader     client.Reader
	clientset     kubernetes.Interface
	serverVersion *version.Info
	versionLess   bool
	now           int64
	nodes         map[string]*TopologyNode
	live          map[string]*unstructured.Unstructured
	expected      map[string]*expectedResource
	serviceOwned  map[string]string
	ownerParents  map[string][]string
	warnings      []*TopologyWarning
	edges         []*TopologyEdge
}

type expectedResource struct {
	ServiceName string
	Manifest    string
	Object      *unstructured.Unstructured
}

type topologyHealth struct {
	Status  string
	Ready   string
	Reason  string
	Message string
}

func BuildEnvironmentTopology(args *TopologyArgs, log *zap.SugaredLogger) (*TopologyResponse, error) {
	builder, err := newTopologyBuilder(args)
	if err != nil {
		return nil, err
	}
	if err := builder.build(log); err != nil {
		return nil, err
	}
	return builder.response(), nil
}

func RefreshTopologyNode(args *TopologyArgs, log *zap.SugaredLogger) (*TopologyNodeResponse, error) {
	builder, err := newTopologyBuilder(args)
	if err != nil {
		return nil, err
	}
	node, err := builder.refreshSingleNode(args.NodeID, log)
	if err != nil {
		return nil, err
	}
	return &TopologyNodeResponse{Node: node, RefreshedAt: time.Now().Unix()}, nil
}

func GetTopologyDiff(args *TopologyArgs, log *zap.SugaredLogger) (*TopologyDiffResponse, error) {
	builder, err := newTopologyBuilder(args)
	if err != nil {
		return nil, err
	}
	node, expected, live, err := builder.resolveNodeForDiff(args.NodeID, log)
	if err != nil {
		return nil, err
	}
	if expected == nil || node.ServiceName == "" || (live == nil && node.Reason != "ResourceMissing") {
		return &TopologyDiffResponse{
			NodeID:      args.NodeID,
			ServiceName: node.ServiceName,
			SyncStatus:  TopologySyncStatusUnknown,
			Message:     "当前节点缺少期望 YAML 或 live YAML，无法查看拓扑 Diff",
		}, nil
	}
	var normalizedExpectedObj *unstructured.Unstructured
	expectedYAML := expected.Manifest
	if expected.Object != nil {
		normalizedExpectedObj = normalizeObjectForDiff(expected.Object)
		if yamlText, err := objectToYAML(normalizedExpectedObj); err == nil {
			expectedYAML = yamlText
		}
	}
	liveYAML := ""
	if live != nil {
		cleanedLive := normalizeObjectForDiff(live)
		cleanupTopologyDefaultedSpec(cleanedLive, normalizedExpectedObj)
		liveYAML, err = objectToYAML(cleanedLive)
		if err != nil {
			return nil, err
		}
	}
	return &TopologyDiffResponse{
		NodeID:       args.NodeID,
		ServiceName:  node.ServiceName,
		ExpectedYAML: expectedYAML,
		LiveYAML:     liveYAML,
		SyncStatus:   node.SyncStatus,
		Message:      node.DisplayStatus,
	}, nil
}

func SyncTopology(args *TopologyArgs, req *TopologySyncRequest, userName, requestID string, log *zap.SugaredLogger) (*TopologySyncResponse, error) {
	if req == nil {
		req = &TopologySyncRequest{}
	}
	strategy := strings.TrimSpace(req.Strategy)
	if strategy == "" {
		strategy = "auto"
	}
	if strategy != "auto" && strategy != "force" {
		return nil, e.ErrInvalidParam.AddDesc(fmt.Sprintf("unsupported sync strategy: %s", req.Strategy))
	}

	syncLock := cache.NewRedisLock(topologySyncLockKey(args.ProjectName, args.EnvName))
	if err := syncLock.TryLock(); err != nil {
		return nil, e.NewHTTPError(http.StatusConflict, fmt.Sprintf("environment %s sync is already in progress", args.EnvName))
	}
	defer func() {
		_ = syncLock.Unlock()
	}()

	product, err := commonrepo.NewProductColl().Find(&commonrepo.ProductFindOptions{
		Name:       args.ProjectName,
		EnvName:    args.EnvName,
		Production: util.GetBoolPointer(args.Production),
	})
	if err != nil {
		return nil, e.ErrFindProduct.AddDesc(fmt.Sprintf("failed to get product info, err: %s", err))
	}
	if environmentIsBusy(product.Status) {
		return nil, e.NewHTTPError(http.StatusConflict, fmt.Sprintf("environment %s is %s, please wait until current operation finishes", args.EnvName, product.Status))
	}
	if product.IsSleeping() {
		return nil, e.NewHTTPError(http.StatusConflict, fmt.Sprintf("environment %s is sleeping, please wake it up before syncing", args.EnvName))
	}
	projectType := getProjectType(args.ProjectName)
	if projectType != setting.K8SDeployType && projectType != setting.HelmDeployType {
		return nil, e.ErrInvalidParam.AddDesc("topology sync only supports Kubernetes environments")
	}

	serviceNames, err := resolveSyncServices(product, projectType, req.ServiceNames)
	if err != nil {
		return nil, err
	}
	if len(serviceNames) == 0 {
		return &TopologySyncResponse{Triggered: false, AffectedServices: 0, Message: "没有可同步的服务"}, nil
	}

	if projectType == setting.HelmDeployType {
		overrideCharts := make([]*commonservice.HelmSvcRenderArg, 0, len(serviceNames))
		for _, serviceName := range serviceNames {
			svcObj := product.GetServiceMap()[serviceName]
			render := svcObj.GetServiceRender()
			var overrideValues []*commonservice.KVPair
			if render.OverrideValues != "" {
				_ = json.Unmarshal([]byte(render.OverrideValues), &overrideValues)
			}
			overrideCharts = append(overrideCharts, &commonservice.HelmSvcRenderArg{
				EnvName:        args.EnvName,
				ServiceName:    svcObj.ServiceName,
				IsChartDeploy:  svcObj.Type == setting.HelmChartDeployType,
				ReleaseName:    svcObj.ReleaseName,
				ChartRepo:      render.ChartRepo,
				ChartName:      render.ChartName,
				ChartVersion:   render.ChartVersion,
				OverrideValues: overrideValues,
				OverrideYaml:   render.GetOverrideYaml(),
				YamlData:       render.OverrideYaml,
				DeployStrategy: commonutil.GetServiceDeployStrategy(svcObj.ServiceName, product.ServiceDeployStrategy),
			})
		}
		if err := updateHelmProduct(args.ProjectName, args.EnvName, userName, requestID, overrideCharts, nil, false, log); err != nil {
			return nil, err
		}
		return &TopologySyncResponse{
			Triggered:        true,
			AffectedServices: len(serviceNames),
			Message:          "同步已触发，请刷新拓扑查看状态",
		}, nil
	}

	renders := make([]*templatemodels.ServiceRender, 0, len(serviceNames))
	overrideResource := make(map[string]bool, len(serviceNames))
	for _, serviceName := range serviceNames {
		serviceObj := product.GetServiceMap()[serviceName]
		renders = append(renders, serviceObj.GetServiceRender())
		if strategy == "force" {
			overrideResource[serviceName] = true
		}
	}

	deployStrategy := cloneDeployStrategy(product.ServiceDeployStrategy)
	filter := func(svc *commonmodels.ProductService) bool {
		return util.InStringArray(svc.ServiceName, serviceNames)
	}
	err = updateK8sProductWithForce(product, userName, requestID, nil, filter, renders, deployStrategy, overrideResource, true, true, product.GlobalVariables, log)
	if err != nil {
		return nil, err
	}
	return &TopologySyncResponse{
		Triggered:        true,
		AffectedServices: len(serviceNames),
		Message:          "同步已触发，请刷新拓扑查看状态",
	}, nil
}

func newTopologyBuilder(args *TopologyArgs) (*topologyBuilder, error) {
	product, err := commonrepo.NewProductColl().Find(&commonrepo.ProductFindOptions{
		Name:       args.ProjectName,
		EnvName:    args.EnvName,
		Production: util.GetBoolPointer(args.Production),
	})
	if err != nil {
		return nil, e.ErrFindProduct.AddDesc(fmt.Sprintf("failed to get product info, err: %s", err))
	}
	if product.Source == setting.SourceFromExternal {
		return nil, e.ErrInvalidParam.AddDesc("topology only supports Kubernetes environments")
	}
	projectType := getProjectType(args.ProjectName)
	if projectType != setting.K8SDeployType && projectType != setting.HelmDeployType {
		return nil, e.ErrInvalidParam.AddDesc("topology only supports Kubernetes environments")
	}
	if args.ServiceName != "" && product.GetServiceMap()[args.ServiceName] == nil {
		return nil, e.ErrNotFound.AddDesc(fmt.Sprintf("service %s not found in environment", args.ServiceName))
	}
	kubeClient, err := clientmanager.NewKubeClientManager().GetControllerRuntimeClient(product.ClusterID)
	if err != nil {
		return nil, err
	}
	apiReader, _ := kube.GetKubeAPIReader(product.ClusterID)
	if args.Refresh && apiReader != nil {
		kubeClient = &readerBackedKubeClient{Client: kubeClient, reader: apiReader}
	}
	clientset, err := clientmanager.NewKubeClientManager().GetKubernetesClientSet(product.ClusterID)
	if err != nil {
		return nil, err
	}
	serverVersion, err := clientset.Discovery().ServerVersion()
	if err != nil {
		return nil, err
	}
	return &topologyBuilder{
		args:          args,
		product:       product,
		kubeClient:    kubeClient,
		apiReader:     apiReader,
		clientset:     clientset,
		serverVersion: serverVersion,
		versionLess:   VersionLessThan121(serverVersion),
		now:           time.Now().Unix(),
		nodes:         map[string]*TopologyNode{},
		live:          map[string]*unstructured.Unstructured{},
		expected:      map[string]*expectedResource{},
		serviceOwned:  map[string]string{},
		ownerParents:  map[string][]string{},
		warnings:      make([]*TopologyWarning, 0),
		edges:         make([]*TopologyEdge, 0),
	}, nil
}

func (b *topologyBuilder) build(log *zap.SugaredLogger) error {
	if err := b.collectExpected(log); err != nil {
		b.addWarning("partial_failure", err.Error(), nil)
	}
	if err := b.collectLive(log); err != nil {
		return err
	}
	b.buildRelations()
	b.propagateOwnerServiceNames()
	if b.args.ServiceName != "" {
		b.filterToServiceSubgraph(b.args.ServiceName)
	}
	b.decorateAllNodes()
	return nil
}

func (b *topologyBuilder) refreshSingleNode(nodeID string, log *zap.SugaredLogger) (*TopologyNode, error) {
	kindLower, groupHint, namespace, name, ok := parseTopologyNodeID(nodeID)
	if !ok {
		return nil, e.ErrInvalidParam.AddDesc(fmt.Sprintf("invalid nodeId: %s", nodeID))
	}
	if namespace == "" {
		namespace = b.product.Namespace
	}

	gvk, supported := kindLowerToGVK(kindLower, b.serverVersion)
	if !supported && groupHint == "" {
		return b.refreshSingleNodeFallback(nodeID, log)
	}
	if !supported {
		// Non-core CRD node: locate exact version from product service resources if possible.
		if foundGVK, svcName, found := b.findResourceInProduct(kindLower, groupHint, name); found {
			gvk = foundGVK
			if b.args.ServiceName == "" && svcName != "" {
				b.args.ServiceName = svcName
			}
		} else {
			return b.refreshSingleNodeFallback(nodeID, log)
		}
	}

	// Always read fresh from API reader on single-node refresh when available.
	if b.apiReader != nil {
		if _, alreadyWrapped := b.kubeClient.(*readerBackedKubeClient); !alreadyWrapped {
			b.kubeClient = &readerBackedKubeClient{Client: b.kubeClient, reader: b.apiReader}
		}
	}

	liveObj, err := b.getLiveByGVK(gvk, namespace, name)
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, err
	}

	// Resolve owning service cheaply (labels -> in-memory svc.Resources) before rendering expected YAML.
	if b.args.ServiceName == "" {
		if liveObj != nil {
			b.args.ServiceName = b.resolveLiveServiceNameHint(liveObj)
		}
		if b.args.ServiceName == "" {
			if _, svcName, found := b.findResourceInProduct(kindLower, gvk.Group, name); found {
				b.args.ServiceName = svcName
			}
		}
	}
	if err := b.collectExpected(log); err != nil {
		b.addWarning("partial_failure", err.Error(), nil)
	}

	if liveObj != nil {
		b.addLiveUnstructured(liveObj, gvk.Kind, gvk.Group, gvk.Version)
		// Fetch owner ancestor chain so derived nodes (ReplicaSet/Pod/Job) inherit upstream sync_status.
		b.collectOwnerAncestors(liveObj)
	} else {
		key := resourceKey(gvk.Group, gvk.Version, gvk.Kind, namespace, name)
		expected := b.expected[key]
		if expected == nil {
			return nil, e.ErrNotFound.AddDesc(fmt.Sprintf("node %s not found", nodeID))
		}
		b.nodes[nodeID] = &TopologyNode{
			ID:          nodeID,
			ServiceName: expected.ServiceName,
			Kind:        gvk.Kind,
			Group:       gvk.Group,
			Version:     gvk.Version,
			Namespace:   namespace,
			Name:        name,
			ParentIDs:   []string{},
			ChildIDs:    []string{},
			Actions:     []string{},
			Reason:      "ResourceMissing",
			Message:     "期望资源在集群中不存在",
		}
	}

	b.buildOwnerRelations()
	b.propagateOwnerServiceNames()
	// If owner chain revealed the serviceName and we hadn't rendered its expected YAML yet, load it.
	if node := b.nodes[nodeID]; node != nil && node.ServiceName != "" && b.args.ServiceName == "" {
		b.args.ServiceName = node.ServiceName
		_ = b.collectExpected(log)
	}
	b.decorateAllNodes()

	node, exists := b.nodes[nodeID]
	if !exists {
		return nil, e.ErrNotFound.AddDesc(fmt.Sprintf("node %s not found", nodeID))
	}
	return node, nil
}

func (b *topologyBuilder) findResourceInProduct(kindLower, groupHint, name string) (schema.GroupVersionKind, string, bool) {
	if b.product == nil {
		return schema.GroupVersionKind{}, "", false
	}
	for _, svc := range b.product.GetSvcList() {
		for _, res := range svc.Resources {
			if res == nil {
				continue
			}
			if strings.ToLower(res.Kind) == kindLower && res.Name == name {
				validGVK := kube.GetValidGVK(res.GroupVersionKind, b.serverVersion)
				if groupHint == "" || strings.EqualFold(validGVK.Group, groupHint) {
					return validGVK, svc.ServiceName, true
				}
			}
		}
	}
	return schema.GroupVersionKind{}, "", false
}

func (b *topologyBuilder) refreshSingleNodeFallback(nodeID string, log *zap.SugaredLogger) (*TopologyNode, error) {
	if err := b.build(log); err != nil {
		return nil, err
	}
	node, exists := b.nodes[nodeID]
	if !exists {
		return nil, e.ErrNotFound.AddDesc(fmt.Sprintf("node %s not found", nodeID))
	}
	return node, nil
}

func (b *topologyBuilder) resolveNodeForDiff(nodeID string, log *zap.SugaredLogger) (*TopologyNode, *expectedResource, *unstructured.Unstructured, error) {
	node, err := b.refreshSingleNode(nodeID, log)
	if err != nil {
		return nil, nil, nil, err
	}
	key := resourceKey(node.Group, node.Version, node.Kind, node.Namespace, node.Name)
	return node, b.expected[key], b.live[key], nil
}

func (b *topologyBuilder) collectOwnerAncestors(child *unstructured.Unstructured) {
	current := child
	visited := sets.NewString(topologyNodeIDForGVK(current.GroupVersionKind(), current.GetNamespace(), current.GetName()))
	for depth := 0; depth < 4; depth++ {
		refs := current.GetOwnerReferences()
		if len(refs) == 0 {
			return
		}
		var next *unstructured.Unstructured
		for _, ref := range refs {
			group, ver := parseAPIVersion(ref.APIVersion)
			refGVK := kube.GetValidGVK(schema.GroupVersionKind{Group: group, Version: ver, Kind: ref.Kind}, b.serverVersion)
			if coreGVK, ok := kindLowerToGVK(strings.ToLower(ref.Kind), b.serverVersion); ok {
				refGVK = coreGVK
			}
			parentID := topologyNodeIDForGVK(refGVK, current.GetNamespace(), ref.Name)
			if visited.Has(parentID) {
				continue
			}
			visited.Insert(parentID)
			parentObj, err := b.getLiveByGVK(refGVK, current.GetNamespace(), ref.Name)
			if err != nil || parentObj == nil {
				continue
			}
			b.addLiveUnstructured(parentObj, refGVK.Kind, refGVK.Group, refGVK.Version)
			if next == nil {
				next = parentObj
			}
		}
		if next == nil {
			return
		}
		current = next
	}
}

func (b *topologyBuilder) getLiveByGVK(gvk schema.GroupVersionKind, namespace, name string) (*unstructured.Unstructured, error) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(gvk)
	if err := b.kubeClient.Get(context.TODO(), client.ObjectKey{Namespace: namespace, Name: name}, obj); err != nil {
		return nil, err
	}
	if obj.GetNamespace() == "" {
		obj.SetNamespace(namespace)
	}
	return obj, nil
}

func (b *topologyBuilder) collectExpected(log *zap.SugaredLogger) error {
	var helmClient *helmtool.HelmClient
	for _, svc := range b.product.GetSvcList() {
		if b.args.ServiceName != "" && b.args.ServiceName != svc.ServiceName {
			continue
		}
		if commonutil.ServiceIsDraft(svc.ServiceName, b.product.ServiceDeployStrategy) {
			continue
		}

		var rendered string
		var err error
		switch svc.Type {
		case setting.K8SDeployType:
			rendered, err = kube.RenderEnvService(b.product, svc.GetServiceRender(), svc)
			if err != nil {
				log.Errorf("failed to render topology expected yaml for %s/%s/%s: %v", b.product.ProductName, b.product.EnvName, svc.ServiceName, err)
				b.addWarning("partial_failure", fmt.Sprintf("服务 %s 期望 YAML 渲染失败", svc.ServiceName), nil)
				continue
			}
		case setting.HelmDeployType, setting.HelmChartDeployType:
			if helmClient == nil {
				helmClient, err = helmtool.NewClientFromNamespace(b.product.ClusterID, b.product.Namespace)
				if err != nil {
					log.Errorf("failed to create helm client for %s/%s: %v", b.product.ProductName, b.product.EnvName, err)
					b.addWarning("partial_failure", fmt.Sprintf("服务 %s Helm 客户端初始化失败", svc.ServiceName), nil)
					continue
				}
			}
			releaseName, relErr := b.resolveHelmReleaseName(svc)
			if relErr != nil || releaseName == "" {
				b.addWarning("partial_failure", fmt.Sprintf("服务 %s 无法解析 Helm Release 名称", svc.ServiceName), nil)
				continue
			}
			release, relErr := helmClient.GetRelease(releaseName)
			if relErr != nil {
				if errors.Is(relErr, driver.ErrReleaseNotFound) {
					b.addWarning("partial_failure", fmt.Sprintf("服务 %s 对应的 Helm Release %s 尚未部署", svc.ServiceName, releaseName), nil)
				} else {
					log.Errorf("failed to get helm release %s for %s/%s/%s: %v", releaseName, b.product.ProductName, b.product.EnvName, svc.ServiceName, relErr)
					b.addWarning("partial_failure", fmt.Sprintf("服务 %s Helm Release 查询失败", svc.ServiceName), nil)
				}
				continue
			}
			rendered = release.Manifest
		default:
			continue
		}

		resources, resourceMap, err := kube.ManifestToUnstructured(rendered)
		if err != nil {
			log.Errorf("failed to split topology expected yaml for %s/%s/%s: %v", b.product.ProductName, b.product.EnvName, svc.ServiceName, err)
			b.addWarning("partial_failure", fmt.Sprintf("服务 %s 期望 YAML 解析失败", svc.ServiceName), nil)
		}
		for _, obj := range resources {
			rawKey := obj.GroupVersionKind().String() + "/" + obj.GetName()
			manifest := ""
			if res, ok := resourceMap[rawKey]; ok && res != nil {
				manifest = strings.TrimSpace(res.Manifest) + "\n"
			}
			if obj.GetNamespace() == "" {
				obj.SetNamespace(b.product.Namespace)
			}
			validGVK := kube.GetValidGVK(obj.GroupVersionKind(), b.serverVersion)
			obj.SetGroupVersionKind(validGVK)
			if manifest == "" {
				manifest, _ = objectToYAML(obj)
			}
			key := objectKey(obj)
			b.expected[key] = &expectedResource{ServiceName: svc.ServiceName, Manifest: manifest, Object: obj}
			b.serviceOwned[key] = svc.ServiceName
		}
		for _, res := range svc.Resources {
			if res == nil {
				continue
			}
			validGVK := kube.GetValidGVK(res.GroupVersionKind, b.serverVersion)
			key := resourceKey(validGVK.Group, validGVK.Version, validGVK.Kind, b.product.Namespace, res.Name)
			b.serviceOwned[key] = svc.ServiceName
		}
	}
	return nil
}

func (b *topologyBuilder) resolveHelmReleaseName(svc *commonmodels.ProductService) (string, error) {
	if svc.ReleaseName != "" {
		return svc.ReleaseName, nil
	}
	if svc.Render != nil && svc.Render.ReleaseName != "" {
		return svc.Render.ReleaseName, nil
	}
	tmplSvc, err := repository.QueryTemplateService(&commonrepo.ServiceFindOption{
		ServiceName: svc.ServiceName,
		ProductName: svc.ProductName,
		Revision:    svc.Revision,
		Type:        svc.Type,
	}, b.product.Production)
	if err != nil {
		return "", err
	}
	return util.GeneReleaseName(tmplSvc.GetReleaseNaming(), b.product.ProductName, b.product.Namespace, b.product.EnvName, svc.ServiceName), nil
}

func (b *topologyBuilder) collectLive(log *zap.SugaredLogger) error {
	ns := b.product.Namespace
	selector := labels.Everything()

	if services, err := getter.ListServices(ns, selector, b.kubeClient); err != nil {
		b.addWarning("partial_failure", fmt.Sprintf("Service 查询失败: %v", err), nil)
	} else {
		for _, item := range services {
			b.addLiveObject(item, setting.Service, "", "v1", item.Name, item.Namespace, item.Labels)
		}
	}

	if deployments, err := getter.ListDeployments(ns, selector, b.kubeClient); err != nil {
		b.addWarning("partial_failure", fmt.Sprintf("Deployment 查询失败: %v", err), nil)
	} else {
		for _, item := range deployments {
			b.addLiveObject(item, setting.Deployment, "apps", "v1", item.Name, item.Namespace, item.Labels)
		}
	}

	if replicaSets, err := getter.ListReplicaSets(ns, selector, b.kubeClient); err != nil {
		b.addWarning("partial_failure", fmt.Sprintf("ReplicaSet 查询失败: %v", err), nil)
	} else {
		for _, item := range replicaSets {
			b.addLiveObject(item, "ReplicaSet", "apps", "v1", item.Name, item.Namespace, item.Labels)
		}
	}

	if statefulSets, err := getter.ListStatefulSets(ns, selector, b.kubeClient); err != nil {
		b.addWarning("partial_failure", fmt.Sprintf("StatefulSet 查询失败: %v", err), nil)
	} else {
		for _, item := range statefulSets {
			b.addLiveObject(item, setting.StatefulSet, "apps", "v1", item.Name, item.Namespace, item.Labels)
		}
	}

	if daemonSets, err := getter.ListDaemonSets(ns, selector, b.kubeClient); err != nil {
		b.addWarning("partial_failure", fmt.Sprintf("DaemonSet 查询失败: %v", err), nil)
	} else {
		for _, item := range daemonSets {
			b.addLiveObject(item, setting.DaemonSet, "apps", "v1", item.Name, item.Namespace, item.Labels)
		}
	}

	if jobs, err := getter.ListJobs(ns, selector, b.kubeClient); err != nil {
		b.addWarning("partial_failure", fmt.Sprintf("Job 查询失败: %v", err), nil)
	} else {
		for _, item := range jobs {
			b.addLiveObject(item, setting.Job, "batch", "v1", item.Name, item.Namespace, item.Labels)
		}
	}

	if cronJobs, cronJobBetas, err := getter.ListCronJobs(ns, selector, b.kubeClient, b.versionLess); err != nil {
		b.addWarning("partial_failure", fmt.Sprintf("CronJob 查询失败: %v", err), nil)
	} else {
		for _, item := range cronJobs {
			b.addLiveObject(item, setting.CronJob, "batch", "v1", item.Name, item.Namespace, item.Labels)
		}
		for _, item := range cronJobBetas {
			b.addLiveObject(item, setting.CronJob, "batch", "v1beta1", item.Name, item.Namespace, item.Labels)
		}
	}

	if pods, err := getter.ListPods(ns, selector, b.kubeClient); err != nil {
		b.addWarning("partial_failure", fmt.Sprintf("Pod 查询失败: %v", err), nil)
	} else {
		for _, item := range pods {
			b.addLiveObject(item, setting.Pod, "", "v1", item.Name, item.Namespace, item.Labels)
		}
	}

	if ingresses, err := getter.ListIngresses(ns, b.kubeClient, kubeclient.VersionLessThan122(b.serverVersion)); err != nil {
		b.addWarning("partial_failure", fmt.Sprintf("Ingress 查询失败: %v", err), nil)
	} else {
		for i := range ingresses.Items {
			item := ingresses.Items[i]
			group, ver := parseAPIVersion(item.GetAPIVersion())
			if ver == "" {
				group, ver = "networking.k8s.io", "v1"
			}
			b.addLiveUnstructured(&item, setting.Ingress, group, ver)
		}
	}

	if configMaps, err := getter.ListConfigMaps(ns, selector, b.kubeClient); err != nil {
		b.addWarning("partial_failure", fmt.Sprintf("ConfigMap 查询失败: %v", err), nil)
	} else {
		for _, item := range configMaps {
			b.addLiveObject(item, setting.ConfigMap, "", "v1", item.Name, item.Namespace, item.Labels)
		}
	}

	if secrets, err := getter.ListSecrets(ns, selector, b.kubeClient); err != nil {
		b.addWarning("partial_failure", fmt.Sprintf("Secret 查询失败: %v", err), nil)
	} else {
		for _, item := range secrets {
			b.addLiveObject(item, setting.Secret, "", "v1", item.Name, item.Namespace, item.Labels)
		}
	}

	pvcs := &corev1.PersistentVolumeClaimList{}
	if err := b.kubeClient.List(context.TODO(), pvcs, &client.ListOptions{Namespace: ns, LabelSelector: selector}); err != nil {
		b.addWarning("partial_failure", fmt.Sprintf("PersistentVolumeClaim 查询失败: %v", err), nil)
	} else {
		for i := range pvcs.Items {
			item := &pvcs.Items[i]
			b.addLiveObject(item, setting.PersistentVolumeClaim, "", "v1", item.Name, item.Namespace, item.Labels)
		}
	}

	for key, expected := range b.expected {
		if b.live[key] != nil {
			continue
		}
		gvk := expected.Object.GroupVersionKind()
		id := topologyNodeIDForGVK(gvk, expected.Object.GetNamespace(), expected.Object.GetName())
		// If a live node with the same ID already exists under another API version, avoid overwriting it.
		if existing, exists := b.nodes[id]; exists && b.live[resourceKey(existing.Group, existing.Version, existing.Kind, existing.Namespace, existing.Name)] != nil {
			continue
		}
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(gvk)
		err := b.kubeClient.Get(context.TODO(), client.ObjectKeyFromObject(expected.Object), obj)
		if err == nil {
			objGVK := obj.GroupVersionKind()
			b.addLiveUnstructured(obj, objGVK.Kind, objGVK.Group, objGVK.Version)
			continue
		}
		reason, message := "ResourceMissing", "期望资源在集群中不存在"
		if !apierrors.IsNotFound(err) {
			reason, message = "ResourceQueryFailed", "资源查询失败，暂时无法确认是否存在"
			b.addWarning("partial_failure", fmt.Sprintf("%s/%s 查询失败: %v", expected.Object.GetKind(), expected.Object.GetName(), err), []string{id})
		}
		b.nodes[id] = &TopologyNode{
			ID: id, ServiceName: expected.ServiceName,
			Kind: gvk.Kind, Group: gvk.Group, Version: gvk.Version,
			Namespace: expected.Object.GetNamespace(), Name: expected.Object.GetName(),
			ParentIDs: []string{}, ChildIDs: []string{}, Actions: []string{},
			Reason: reason, Message: message,
		}
	}

	return nil
}

func (b *topologyBuilder) addLiveObject(obj interface{}, kind, group, ver, name, namespace string, objectLabels map[string]string) {
	content, err := runtime.DefaultUnstructuredConverter.ToUnstructured(obj)
	if err != nil {
		return
	}
	u := &unstructured.Unstructured{Object: content}
	u.SetKind(kind)
	u.SetAPIVersion(apiVersion(group, ver))
	u.SetName(name)
	u.SetNamespace(namespace)
	if len(objectLabels) > 0 {
		u.SetLabels(objectLabels)
	}
	b.addLiveUnstructured(u, kind, group, ver)
}

func (b *topologyBuilder) addLiveUnstructured(u *unstructured.Unstructured, kind, group, ver string) {
	if u.GetNamespace() == "" {
		u.SetNamespace(b.product.Namespace)
	}
	gvk := schema.GroupVersionKind{Group: group, Version: ver, Kind: kind}
	id := topologyNodeIDForGVK(gvk, u.GetNamespace(), u.GetName())
	key := resourceKey(group, ver, kind, u.GetNamespace(), u.GetName())
	b.live[key] = u.DeepCopy()
	serviceName := b.resolveServiceName(u)
	if existing, exists := b.nodes[id]; exists {
		if existing.ServiceName == "" && serviceName != "" {
			existing.ServiceName = serviceName
		}
		return
	}
	b.nodes[id] = &TopologyNode{
		ID:          id,
		ServiceName: serviceName,
		Kind:        kind,
		Group:       group,
		Version:     ver,
		Namespace:   u.GetNamespace(),
		Name:        u.GetName(),
		ParentIDs:   []string{},
		ChildIDs:    []string{},
		Actions:     []string{},
	}
}

func (b *topologyBuilder) buildRelations() {
	b.buildOwnerRelations()
	b.buildServiceEdges()
	b.buildIngressEdges()
	b.buildMountedResourceEdges()
}

func (b *topologyBuilder) buildOwnerRelations() {
	for _, node := range b.nodes {
		u := b.live[resourceKey(node.Group, node.Version, node.Kind, node.Namespace, node.Name)]
		if u == nil {
			continue
		}
		for _, ref := range u.GetOwnerReferences() {
			group, ver := parseAPIVersion(ref.APIVersion)
			parent := topologyNodeIDForGVK(schema.GroupVersionKind{Group: group, Version: ver, Kind: ref.Kind}, node.Namespace, ref.Name)
			if _, ok := b.nodes[parent]; ok {
				b.addEdge(parent, node.ID, "owns")
				if !util.InStringArray(parent, b.ownerParents[node.ID]) {
					b.ownerParents[node.ID] = append(b.ownerParents[node.ID], parent)
				}
			}
		}
	}
}

func (b *topologyBuilder) buildServiceEdges() {
	pods := b.nodesByKind(setting.Pod)
	workloads := append(append(b.nodesByKind(setting.Deployment), b.nodesByKind(setting.StatefulSet)...), b.nodesByKind(setting.DaemonSet)...)

	for _, svcNode := range b.nodesByKind(setting.Service) {
		u := b.nodeObject(svcNode)
		if u == nil {
			continue
		}
		selectorMap, _, _ := unstructured.NestedStringMap(u.Object, "spec", "selector")
		if len(selectorMap) == 0 {
			continue
		}
		selector := labels.SelectorFromSet(selectorMap)
		matchedPod := false
		for _, podNode := range pods {
			pod := b.live[resourceKey(podNode.Group, podNode.Version, podNode.Kind, podNode.Namespace, podNode.Name)]
			if pod == nil {
				continue
			}
			if selector.Matches(labels.Set(pod.GetLabels())) {
				b.addEdge(svcNode.ID, podNode.ID, "exposes")
				matchedPod = true
			}
		}
		if matchedPod {
			continue
		}
		// Fallback to matching workload pod template labels when no live pods exist (e.g. scaled to 0 or ReplicaFailure).
		for _, wlNode := range workloads {
			wl := b.nodeObject(wlNode)
			if wl == nil {
				continue
			}
			tmplLabels, _, _ := unstructured.NestedStringMap(wl.Object, "spec", "template", "metadata", "labels")
			if len(tmplLabels) > 0 && selector.Matches(labels.Set(tmplLabels)) {
				b.addEdge(svcNode.ID, wlNode.ID, "exposes")
			}
		}
	}
}

func (b *topologyBuilder) buildIngressEdges() {
	for _, ingressNode := range b.nodesByKind(setting.Ingress) {
		u := b.nodeObject(ingressNode)
		if u == nil {
			continue
		}
		serviceNames := extractIngressBackendServices(u)
		for _, svcName := range serviceNames.List() {
			svcID := topologyNodeID(setting.Service, ingressNode.Namespace, svcName)
			if _, ok := b.nodes[svcID]; ok {
				b.addEdge(ingressNode.ID, svcID, "routes_to")
			}
		}
	}
}

func (b *topologyBuilder) buildMountedResourceEdges() {
	// Attach ConfigMap/Secret/PVC to the referencing Workload (avoiding M*N Pod fan-out and 0-replica disconnects).
	workloadKinds := []string{setting.Deployment, setting.StatefulSet, setting.DaemonSet, setting.Job, setting.CronJob}
	for _, kind := range workloadKinds {
		for _, wlNode := range b.nodesByKind(kind) {
			u := b.nodeObject(wlNode)
			if u == nil {
				continue
			}
			podSpec := extractWorkloadPodSpec(u)
			for _, ref := range extractPodSpecResourceRefs(podSpec).List() {
				b.addMountEdge(wlNode.ID, wlNode.Namespace, ref)
			}
			if kind == setting.StatefulSet {
				for _, pvcName := range b.extractStatefulSetPVCs(wlNode, u) {
					b.addMountEdge(wlNode.ID, wlNode.Namespace, setting.PersistentVolumeClaim+"/"+pvcName)
				}
			}
		}
	}
	// Standalone Pods (no owning workload) keep direct mount edges.
	for _, podNode := range b.nodesByKind(setting.Pod) {
		if len(b.ownerParents[podNode.ID]) > 0 {
			continue
		}
		pod := b.nodeObject(podNode)
		if pod == nil {
			continue
		}
		podSpec, _, _ := unstructured.NestedMap(pod.Object, "spec")
		for _, ref := range extractPodSpecResourceRefs(podSpec).List() {
			b.addMountEdge(podNode.ID, podNode.Namespace, ref)
		}
	}
}

func (b *topologyBuilder) addMountEdge(workloadID, namespace, ref string) {
	parts := strings.SplitN(ref, "/", 2)
	if len(parts) != 2 {
		return
	}
	targetID := topologyNodeID(parts[0], namespace, parts[1])
	if _, ok := b.nodes[targetID]; ok {
		b.addEdge(workloadID, targetID, "mounts")
	}
}

func (b *topologyBuilder) extractStatefulSetPVCs(stsNode *TopologyNode, sts *unstructured.Unstructured) []string {
	vcts, _, _ := unstructured.NestedSlice(sts.Object, "spec", "volumeClaimTemplates")
	if len(vcts) == 0 {
		return nil
	}
	prefixes := make([]string, 0, len(vcts))
	for _, item := range vcts {
		vct, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if name, _, _ := unstructured.NestedString(vct, "metadata", "name"); name != "" {
			prefixes = append(prefixes, name+"-"+stsNode.Name+"-")
		}
	}
	if len(prefixes) == 0 {
		return nil
	}
	matched := sets.NewString()
	for _, pvcNode := range b.nodesByKind(setting.PersistentVolumeClaim) {
		if pvcNode.Namespace != stsNode.Namespace {
			continue
		}
		for _, prefix := range prefixes {
			if strings.HasPrefix(pvcNode.Name, prefix) {
				matched.Insert(pvcNode.Name)
				break
			}
		}
	}
	return matched.List()
}

func (b *topologyBuilder) propagateOwnerServiceNames() {
	// Propagate service_name down ownerReferences chains (e.g. Deployment -> ReplicaSet -> Pod, CronJob -> Job -> Pod).
	for pass := 0; pass < 4; pass++ {
		changed := false
		for id, parents := range b.ownerParents {
			node := b.nodes[id]
			if node == nil || node.ServiceName != "" {
				continue
			}
			for _, parentID := range parents {
				if parent := b.nodes[parentID]; parent != nil && parent.ServiceName != "" {
					node.ServiceName = parent.ServiceName
					changed = true
					break
				}
			}
		}
		if !changed {
			break
		}
	}
}

func (b *topologyBuilder) canIncludeInServiceSubgraph(nodeID, serviceName string) bool {
	node := b.nodes[nodeID]
	if node == nil {
		return false
	}
	// Never leak resources explicitly owned by another Zadig service (e.g. shared selector Service / shared Ingress).
	return node.ServiceName == "" || node.ServiceName == serviceName
}

func (b *topologyBuilder) filterToServiceSubgraph(serviceName string) {
	kept := sets.NewString()
	for id, node := range b.nodes {
		if node.ServiceName == serviceName {
			kept.Insert(id)
		}
	}
	// Expand along owns (descendants) and direct service relations (mounts, routes_to, exposes) without crossing into other services.
	expanded := true
	for expanded {
		expanded = false
		for _, edge := range b.edges {
			switch edge.Relation {
			case "owns":
				if kept.Has(edge.From) && !kept.Has(edge.To) && b.canIncludeInServiceSubgraph(edge.To, serviceName) {
					kept.Insert(edge.To)
					expanded = true
				}
			case "mounts":
				if kept.Has(edge.From) && !kept.Has(edge.To) && b.canIncludeInServiceSubgraph(edge.To, serviceName) {
					kept.Insert(edge.To)
					expanded = true
				}
			case "routes_to":
				if kept.Has(edge.To) && !kept.Has(edge.From) && b.canIncludeInServiceSubgraph(edge.From, serviceName) {
					kept.Insert(edge.From)
					expanded = true
				}
				if kept.Has(edge.From) && !kept.Has(edge.To) && b.canIncludeInServiceSubgraph(edge.To, serviceName) {
					kept.Insert(edge.To)
					expanded = true
				}
			case "exposes":
				if kept.Has(edge.From) && !kept.Has(edge.To) && b.canIncludeInServiceSubgraph(edge.To, serviceName) {
					kept.Insert(edge.To)
					expanded = true
				}
				if kept.Has(edge.To) && !kept.Has(edge.From) && b.canIncludeInServiceSubgraph(edge.From, serviceName) {
					kept.Insert(edge.From)
					expanded = true
				}
			}
		}
	}

	for id := range b.nodes {
		if !kept.Has(id) {
			delete(b.nodes, id)
		}
	}
	filteredEdges := make([]*TopologyEdge, 0, len(b.edges))
	for _, edge := range b.edges {
		if kept.Has(edge.From) && kept.Has(edge.To) {
			filteredEdges = append(filteredEdges, edge)
		}
	}
	b.edges = filteredEdges

	for _, node := range b.nodes {
		node.ParentIDs = filterStringSlice(node.ParentIDs, kept)
		node.ChildIDs = filterStringSlice(node.ChildIDs, kept)
	}
}

func (b *topologyBuilder) decorateAllNodes() {
	// Pass 1: compute direct sync status and health for each node.
	for _, node := range b.nodes {
		b.computeDirectNodeStatus(node)
	}
	// Pass 2: inherit sync_status from upstream owning workloads (Deployment -> RS -> Pod, CronJob -> Job -> Pod, etc.).
	for pass := 0; pass < 4; pass++ {
		changed := false
		for id, parents := range b.ownerParents {
			node := b.nodes[id]
			if node == nil || node.SyncStatus != TopologySyncStatusUnknown {
				continue
			}
			for _, parentID := range parents {
				if parent := b.nodes[parentID]; parent != nil && parent.SyncStatus != TopologySyncStatusUnknown {
					node.SyncStatus = parent.SyncStatus
					changed = true
					break
				}
			}
		}
		if !changed {
			break
		}
	}
	// Pass 3: finalize display_status, actions, and deterministic ordering.
	for _, node := range b.nodes {
		node.DisplayStatus = displayStatus(node.SyncStatus, node.HealthStatus)
		node.Actions = b.nodeActions(node)
		sort.Strings(node.ParentIDs)
		sort.Strings(node.ChildIDs)
		sort.Strings(node.Actions)
	}
}

func (b *topologyBuilder) computeDirectNodeStatus(node *TopologyNode) {
	u := b.live[resourceKey(node.Group, node.Version, node.Kind, node.Namespace, node.Name)]
	if u == nil {
		node.SyncStatus = TopologySyncStatusUnknown
		node.HealthStatus = TopologyHealthStatusUnknown
		if node.Reason == "ResourceMissing" {
			node.SyncStatus = TopologySyncStatusOutOfSync
			node.HealthStatus = TopologyHealthStatusDegraded
			if environmentIsSyncing(b.product.Status) {
				node.SyncStatus = TopologySyncStatusSyncing
				node.HealthStatus = TopologyHealthStatusProgressing
			}
		}
		return
	}
	if node.ServiceName == "" {
		node.ServiceName = b.resolveServiceName(u)
	}
	node.SyncStatus = b.calculateSyncStatus(node, u)
	health := calculateHealthStatus(u)
	node.HealthStatus = health.Status
	node.Ready = health.Ready
	node.Reason = health.Reason
	node.Message = health.Message
	if node.Kind == setting.Pod && node.HealthStatus == TopologyHealthStatusProgressing {
		b.enrichUnreadyPodFromEvents(node, u)
	}
}

func (b *topologyBuilder) enrichUnreadyPodFromEvents(node *TopologyNode, pod *unstructured.Unstructured) {
	if b.apiReader == nil || pod == nil {
		return
	}
	selector := fields.Set{"involvedObject.name": node.Name, "involvedObject.kind": setting.Pod}.AsSelector()
	events, err := getter.ListEvents(node.Namespace, selector, b.apiReader)
	if err != nil || len(events) == 0 {
		return
	}
	var latestWarning *corev1.Event
	var latestTime time.Time
	for _, evt := range events {
		if evt == nil || evt.Type != corev1.EventTypeWarning {
			continue
		}
		ts := eventTimestamp(evt)
		if latestWarning == nil || ts.After(latestTime) {
			latestWarning = evt
			latestTime = ts
		}
	}
	if latestWarning == nil {
		return
	}
	if isDegradedEventReason(latestWarning.Reason) {
		node.HealthStatus = TopologyHealthStatusDegraded
		node.Reason = latestWarning.Reason
		node.Message = latestWarning.Message
	}
}

func eventTimestamp(evt *corev1.Event) time.Time {
	if !evt.LastTimestamp.IsZero() {
		return evt.LastTimestamp.Time
	}
	if !evt.EventTime.IsZero() {
		return evt.EventTime.Time
	}
	return evt.CreationTimestamp.Time
}

func isDegradedEventReason(reason string) bool {
	switch reason {
	case "Unhealthy", "BackOff", "Failed", "FailedScheduling", "FailedMount", "FailedAttachVolume", "FailedCreatePodSandBox":
		return true
	default:
		return false
	}
}

func (b *topologyBuilder) calculateSyncStatus(node *TopologyNode, live *unstructured.Unstructured) string {
	if environmentIsSyncing(b.product.Status) {
		return TopologySyncStatusSyncing
	}
	expected := b.expected[resourceKey(node.Group, node.Version, node.Kind, node.Namespace, node.Name)]
	if expected == nil {
		return TopologySyncStatusUnknown
	}
	if normalizedEqual(expected.Object, live) {
		return TopologySyncStatusSynced
	}
	return TopologySyncStatusOutOfSync
}

func (b *topologyBuilder) nodeActions(node *TopologyNode) []string {
	actions := sets.NewString(TopologyActionRefreshNode)
	key := resourceKey(node.Group, node.Version, node.Kind, node.Namespace, node.Name)
	if b.live[key] != nil {
		actions.Insert(TopologyActionViewEvents)
		if isYAMLViewSupportedKind(node.Kind) {
			actions.Insert(TopologyActionViewYAML)
		}
	}
	if node.Kind == setting.Pod && b.live[key] != nil {
		actions.Insert(TopologyActionViewLogs, TopologyActionRestartPod)
	}
	if node.ServiceName != "" && node.Kind != setting.Pod && node.Kind != "ReplicaSet" {
		actions.Insert(TopologyActionSyncNode)
		if b.expected[key] != nil && (b.live[key] != nil || node.Reason == "ResourceMissing") {
			actions.Insert(TopologyActionViewDiff)
		}
	}
	return actions.List()
}

func (b *topologyBuilder) response() *TopologyResponse {
	nodes := make([]*TopologyNode, 0, len(b.nodes))
	for _, node := range b.nodes {
		nodes = append(nodes, node)
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].ID < nodes[j].ID })
	sort.Slice(b.edges, func(i, j int) bool {
		if b.edges[i].From == b.edges[j].From {
			if b.edges[i].To == b.edges[j].To {
				return b.edges[i].Relation < b.edges[j].Relation
			}
			return b.edges[i].To < b.edges[j].To
		}
		return b.edges[i].From < b.edges[j].From
	})

	envSync := b.aggregateCoreSync(nodes)
	envHealth := aggregateHealth(nodes)
	reason, message := summarizeReason(nodes)

	return &TopologyResponse{
		Env: &TopologyEnvSummary{
			ProjectName:     b.product.ProductName,
			EnvName:         b.product.EnvName,
			Production:      b.product.Production,
			Namespace:       b.product.Namespace,
			SyncStatus:      envSync,
			HealthStatus:    envHealth,
			DisplayStatus:   displayStatus(envSync, envHealth),
			Reason:          reason,
			Message:         message,
			LastSyncTime:    b.product.UpdateTime,
			LastSyncStatus:  topologyLastSyncStatus(b.product, b.args.ServiceName),
			LastRefreshTime: b.now,
		},
		Summary:  summarizeTopology(nodes),
		Nodes:    nodes,
		Warnings: b.warnings,
		Edges:    b.edges,
	}
}

func (b *topologyBuilder) aggregateCoreSync(nodes []*TopologyNode) string {
	coreNodes := make([]*TopologyNode, 0, len(nodes))
	for _, node := range nodes {
		key := resourceKey(node.Group, node.Version, node.Kind, node.Namespace, node.Name)
		if b.expected[key] != nil {
			coreNodes = append(coreNodes, node)
		}
	}
	if len(coreNodes) > 0 {
		return aggregateSync(coreNodes)
	}
	return aggregateSync(nodes)
}

func (b *topologyBuilder) nodeObject(node *TopologyNode) *unstructured.Unstructured {
	key := resourceKey(node.Group, node.Version, node.Kind, node.Namespace, node.Name)
	if u := b.live[key]; u != nil {
		return u
	}
	if exp := b.expected[key]; exp != nil {
		return exp.Object
	}
	return nil
}

func (b *topologyBuilder) addEdge(from, to, relation string) {
	if from == "" || to == "" || from == to {
		return
	}
	for _, edge := range b.edges {
		if edge.From == from && edge.To == to && edge.Relation == relation {
			return
		}
	}
	b.edges = append(b.edges, &TopologyEdge{From: from, To: to, Relation: relation})
	if node := b.nodes[from]; node != nil && !util.InStringArray(to, node.ChildIDs) {
		node.ChildIDs = append(node.ChildIDs, to)
	}
	if node := b.nodes[to]; node != nil && !util.InStringArray(from, node.ParentIDs) {
		node.ParentIDs = append(node.ParentIDs, from)
	}
}

func (b *topologyBuilder) addWarning(t, message string, affected []string) {
	b.warnings = append(b.warnings, &TopologyWarning{Type: t, Message: message, AffectedNodes: affected})
}

func (b *topologyBuilder) nodesByKind(kind string) []*TopologyNode {
	ret := make([]*TopologyNode, 0)
	for _, node := range b.nodes {
		if node.Kind == kind {
			ret = append(ret, node)
		}
	}
	return ret
}

func (b *topologyBuilder) resolveLiveServiceNameHint(u *unstructured.Unstructured) string {
	if svc := u.GetLabels()[setting.ServiceLabel]; svc != "" && b.product.GetServiceMap()[svc] != nil {
		return svc
	}
	if svc := u.GetLabels()["app.kubernetes.io/name"]; svc != "" && b.product.GetServiceMap()[svc] != nil {
		return svc
	}
	return ""
}

func (b *topologyBuilder) resolveServiceName(u *unstructured.Unstructured) string {
	key := objectKey(u)
	if svc := b.serviceOwned[key]; svc != "" {
		return svc
	}
	if svc := u.GetLabels()[setting.ServiceLabel]; svc != "" {
		return svc
	}
	if svc := u.GetLabels()["app.kubernetes.io/name"]; b.product.GetServiceMap()[svc] != nil {
		return svc
	}
	// If this resource has ownerReferences, let propagateOwnerServiceNames inherit from its owner first.
	if len(u.GetOwnerReferences()) > 0 {
		return ""
	}
	if strings.Contains(u.GetName(), "-") {
		svcNames := make([]string, 0, len(b.product.GetServiceMap()))
		for svcName := range b.product.GetServiceMap() {
			svcNames = append(svcNames, svcName)
		}
		// Match longest service name first for deterministic attribution (e.g. "order-worker" before "order").
		sort.Slice(svcNames, func(i, j int) bool {
			if len(svcNames[i]) != len(svcNames[j]) {
				return len(svcNames[i]) > len(svcNames[j])
			}
			return svcNames[i] < svcNames[j]
		})
		for _, svcName := range svcNames {
			if strings.HasPrefix(u.GetName(), svcName+"-") {
				return svcName
			}
		}
	}
	return ""
}

func topologySyncLockKey(projectName, envName string) string {
	return fmt.Sprintf("topology_sync_lock:%s:%s", projectName, envName)
}

func cloneDeployStrategy(src map[string]setting.ServiceDeployStrategy) map[string]setting.ServiceDeployStrategy {
	ret := make(map[string]setting.ServiceDeployStrategy, len(src))
	for k, v := range src {
		ret[k] = v
	}
	return ret
}

func environmentIsBusy(status string) bool {
	return status == setting.ProductStatusCreating ||
		status == setting.ProductStatusUpdating ||
		status == setting.ProductStatusDeleting
}

func environmentIsSyncing(status string) bool {
	return status == setting.ProductStatusCreating || status == setting.ProductStatusUpdating
}

func topologyLastSyncStatus(product *commonmodels.Product, serviceName string) string {
	if product == nil {
		return "unknown"
	}
	switch product.Status {
	case setting.ProductStatusCreating, setting.ProductStatusUpdating:
		return "running"
	case setting.ProductStatusFailed:
		return "failed"
	case setting.ProductStatusSuccess:
		total, failed := 0, 0
		for _, svc := range product.GetSvcList() {
			if serviceName != "" && svc.ServiceName != serviceName {
				continue
			}
			total++
			if svc.Error != "" {
				failed++
			}
		}
		if failed > 0 && failed == total {
			return "failed"
		}
		if failed > 0 {
			return "partial"
		}
		return "success"
	default:
		return "unknown"
	}
}

func isSupportedTopologyServiceType(svcType, projectType string) bool {
	if projectType == setting.HelmDeployType {
		return svcType == setting.HelmDeployType || svcType == setting.HelmChartDeployType
	}
	return svcType == setting.K8SDeployType
}

func resolveSyncServices(product *commonmodels.Product, projectType string, requested []string) ([]string, error) {
	svcMap := product.GetServiceMap()
	if len(requested) == 0 {
		all := sets.NewString()
		for _, svc := range product.GetSvcList() {
			if isSupportedTopologyServiceType(svc.Type, projectType) && commonutil.ServiceIsDeployed(svc.ServiceName, product.ServiceDeployStrategy) {
				all.Insert(svc.ServiceName)
			}
		}
		return all.List(), nil
	}

	ret := sets.NewString()
	for _, name := range requested {
		svc, ok := svcMap[name]
		if !ok {
			return nil, e.ErrNotFound.AddDesc(fmt.Sprintf("service %s not found in environment", name))
		}
		if !isSupportedTopologyServiceType(svc.Type, projectType) {
			return nil, e.ErrInvalidParam.AddDesc(fmt.Sprintf("service %s type %s is not supported for topology sync", name, svc.Type))
		}
		if !commonutil.ServiceIsDeployed(name, product.ServiceDeployStrategy) {
			return nil, e.ErrInvalidParam.AddDesc(fmt.Sprintf("service %s is not deployed by Zadig and cannot be synced", name))
		}
		ret.Insert(name)
	}
	return ret.List(), nil
}

func summarizeTopology(nodes []*TopologyNode) *TopologySummary {
	s := &TopologySummary{TotalNodes: len(nodes)}
	for _, node := range nodes {
		switch node.SyncStatus {
		case TopologySyncStatusSynced:
			s.Synced++
		case TopologySyncStatusSyncing:
			s.Syncing++
		case TopologySyncStatusOutOfSync:
			s.OutOfSync++
		default:
			s.Unknown++
		}
		switch node.HealthStatus {
		case TopologyHealthStatusHealthy:
			s.Healthy++
		case TopologyHealthStatusProgressing:
			s.Progressing++
		case TopologyHealthStatusDegraded:
			s.Degraded++
		}
		if node.Kind == setting.Pod && util.InStringArray(TopologyActionRestartPod, node.Actions) {
			s.RestartablePods++
		}
	}
	return s
}

func aggregateSync(nodes []*TopologyNode) string {
	if len(nodes) == 0 {
		return TopologySyncStatusUnknown
	}
	allSynced := true
	hasUnknown := false
	for _, node := range nodes {
		switch node.SyncStatus {
		case TopologySyncStatusSyncing:
			return TopologySyncStatusSyncing
		case TopologySyncStatusOutOfSync:
			allSynced = false
		case TopologySyncStatusUnknown:
			allSynced = false
			hasUnknown = true
		case TopologySyncStatusSynced:
		default:
			allSynced = false
			hasUnknown = true
		}
	}
	if !allSynced {
		for _, node := range nodes {
			if node.SyncStatus == TopologySyncStatusOutOfSync {
				return TopologySyncStatusOutOfSync
			}
		}
		if hasUnknown {
			return TopologySyncStatusUnknown
		}
	}
	return TopologySyncStatusSynced
}

func aggregateHealth(nodes []*TopologyNode) string {
	if len(nodes) == 0 {
		return TopologyHealthStatusUnknown
	}
	allHealthy := true
	hasUnknown := false
	for _, node := range nodes {
		switch node.HealthStatus {
		case TopologyHealthStatusDegraded:
			return TopologyHealthStatusDegraded
		case TopologyHealthStatusProgressing:
			allHealthy = false
		case TopologyHealthStatusUnknown:
			allHealthy = false
			hasUnknown = true
		case TopologyHealthStatusHealthy:
		default:
			allHealthy = false
			hasUnknown = true
		}
	}
	if !allHealthy {
		for _, node := range nodes {
			if node.HealthStatus == TopologyHealthStatusProgressing {
				return TopologyHealthStatusProgressing
			}
		}
		if hasUnknown {
			return TopologyHealthStatusUnknown
		}
	}
	return TopologyHealthStatusHealthy
}

func summarizeReason(nodes []*TopologyNode) (string, string) {
	degraded, outOfSync, progressing := 0, 0, 0
	reason := ""
	for _, node := range nodes {
		if node.HealthStatus == TopologyHealthStatusDegraded {
			degraded++
			if reason == "" && node.Reason != "" {
				reason = node.Reason
			}
		}
		if node.HealthStatus == TopologyHealthStatusProgressing {
			progressing++
		}
		if node.SyncStatus == TopologySyncStatusOutOfSync {
			outOfSync++
		}
	}
	if reason == "" && progressing > 0 {
		for _, node := range nodes {
			if node.HealthStatus == TopologyHealthStatusProgressing && node.Reason != "" {
				reason = node.Reason
				break
			}
		}
	}
	parts := make([]string, 0)
	if degraded > 0 {
		parts = append(parts, fmt.Sprintf("%d 个节点异常", degraded))
	}
	if outOfSync > 0 {
		parts = append(parts, fmt.Sprintf("%d 个节点配置偏离期望", outOfSync))
	}
	if degraded == 0 && progressing > 0 {
		parts = append(parts, fmt.Sprintf("%d 个节点启动或滚动中", progressing))
	}
	return reason, strings.Join(parts, "，")
}

func displayStatus(syncStatus, healthStatus string) string {
	switch {
	case syncStatus == TopologySyncStatusSynced && healthStatus == TopologyHealthStatusHealthy:
		return "配置已同步，运行正常"
	case syncStatus == TopologySyncStatusSynced && healthStatus == TopologyHealthStatusProgressing:
		return "配置已同步，资源启动中"
	case syncStatus == TopologySyncStatusSynced && healthStatus == TopologyHealthStatusDegraded:
		return "配置已同步，但运行异常"
	case syncStatus == TopologySyncStatusSynced:
		return "配置已同步，运行状态未知"
	case syncStatus == TopologySyncStatusOutOfSync && healthStatus == TopologyHealthStatusHealthy:
		return "配置存在差异，但当前运行正常"
	case syncStatus == TopologySyncStatusOutOfSync && healthStatus == TopologyHealthStatusProgressing:
		return "配置存在差异，资源滚动中"
	case syncStatus == TopologySyncStatusOutOfSync && healthStatus == TopologyHealthStatusDegraded:
		return "配置存在差异，且运行异常"
	case syncStatus == TopologySyncStatusOutOfSync:
		return "配置存在差异"
	case syncStatus == TopologySyncStatusSyncing && healthStatus == TopologyHealthStatusHealthy:
		return "正在同步配置，但当前运行正常"
	case syncStatus == TopologySyncStatusSyncing && healthStatus == TopologyHealthStatusDegraded:
		return "正在同步配置，且部分资源运行异常"
	case syncStatus == TopologySyncStatusSyncing:
		return "正在同步配置，资源正在启动"
	case healthStatus == TopologyHealthStatusHealthy:
		return "运行正常"
	case healthStatus == TopologyHealthStatusProgressing:
		return "资源启动中"
	case healthStatus == TopologyHealthStatusDegraded:
		return "运行异常"
	default:
		return "状态暂时无法判断"
	}
}

func calculateHealthStatus(u *unstructured.Unstructured) topologyHealth {
	switch u.GetKind() {
	case setting.Pod:
		return calculatePodHealth(u)
	case setting.Deployment:
		return calculateDeploymentHealth(u)
	case "ReplicaSet":
		return calculateReplicaSetHealth(u)
	case setting.StatefulSet:
		return calculateStatefulSetHealth(u)
	case setting.DaemonSet:
		return calculateDaemonSetHealth(u)
	case setting.Job:
		return calculateJobHealth(u)
	case setting.PersistentVolumeClaim:
		return calculatePVCHealth(u)
	case setting.CronJob, setting.Service, setting.Ingress, setting.ConfigMap, setting.Secret:
		return topologyHealth{Status: TopologyHealthStatusHealthy}
	default:
		return topologyHealth{Status: TopologyHealthStatusUnknown}
	}
}

func calculatePodHealth(u *unstructured.Unstructured) topologyHealth {
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")
	statuses, _, _ := unstructured.NestedSlice(u.Object, "status", "containerStatuses")
	ready := 0
	for _, item := range statuses {
		status, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if v, _, _ := unstructured.NestedBool(status, "ready"); v {
			ready++
		}
	}
	readyText := fmt.Sprintf("%d/%d", ready, len(statuses))

	if phase == string(corev1.PodSucceeded) {
		return topologyHealth{Status: TopologyHealthStatusHealthy, Ready: readyText, Reason: "Completed"}
	}

	// Check initContainerStatuses first for container startup failures.
	initStatuses, _, _ := unstructured.NestedSlice(u.Object, "status", "initContainerStatuses")
	if h, degraded := inspectContainerStatuses(initStatuses, readyText, "Init:"); degraded {
		return h
	}
	if h, degraded := inspectContainerStatuses(statuses, readyText, ""); degraded {
		return h
	}

	if phase == string(corev1.PodFailed) || phase == string(corev1.PodUnknown) {
		reason, _, _ := unstructured.NestedString(u.Object, "status", "reason")
		message, _, _ := unstructured.NestedString(u.Object, "status", "message")
		if reason == "" {
			reason = phase
		}
		return topologyHealth{Status: TopologyHealthStatusDegraded, Ready: readyText, Reason: reason, Message: message}
	}

	// Check Pod conditions for scheduling or long-running readiness probe failures.
	conditions, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	var notReadyReason, notReadyMessage, notReadySince string
	for _, item := range conditions {
		cond, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		cType, _, _ := unstructured.NestedString(cond, "type")
		cStatus, _, _ := unstructured.NestedString(cond, "status")
		cReason, _, _ := unstructured.NestedString(cond, "reason")
		cMessage, _, _ := unstructured.NestedString(cond, "message")
		cTransition, _, _ := unstructured.NestedString(cond, "lastTransitionTime")
		if cType == string(corev1.PodScheduled) && cStatus == string(corev1.ConditionFalse) && cReason == "Unschedulable" {
			return topologyHealth{Status: TopologyHealthStatusDegraded, Ready: readyText, Reason: cReason, Message: cMessage}
		}
		if cType == string(corev1.PodReady) && cStatus == string(corev1.ConditionFalse) {
			notReadyReason, notReadyMessage, notReadySince = cReason, cMessage, cTransition
		}
	}

	if len(statuses) > 0 && ready == len(statuses) && phase == string(corev1.PodRunning) {
		return topologyHealth{Status: TopologyHealthStatusHealthy, Ready: readyText}
	}
	// If a Running Pod stays NotReady past the grace window, treat as degraded (e.g. persistent readiness probe failure).
	if phase == string(corev1.PodRunning) && notReadySince != "" {
		if ts, err := time.Parse(time.RFC3339, notReadySince); err == nil && time.Since(ts) > podNotReadyDegradedGraceDuration {
			reason := notReadyReason
			if reason == "" {
				reason = "Unhealthy"
			}
			return topologyHealth{Status: TopologyHealthStatusDegraded, Ready: readyText, Reason: reason, Message: notReadyMessage}
		}
	}
	reason := "Progressing"
	if notReadyReason != "" {
		reason = notReadyReason
	}
	return topologyHealth{Status: TopologyHealthStatusProgressing, Ready: readyText, Reason: reason, Message: notReadyMessage}
}

func inspectContainerStatuses(statuses []interface{}, readyText, reasonPrefix string) (topologyHealth, bool) {
	for _, item := range statuses {
		status, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if waiting, _, _ := unstructured.NestedMap(status, "state", "waiting"); waiting != nil {
			reason, _, _ := unstructured.NestedString(waiting, "reason")
			message, _, _ := unstructured.NestedString(waiting, "message")
			if isDegradedReason(reason) {
				return topologyHealth{
					Status:  TopologyHealthStatusDegraded,
					Ready:   readyText,
					Reason:  reasonPrefix + reason,
					Message: message,
				}, true
			}
		}
		if terminated, _, _ := unstructured.NestedMap(status, "state", "terminated"); terminated != nil {
			reason, _, _ := unstructured.NestedString(terminated, "reason")
			message, _, _ := unstructured.NestedString(terminated, "message")
			exitCode, _, _ := unstructured.NestedInt64(terminated, "exitCode")
			if exitCode != 0 {
				if reason == "" {
					reason = "Error"
				}
				return topologyHealth{
					Status:  TopologyHealthStatusDegraded,
					Ready:   readyText,
					Reason:  reasonPrefix + reason,
					Message: message,
				}, true
			}
		}
	}
	return topologyHealth{}, false
}

func calculateDeploymentHealth(u *unstructured.Unstructured) topologyHealth {
	desired, found, _ := unstructured.NestedInt64(u.Object, "spec", "replicas")
	if !found {
		desired = 1
	}
	ready, _, _ := unstructured.NestedInt64(u.Object, "status", "readyReplicas")
	available, _, _ := unstructured.NestedInt64(u.Object, "status", "availableReplicas")
	updated, _, _ := unstructured.NestedInt64(u.Object, "status", "updatedReplicas")
	observedGen, _, _ := unstructured.NestedInt64(u.Object, "status", "observedGeneration")
	gen := u.GetGeneration()
	readyText := fmt.Sprintf("%d/%d", ready, desired)

	conditions, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	progressReason, progressMessage := "", ""
	for _, item := range conditions {
		cond, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		cType, _, _ := unstructured.NestedString(cond, "type")
		status, _, _ := unstructured.NestedString(cond, "status")
		reason, _, _ := unstructured.NestedString(cond, "reason")
		message, _, _ := unstructured.NestedString(cond, "message")
		if (cType == "ReplicaFailure" && status == string(corev1.ConditionTrue)) ||
			(cType == "Progressing" && status == string(corev1.ConditionFalse)) ||
			(isDegradedReason(reason) && status == string(corev1.ConditionTrue)) {
			return topologyHealth{Status: TopologyHealthStatusDegraded, Ready: readyText, Reason: reason, Message: message}
		}
		if cType == "Progressing" {
			progressReason, progressMessage = reason, message
		}
	}

	if desired == 0 {
		if ready == 0 {
			return topologyHealth{Status: TopologyHealthStatusHealthy, Ready: readyText}
		}
		return topologyHealth{Status: TopologyHealthStatusProgressing, Ready: readyText, Reason: "ScalingDown", Message: progressMessage}
	}
	if (gen > 0 && observedGen < gen) || updated < desired || ready < desired || available < desired {
		if progressReason == "" {
			progressReason = "Progressing"
		}
		return topologyHealth{Status: TopologyHealthStatusProgressing, Ready: readyText, Reason: progressReason, Message: progressMessage}
	}
	return topologyHealth{Status: TopologyHealthStatusHealthy, Ready: readyText}
}

func calculateReplicaSetHealth(u *unstructured.Unstructured) topologyHealth {
	desired, found, _ := unstructured.NestedInt64(u.Object, "spec", "replicas")
	if !found {
		desired = 1
	}
	ready, _, _ := unstructured.NestedInt64(u.Object, "status", "readyReplicas")
	available, _, _ := unstructured.NestedInt64(u.Object, "status", "availableReplicas")
	readyText := fmt.Sprintf("%d/%d", ready, desired)

	conditions, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, item := range conditions {
		cond, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		cType, _, _ := unstructured.NestedString(cond, "type")
		status, _, _ := unstructured.NestedString(cond, "status")
		reason, _, _ := unstructured.NestedString(cond, "reason")
		message, _, _ := unstructured.NestedString(cond, "message")
		if (cType == "ReplicaFailure" || isDegradedReason(reason)) && status == string(corev1.ConditionTrue) {
			return topologyHealth{Status: TopologyHealthStatusDegraded, Ready: readyText, Reason: reason, Message: message}
		}
	}

	if desired == 0 {
		if ready == 0 {
			return topologyHealth{Status: TopologyHealthStatusHealthy, Ready: readyText}
		}
		return topologyHealth{Status: TopologyHealthStatusProgressing, Ready: readyText, Reason: "ScalingDown"}
	}
	if ready >= desired && available >= desired {
		return topologyHealth{Status: TopologyHealthStatusHealthy, Ready: readyText}
	}
	return topologyHealth{Status: TopologyHealthStatusProgressing, Ready: readyText, Reason: "Progressing"}
}

func calculateStatefulSetHealth(u *unstructured.Unstructured) topologyHealth {
	desired, found, _ := unstructured.NestedInt64(u.Object, "spec", "replicas")
	if !found {
		desired = 1
	}
	ready, _, _ := unstructured.NestedInt64(u.Object, "status", "readyReplicas")
	updated, _, _ := unstructured.NestedInt64(u.Object, "status", "updatedReplicas")
	observedGen, _, _ := unstructured.NestedInt64(u.Object, "status", "observedGeneration")
	curRev, _, _ := unstructured.NestedString(u.Object, "status", "currentRevision")
	updRev, _, _ := unstructured.NestedString(u.Object, "status", "updateRevision")
	gen := u.GetGeneration()
	readyText := fmt.Sprintf("%d/%d", ready, desired)

	if desired == 0 {
		if ready == 0 {
			return topologyHealth{Status: TopologyHealthStatusHealthy, Ready: readyText}
		}
		return topologyHealth{Status: TopologyHealthStatusProgressing, Ready: readyText, Reason: "ScalingDown"}
	}
	if (gen > 0 && observedGen < gen) || ready < desired || (curRev != "" && updRev != "" && curRev != updRev) || updated < desired {
		return topologyHealth{Status: TopologyHealthStatusProgressing, Ready: readyText, Reason: "Progressing"}
	}
	return topologyHealth{Status: TopologyHealthStatusHealthy, Ready: readyText}
}

func calculateDaemonSetHealth(u *unstructured.Unstructured) topologyHealth {
	desired, _, _ := unstructured.NestedInt64(u.Object, "status", "desiredNumberScheduled")
	ready, _, _ := unstructured.NestedInt64(u.Object, "status", "numberReady")
	available, _, _ := unstructured.NestedInt64(u.Object, "status", "numberAvailable")
	updated, _, _ := unstructured.NestedInt64(u.Object, "status", "updatedNumberScheduled")
	observedGen, _, _ := unstructured.NestedInt64(u.Object, "status", "observedGeneration")
	gen := u.GetGeneration()
	readyText := fmt.Sprintf("%d/%d", ready, desired)

	if desired == 0 {
		return topologyHealth{Status: TopologyHealthStatusHealthy, Ready: readyText}
	}
	if (gen > 0 && observedGen < gen) || updated < desired || ready < desired || available < desired {
		return topologyHealth{Status: TopologyHealthStatusProgressing, Ready: readyText, Reason: "Progressing"}
	}
	return topologyHealth{Status: TopologyHealthStatusHealthy, Ready: readyText}
}

func calculateJobHealth(u *unstructured.Unstructured) topologyHealth {
	failed, _, _ := unstructured.NestedInt64(u.Object, "status", "failed")
	succeeded, _, _ := unstructured.NestedInt64(u.Object, "status", "succeeded")
	active, _, _ := unstructured.NestedInt64(u.Object, "status", "active")
	completions, found, _ := unstructured.NestedInt64(u.Object, "spec", "completions")
	if !found || completions <= 0 {
		completions = 1
	}
	readyText := fmt.Sprintf("%d/%d", succeeded, completions)

	conditions, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
	for _, item := range conditions {
		cond, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		cType, _, _ := unstructured.NestedString(cond, "type")
		status, _, _ := unstructured.NestedString(cond, "status")
		reason, _, _ := unstructured.NestedString(cond, "reason")
		message, _, _ := unstructured.NestedString(cond, "message")
		if cType == "Complete" && status == string(corev1.ConditionTrue) {
			return topologyHealth{Status: TopologyHealthStatusHealthy, Ready: readyText}
		}
		if cType == "Failed" && status == string(corev1.ConditionTrue) {
			if reason == "" {
				reason = "Failed"
			}
			return topologyHealth{Status: TopologyHealthStatusDegraded, Ready: readyText, Reason: reason, Message: message}
		}
	}

	if succeeded >= completions {
		return topologyHealth{Status: TopologyHealthStatusHealthy, Ready: readyText}
	}
	if failed > 0 && active == 0 {
		return topologyHealth{Status: TopologyHealthStatusDegraded, Ready: readyText, Reason: "Failed"}
	}
	return topologyHealth{Status: TopologyHealthStatusProgressing, Ready: readyText, Reason: "Progressing"}
}

func calculatePVCHealth(u *unstructured.Unstructured) topologyHealth {
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")
	switch phase {
	case string(corev1.ClaimBound), "":
		return topologyHealth{Status: TopologyHealthStatusHealthy}
	case string(corev1.ClaimLost):
		return topologyHealth{Status: TopologyHealthStatusDegraded, Reason: "Lost", Message: "PersistentVolumeClaim 已丢失底层卷"}
	case string(corev1.ClaimPending):
		return topologyHealth{Status: TopologyHealthStatusProgressing, Reason: "Pending", Message: "等待绑定 PersistentVolume"}
	default:
		return topologyHealth{Status: TopologyHealthStatusUnknown, Reason: phase}
	}
}

func isDegradedReason(reason string) bool {
	switch reason {
	case "CrashLoopBackOff", "ImagePullBackOff", "ErrImagePull", "ErrImageNeverPull",
		"InvalidImageName", "ImageInspectError", "CreateContainerConfigError",
		"CreateContainerError", "RunContainerError", "OOMKilled",
		"Failed", "Unhealthy", "ProgressDeadlineExceeded", "ReplicaFailure":
		return true
	default:
		return false
	}
}

func isYAMLViewSupportedKind(kind string) bool {
	switch strings.ToLower(kind) {
	case "deployment", "statefulset", "daemonset", "job", "cronjob", "pod",
		"configmap", "secret", "persistentvolumeclaim", "service", "ingress":
		return true
	default:
		return false
	}
}

func normalizedEqual(expected, live *unstructured.Unstructured) bool {
	if expected == nil || live == nil {
		return false
	}
	left := normalizeObject(expected)
	right := normalizeObject(live)
	if hasExtraLiveKeys(left, right) {
		return false
	}
	desired, err := json.Marshal(left.Object)
	if err != nil {
		return false
	}
	current, err := json.Marshal(right.Object)
	if err != nil {
		return false
	}
	// Apply only the declared fields so API defaults and injected fields do not create drift.
	obj, err := scheme.Scheme.New(expected.GroupVersionKind())
	var merged []byte
	if runtime.IsNotRegisteredError(err) {
		merged, err = jsonpatch.MergePatch(current, desired)
	} else if err == nil {
		merged, err = strategicpatch.StrategicMergePatch(current, desired, obj)
	}
	return err == nil && jsonpatch.Equal(current, merged)
}

// hasExtraLiveKeys detects manual cluster-side additions in maps/lists that StrategicMergePatch would otherwise keep.
func hasExtraLiveKeys(expected, live *unstructured.Unstructured) bool {
	switch expected.GetKind() {
	case setting.ConfigMap:
		if mapHasExtraKeys(expected.Object, live.Object, "data") || mapHasExtraKeys(expected.Object, live.Object, "binaryData") {
			return true
		}
	case setting.Secret:
		if mapHasExtraKeys(expected.Object, live.Object, "data") {
			return true
		}
	case setting.Service:
		if servicePortsHaveExtraItems(expected.Object, live.Object) {
			return true
		}
	case setting.Ingress:
		expRules, _, _ := unstructured.NestedSlice(expected.Object, "spec", "rules")
		liveRules, _, _ := unstructured.NestedSlice(live.Object, "spec", "rules")
		if len(expRules) > 0 && len(liveRules) > len(expRules) {
			return true
		}
	case setting.Deployment, setting.StatefulSet, setting.DaemonSet, setting.Job, setting.CronJob:
		expSpec := extractWorkloadPodSpec(expected)
		liveSpec := extractWorkloadPodSpec(live)
		if podSpecHasExtraItems(expSpec, liveSpec) {
			return true
		}
	}
	return false
}

func servicePortsHaveExtraItems(expected, live map[string]interface{}) bool {
	expPorts, _, _ := unstructured.NestedSlice(expected, "spec", "ports")
	livePorts, _, _ := unstructured.NestedSlice(live, "spec", "ports")
	if len(livePorts) == 0 {
		return false
	}
	if len(expPorts) == 0 || len(livePorts) > len(expPorts) {
		return true
	}
	expKeys := sets.NewString()
	for _, item := range expPorts {
		if m, ok := item.(map[string]interface{}); ok {
			expKeys.Insert(servicePortKey(m))
		}
	}
	for _, item := range livePorts {
		if m, ok := item.(map[string]interface{}); ok {
			if !expKeys.Has(servicePortKey(m)) {
				return true
			}
		}
	}
	return false
}

func servicePortKey(m map[string]interface{}) string {
	proto, _ := m["protocol"].(string)
	if proto == "" {
		proto = "TCP"
	}
	return fmt.Sprintf("%v/%s", m["port"], proto)
}

func mapHasExtraKeys(expected, live map[string]interface{}, field string) bool {
	expMap, expFound, _ := unstructured.NestedMap(expected, field)
	liveMap, liveFound, _ := unstructured.NestedMap(live, field)
	if !liveFound || len(liveMap) == 0 {
		return false
	}
	if !expFound {
		return true
	}
	for k := range liveMap {
		if _, ok := expMap[k]; !ok {
			return true
		}
	}
	return false
}

func podSpecHasExtraItems(expSpec, liveSpec map[string]interface{}) bool {
	if expSpec == nil || liveSpec == nil {
		return false
	}
	if namedSliceHasExtraItems(expSpec, liveSpec, "volumes", "name") {
		return true
	}
	for _, listKey := range []string{"containers", "initContainers"} {
		if containerListHasDrift(expSpec, liveSpec, listKey) {
			return true
		}
	}
	return false
}

func containerListHasDrift(expSpec, liveSpec map[string]interface{}, listKey string) bool {
	expContainers, _, _ := unstructured.NestedSlice(expSpec, listKey)
	liveContainers, _, _ := unstructured.NestedSlice(liveSpec, listKey)
	if len(liveContainers) == 0 {
		return false
	}
	if len(expContainers) == 0 {
		return true
	}
	expByName := map[string]map[string]interface{}{}
	for _, item := range expContainers {
		c, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if name, _ := c["name"].(string); name != "" {
			expByName[name] = c
		}
	}
	if len(liveContainers) != len(expByName) {
		return true
	}
	for _, item := range liveContainers {
		lc, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		name, _ := lc["name"].(string)
		ec, exists := expByName[name]
		if !exists {
			return true
		}
		if namedSliceHasExtraItems(ec, lc, "env", "name") ||
			namedSliceHasExtraItems(ec, lc, "volumeMounts", "mountPath") ||
			containerPortsHaveExtraItems(ec, lc) {
			return true
		}
	}
	return false
}

func containerPortsHaveExtraItems(expContainer, liveContainer map[string]interface{}) bool {
	expPorts, _, _ := unstructured.NestedSlice(expContainer, "ports")
	livePorts, _, _ := unstructured.NestedSlice(liveContainer, "ports")
	if len(livePorts) == 0 {
		return false
	}
	expKeys := sets.NewString()
	for _, item := range expPorts {
		if m, ok := item.(map[string]interface{}); ok {
			proto, _ := m["protocol"].(string)
			if proto == "" {
				proto = "TCP"
			}
			expKeys.Insert(fmt.Sprintf("%v/%s", m["containerPort"], proto))
		}
	}
	for _, item := range livePorts {
		if m, ok := item.(map[string]interface{}); ok {
			proto, _ := m["protocol"].(string)
			if proto == "" {
				proto = "TCP"
			}
			if !expKeys.Has(fmt.Sprintf("%v/%s", m["containerPort"], proto)) {
				return true
			}
		}
	}
	return false
}

func namedSliceHasExtraItems(expObj, liveObj map[string]interface{}, field, keyField string) bool {
	expSlice, _, _ := unstructured.NestedSlice(expObj, field)
	liveSlice, _, _ := unstructured.NestedSlice(liveObj, field)
	if len(liveSlice) == 0 {
		return false
	}
	expKeys := sets.NewString()
	for _, item := range expSlice {
		if m, ok := item.(map[string]interface{}); ok {
			if k, _ := m[keyField].(string); k != "" {
				expKeys.Insert(k)
			}
		}
	}
	for _, item := range liveSlice {
		if m, ok := item.(map[string]interface{}); ok {
			if k, _ := m[keyField].(string); k != "" && !expKeys.Has(k) {
				return true
			}
		}
	}
	return false
}

var topologyServerAnnotations = []string{
	"kubectl.kubernetes.io/last-applied-configuration",
	"deployment.kubernetes.io/revision",
	"deprecated.daemonset.template.generation",
	"pv.kubernetes.io/bind-completed",
	"pv.kubernetes.io/bound-by-controller",
	"volume.beta.kubernetes.io/storage-provisioner",
	"volume.kubernetes.io/storage-provisioner",
}

func normalizeObject(obj *unstructured.Unstructured) *unstructured.Unstructured {
	ret := normalizeObjectForDiff(obj)
	canonicalizeResourceQuantities(ret.Object)
	return ret
}

func normalizeObjectForDiff(obj *unstructured.Unstructured) *unstructured.Unstructured {
	ret := obj.DeepCopy()
	unstructured.RemoveNestedField(ret.Object, "status")
	unstructured.RemoveNestedField(ret.Object, "metadata", "resourceVersion")
	unstructured.RemoveNestedField(ret.Object, "metadata", "uid")
	unstructured.RemoveNestedField(ret.Object, "metadata", "managedFields")
	unstructured.RemoveNestedField(ret.Object, "metadata", "generation")
	unstructured.RemoveNestedField(ret.Object, "metadata", "creationTimestamp")
	unstructured.RemoveNestedField(ret.Object, "metadata", "selfLink")
	for _, ann := range topologyServerAnnotations {
		unstructured.RemoveNestedField(ret.Object, "metadata", "annotations", ann)
	}
	for _, path := range [][]string{
		{"metadata"},
		{"spec", "template", "metadata"},
		{"spec", "jobTemplate", "metadata"},
		{"spec", "jobTemplate", "spec", "template", "metadata"},
	} {
		for _, label := range []string{setting.ProductLabel, setting.ServiceLabel, setting.EnvNameLabel} {
			unstructured.RemoveNestedField(ret.Object, append(append([]string{}, path...), "labels", label)...)
		}
		unstructured.RemoveNestedField(ret.Object, append(append([]string{}, path...), "annotations", setting.UpdatedByLabel)...)
		unstructured.RemoveNestedField(ret.Object, append(append([]string{}, path...), "creationTimestamp")...)
		cleanupEmptyNestedMap(ret.Object, append(append([]string{}, path...), "labels")...)
		cleanupEmptyNestedMap(ret.Object, append(append([]string{}, path...), "annotations")...)
	}
	if ret.GetKind() == setting.Secret {
		foldSecretStringData(ret.Object)
	}
	removeTopologyNullFields(ret.Object)
	return ret
}

// cleanupTopologyDefaultedSpec strips K8s API server defaulted fields from live when not explicitly declared in expected.
func cleanupTopologyDefaultedSpec(live, expected *unstructured.Unstructured) {
	if live == nil {
		return
	}
	var expObj map[string]interface{}
	if expected != nil {
		expObj = expected.Object
	}
	for _, podSpecPath := range [][]string{
		{"spec", "jobTemplate", "spec", "template", "spec"},
		{"spec", "template", "spec"},
	} {
		cleanupPodSpecDefaultsForDiff(live.Object, expObj, podSpecPath...)
	}

	switch live.GetKind() {
	case setting.Deployment:
		deleteDefaultIfUnsetInExpected(live.Object, expObj, int64(10), "spec", "revisionHistoryLimit")
		deleteDefaultIfUnsetInExpected(live.Object, expObj, int64(600), "spec", "progressDeadlineSeconds")
		deleteUnsetNestedFieldInExpected(live.Object, expObj, "spec", "strategy")
	case setting.StatefulSet:
		deleteDefaultIfUnsetInExpected(live.Object, expObj, int64(10), "spec", "revisionHistoryLimit")
		deleteDefaultIfUnsetInExpected(live.Object, expObj, "OrderedReady", "spec", "podManagementPolicy")
		deleteUnsetNestedFieldInExpected(live.Object, expObj, "spec", "updateStrategy")
	case setting.DaemonSet:
		deleteDefaultIfUnsetInExpected(live.Object, expObj, int64(10), "spec", "revisionHistoryLimit")
		deleteUnsetNestedFieldInExpected(live.Object, expObj, "spec", "updateStrategy")
	case setting.Service:
		cleanupServiceDefaultsForDiff(live.Object, expObj)
	case setting.PersistentVolumeClaim:
		deleteDefaultIfUnsetInExpected(live.Object, expObj, "Filesystem", "spec", "volumeMode")
		deleteUnsetNestedFieldInExpected(live.Object, expObj, "spec", "volumeName")
	case setting.Secret:
		deleteDefaultIfUnsetInExpected(live.Object, expObj, "Opaque", "type")
	}
	removeTopologyNullFields(live.Object)
}

func cleanupPodSpecDefaultsForDiff(liveObj, expObj map[string]interface{}, podSpecPath ...string) {
	rawLive, found, _ := unstructured.NestedFieldNoCopy(liveObj, podSpecPath...)
	if !found {
		return
	}
	livePodSpec, ok := rawLive.(map[string]interface{})
	if !ok {
		return
	}
	var expPodSpec map[string]interface{}
	if expObj != nil {
		if rawExp, okExp, _ := unstructured.NestedFieldNoCopy(expObj, podSpecPath...); okExp {
			expPodSpec, _ = rawExp.(map[string]interface{})
		}
	}

	deleteMapDefaultIfUnset(livePodSpec, expPodSpec, "dnsPolicy", "ClusterFirst")
	deleteMapDefaultIfUnset(livePodSpec, expPodSpec, "schedulerName", "default-scheduler")
	deleteMapDefaultIfUnset(livePodSpec, expPodSpec, "restartPolicy", "Always")
	deleteMapDefaultIfUnset(livePodSpec, expPodSpec, "enableServiceLinks", true)
	deleteMapDefaultIfUnset(livePodSpec, expPodSpec, "terminationGracePeriodSeconds", int64(30))
	if expPodSpec == nil || expPodSpec["serviceAccount"] == nil {
		delete(livePodSpec, "serviceAccount")
	}
	if sc, ok := livePodSpec["securityContext"].(map[string]interface{}); ok && len(sc) == 0 && (expPodSpec == nil || expPodSpec["securityContext"] == nil) {
		delete(livePodSpec, "securityContext")
	}

	for _, listKey := range []string{"containers", "initContainers"} {
		liveContainers, ok := livePodSpec[listKey].([]interface{})
		if !ok {
			continue
		}
		expByName := map[string]map[string]interface{}{}
		if expPodSpec != nil {
			if expContainers, ok := expPodSpec[listKey].([]interface{}); ok {
				for _, item := range expContainers {
					if m, ok := item.(map[string]interface{}); ok {
						if name, _ := m["name"].(string); name != "" {
							expByName[name] = m
						}
					}
				}
			}
		}
		for _, item := range liveContainers {
			lc, ok := item.(map[string]interface{})
			if !ok {
				continue
			}
			name, _ := lc["name"].(string)
			ec := expByName[name]
			deleteMapDefaultIfUnset(lc, ec, "terminationMessagePath", "/dev/termination-log")
			deleteMapDefaultIfUnset(lc, ec, "terminationMessagePolicy", "File")
			if ec == nil || ec["imagePullPolicy"] == nil {
				delete(lc, "imagePullPolicy")
			}
			if res, ok := lc["resources"].(map[string]interface{}); ok && len(res) == 0 && (ec == nil || ec["resources"] == nil) {
				delete(lc, "resources")
			}
			if ports, ok := lc["ports"].([]interface{}); ok {
				for _, p := range ports {
					if pm, ok := p.(map[string]interface{}); ok && pm["protocol"] == "TCP" {
						if !containerPortHasExplicitProtocol(ec, pm["containerPort"]) {
							delete(pm, "protocol")
						}
					}
				}
			}
		}
	}
}

func containerPortHasExplicitProtocol(expContainer map[string]interface{}, containerPort interface{}) bool {
	if expContainer == nil {
		return false
	}
	expPorts, ok := expContainer["ports"].([]interface{})
	if !ok {
		return false
	}
	for _, item := range expPorts {
		if pm, ok := item.(map[string]interface{}); ok && fmt.Sprintf("%v", pm["containerPort"]) == fmt.Sprintf("%v", containerPort) {
			return pm["protocol"] != nil
		}
	}
	return false
}

func cleanupServiceDefaultsForDiff(liveObj, expObj map[string]interface{}) {
	rawLive, found, _ := unstructured.NestedFieldNoCopy(liveObj, "spec")
	if !found {
		return
	}
	liveSpec, ok := rawLive.(map[string]interface{})
	if !ok {
		return
	}
	var expSpec map[string]interface{}
	if expObj != nil {
		if rawExp, okExp, _ := unstructured.NestedFieldNoCopy(expObj, "spec"); okExp {
			expSpec, _ = rawExp.(map[string]interface{})
		}
	}
	if clusterIP, ok := liveSpec["clusterIP"].(string); ok && clusterIP != "None" && (expSpec == nil || expSpec["clusterIP"] == nil) {
		delete(liveSpec, "clusterIP")
		delete(liveSpec, "clusterIPs")
	}
	if expSpec == nil || expSpec["ipFamilies"] == nil {
		delete(liveSpec, "ipFamilies")
	}
	if expSpec == nil || expSpec["ipFamilyPolicy"] == nil {
		delete(liveSpec, "ipFamilyPolicy")
	}
	deleteMapDefaultIfUnset(liveSpec, expSpec, "type", "ClusterIP")
	deleteMapDefaultIfUnset(liveSpec, expSpec, "sessionAffinity", "None")
	deleteMapDefaultIfUnset(liveSpec, expSpec, "internalTrafficPolicy", "Cluster")
	if ports, ok := liveSpec["ports"].([]interface{}); ok {
		for _, p := range ports {
			if pm, ok := p.(map[string]interface{}); ok && pm["protocol"] == "TCP" {
				if !servicePortHasExplicitProtocol(expSpec, pm["port"]) {
					delete(pm, "protocol")
				}
			}
		}
	}
}

func servicePortHasExplicitProtocol(expSpec map[string]interface{}, port interface{}) bool {
	if expSpec == nil {
		return false
	}
	expPorts, ok := expSpec["ports"].([]interface{})
	if !ok {
		return false
	}
	for _, item := range expPorts {
		if pm, ok := item.(map[string]interface{}); ok && fmt.Sprintf("%v", pm["port"]) == fmt.Sprintf("%v", port) {
			return pm["protocol"] != nil
		}
	}
	return false
}

func deleteMapDefaultIfUnset(liveMap, expMap map[string]interface{}, key string, defaultVal interface{}) {
	if expMap != nil && expMap[key] != nil {
		return
	}
	if val, ok := liveMap[key]; ok && valuesEqualDefault(val, defaultVal) {
		delete(liveMap, key)
	}
}

func deleteDefaultIfUnsetInExpected(liveObj, expObj map[string]interface{}, defaultVal interface{}, fields ...string) {
	if expObj != nil {
		if _, found, _ := unstructured.NestedFieldNoCopy(expObj, fields...); found {
			return
		}
	}
	if val, found, _ := unstructured.NestedFieldNoCopy(liveObj, fields...); found && valuesEqualDefault(val, defaultVal) {
		unstructured.RemoveNestedField(liveObj, fields...)
	}
}

func deleteUnsetNestedFieldInExpected(liveObj, expObj map[string]interface{}, fields ...string) {
	if expObj != nil {
		if _, found, _ := unstructured.NestedFieldNoCopy(expObj, fields...); found {
			return
		}
	}
	unstructured.RemoveNestedField(liveObj, fields...)
}

func valuesEqualDefault(a, b interface{}) bool {
	switch av := a.(type) {
	case int64:
		if bv, ok := b.(int64); ok {
			return av == bv
		}
	case float64:
		if bv, ok := b.(int64); ok {
			return int64(av) == bv
		}
	case string:
		if bv, ok := b.(string); ok {
			return av == bv
		}
	case bool:
		if bv, ok := b.(bool); ok {
			return av == bv
		}
	}
	return false
}

func cleanupEmptyNestedMap(obj map[string]interface{}, fields ...string) {
	if m, found, _ := unstructured.NestedMap(obj, fields...); found && len(m) == 0 {
		unstructured.RemoveNestedField(obj, fields...)
	}
}

func foldSecretStringData(obj map[string]interface{}) {
	stringData, found, _ := unstructured.NestedStringMap(obj, "stringData")
	if !found || len(stringData) == 0 {
		return
	}
	data, _, _ := unstructured.NestedStringMap(obj, "data")
	if data == nil {
		data = map[string]string{}
	}
	for k, v := range stringData {
		data[k] = base64.StdEncoding.EncodeToString([]byte(v))
	}
	_ = unstructured.SetNestedStringMap(obj, data, "data")
	unstructured.RemoveNestedField(obj, "stringData")
}

func canonicalizeResourceQuantities(obj map[string]interface{}) {
	for _, podSpecPath := range [][]string{
		{"spec", "jobTemplate", "spec", "template", "spec"},
		{"spec", "template", "spec"},
		{"spec"},
	} {
		rawPodSpec, found, _ := unstructured.NestedFieldNoCopy(obj, podSpecPath...)
		if !found {
			continue
		}
		podSpec, ok := rawPodSpec.(map[string]interface{})
		if !ok {
			continue
		}
		for _, listKey := range []string{"containers", "initContainers"} {
			containers, ok := podSpec[listKey].([]interface{})
			if !ok {
				continue
			}
			for _, item := range containers {
				c, ok := item.(map[string]interface{})
				if !ok {
					continue
				}
				resMap, ok := c["resources"].(map[string]interface{})
				if !ok {
					continue
				}
				for _, sub := range []string{"requests", "limits"} {
					if qMap, ok := resMap[sub].(map[string]interface{}); ok {
						for k, v := range qMap {
							if s, ok := v.(string); ok {
								if q, err := resource.ParseQuantity(s); err == nil {
									qMap[k] = canonicalQuantityString(q)
								}
							}
						}
					}
				}
			}
		}
	}
	if storage, found, _ := unstructured.NestedString(obj, "spec", "resources", "requests", "storage"); found {
		if q, err := resource.ParseQuantity(storage); err == nil {
			_ = unstructured.SetNestedField(obj, canonicalQuantityString(q), "spec", "resources", "requests", "storage")
		}
	}
}

func canonicalQuantityString(q resource.Quantity) string {
	return fmt.Sprintf("%dm", q.MilliValue())
}

func removeTopologyNullFields(value interface{}) {
	switch value := value.(type) {
	case map[string]interface{}:
		for key, child := range value {
			if child == nil {
				delete(value, key)
			} else {
				removeTopologyNullFields(child)
			}
		}
	case []interface{}:
		for _, child := range value {
			removeTopologyNullFields(child)
		}
	}
}

func objectToYAML(obj *unstructured.Unstructured) (string, error) {
	b, err := yaml.Marshal(obj.Object)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func extractIngressBackendServices(u *unstructured.Unstructured) sets.String {
	ret := sets.NewString()
	defaultBackend, _, _ := unstructured.NestedMap(u.Object, "spec", "defaultBackend", "service")
	if name, ok := defaultBackend["name"].(string); ok && name != "" {
		ret.Insert(name)
	}
	if name, _, _ := unstructured.NestedString(u.Object, "spec", "backend", "serviceName"); name != "" {
		ret.Insert(name)
	}
	rules, _, _ := unstructured.NestedSlice(u.Object, "spec", "rules")
	for _, ruleItem := range rules {
		rule, ok := ruleItem.(map[string]interface{})
		if !ok {
			continue
		}
		paths, _, _ := unstructured.NestedSlice(rule, "http", "paths")
		for _, pathItem := range paths {
			path, ok := pathItem.(map[string]interface{})
			if !ok {
				continue
			}
			service, _, _ := unstructured.NestedMap(path, "backend", "service")
			if name, ok := service["name"].(string); ok && name != "" {
				ret.Insert(name)
			}
			if name, _, _ := unstructured.NestedString(path, "backend", "serviceName"); name != "" {
				ret.Insert(name)
			}
		}
	}
	return ret
}

func extractWorkloadPodSpec(u *unstructured.Unstructured) map[string]interface{} {
	if u == nil {
		return nil
	}
	if podSpec, found, _ := unstructured.NestedMap(u.Object, "spec", "jobTemplate", "spec", "template", "spec"); found {
		return podSpec
	}
	if podSpec, found, _ := unstructured.NestedMap(u.Object, "spec", "template", "spec"); found {
		return podSpec
	}
	if u.GetKind() == setting.Pod {
		if podSpec, found, _ := unstructured.NestedMap(u.Object, "spec"); found {
			return podSpec
		}
	}
	return nil
}

func extractPodSpecResourceRefs(podSpec map[string]interface{}) sets.String {
	ret := sets.NewString()
	if podSpec == nil {
		return ret
	}
	volumes, _, _ := unstructured.NestedSlice(podSpec, "volumes")
	for _, item := range volumes {
		volume, ok := item.(map[string]interface{})
		if !ok {
			continue
		}
		if cfg, _, _ := unstructured.NestedMap(volume, "configMap"); cfg != nil {
			if name, _ := cfg["name"].(string); name != "" {
				ret.Insert(setting.ConfigMap + "/" + name)
			}
		}
		if secret, _, _ := unstructured.NestedMap(volume, "secret"); secret != nil {
			if name, _ := secret["secretName"].(string); name != "" {
				ret.Insert(setting.Secret + "/" + name)
			}
		}
		if pvc, _, _ := unstructured.NestedMap(volume, "persistentVolumeClaim"); pvc != nil {
			if name, _ := pvc["claimName"].(string); name != "" {
				ret.Insert(setting.PersistentVolumeClaim + "/" + name)
			}
		}
		if sources, _, _ := unstructured.NestedSlice(volume, "projected", "sources"); len(sources) > 0 {
			for _, srcItem := range sources {
				src, ok := srcItem.(map[string]interface{})
				if !ok {
					continue
				}
				if cfg, _, _ := unstructured.NestedMap(src, "configMap"); cfg != nil {
					if name, _ := cfg["name"].(string); name != "" {
						ret.Insert(setting.ConfigMap + "/" + name)
					}
				}
				if secret, _, _ := unstructured.NestedMap(src, "secret"); secret != nil {
					if name, _ := secret["name"].(string); name != "" {
						ret.Insert(setting.Secret + "/" + name)
					}
				}
			}
		}
	}

	for _, listKey := range []string{"containers", "initContainers"} {
		containers, _, _ := unstructured.NestedSlice(podSpec, listKey)
		for _, item := range containers {
			c, ok := item.(map[string]interface{})
			if !ok {
				continue
			}
			envFroms, _, _ := unstructured.NestedSlice(c, "envFrom")
			for _, efItem := range envFroms {
				ef, ok := efItem.(map[string]interface{})
				if !ok {
					continue
				}
				if name, _, _ := unstructured.NestedString(ef, "configMapRef", "name"); name != "" {
					ret.Insert(setting.ConfigMap + "/" + name)
				}
				if name, _, _ := unstructured.NestedString(ef, "secretRef", "name"); name != "" {
					ret.Insert(setting.Secret + "/" + name)
				}
			}
			envs, _, _ := unstructured.NestedSlice(c, "env")
			for _, envItem := range envs {
				envMap, ok := envItem.(map[string]interface{})
				if !ok {
					continue
				}
				if name, _, _ := unstructured.NestedString(envMap, "valueFrom", "configMapKeyRef", "name"); name != "" {
					ret.Insert(setting.ConfigMap + "/" + name)
				}
				if name, _, _ := unstructured.NestedString(envMap, "valueFrom", "secretKeyRef", "name"); name != "" {
					ret.Insert(setting.Secret + "/" + name)
				}
			}
		}
	}
	return ret
}

func isCoreTopologyKind(kindLower string) bool {
	switch kindLower {
	case "service", "deployment", "replicaset", "statefulset", "daemonset",
		"job", "cronjob", "pod", "ingress", "configmap", "secret", "persistentvolumeclaim":
		return true
	default:
		return false
	}
}

func kindLowerToGVK(kindLower string, serverVersion *version.Info) (schema.GroupVersionKind, bool) {
	switch kindLower {
	case "service":
		return schema.GroupVersionKind{Group: "", Version: "v1", Kind: setting.Service}, true
	case "deployment":
		return schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: setting.Deployment}, true
	case "replicaset":
		return schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: "ReplicaSet"}, true
	case "statefulset":
		return schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: setting.StatefulSet}, true
	case "daemonset":
		return schema.GroupVersionKind{Group: "apps", Version: "v1", Kind: setting.DaemonSet}, true
	case "job":
		return schema.GroupVersionKind{Group: "batch", Version: "v1", Kind: setting.Job}, true
	case "cronjob":
		ver := "v1"
		if serverVersion != nil && VersionLessThan121(serverVersion) {
			ver = "v1beta1"
		}
		return schema.GroupVersionKind{Group: "batch", Version: ver, Kind: setting.CronJob}, true
	case "pod":
		return schema.GroupVersionKind{Group: "", Version: "v1", Kind: setting.Pod}, true
	case "ingress":
		if serverVersion != nil && kubeclient.VersionLessThan122(serverVersion) {
			return schema.GroupVersionKind{Group: "extensions", Version: "v1beta1", Kind: setting.Ingress}, true
		}
		return schema.GroupVersionKind{Group: "networking.k8s.io", Version: "v1", Kind: setting.Ingress}, true
	case "configmap":
		return schema.GroupVersionKind{Group: "", Version: "v1", Kind: setting.ConfigMap}, true
	case "secret":
		return schema.GroupVersionKind{Group: "", Version: "v1", Kind: setting.Secret}, true
	case "persistentvolumeclaim":
		return schema.GroupVersionKind{Group: "", Version: "v1", Kind: setting.PersistentVolumeClaim}, true
	default:
		return schema.GroupVersionKind{}, false
	}
}

func parseTopologyNodeID(nodeID string) (kindLower, group, namespace, name string, ok bool) {
	parts := strings.SplitN(nodeID, ":", 3)
	if len(parts) != 3 || parts[0] == "" || parts[2] == "" {
		return "", "", "", "", false
	}
	kindPart := strings.ToLower(parts[0])
	if idx := strings.Index(kindPart, "."); idx > 0 {
		return kindPart[:idx], kindPart[idx+1:], parts[1], parts[2], true
	}
	return kindPart, "", parts[1], parts[2], true
}

func filterStringSlice(items []string, keep sets.String) []string {
	ret := make([]string, 0, len(items))
	for _, item := range items {
		if keep.Has(item) {
			ret = append(ret, item)
		}
	}
	return ret
}

func topologyNodeID(kind, namespace, name string) string {
	return fmt.Sprintf("%s:%s:%s", strings.ToLower(kind), namespace, name)
}

func topologyNodeIDForGVK(gvk schema.GroupVersionKind, namespace, name string) string {
	kindLower := strings.ToLower(gvk.Kind)
	if !isCoreTopologyKind(kindLower) && gvk.Group != "" {
		return fmt.Sprintf("%s.%s:%s:%s", kindLower, strings.ToLower(gvk.Group), namespace, name)
	}
	return topologyNodeID(gvk.Kind, namespace, name)
}

func resourceKey(group, ver, kind, namespace, name string) string {
	return strings.Join([]string{group, ver, kind, namespace, name}, "|")
}

func objectKey(u *unstructured.Unstructured) string {
	gvk := u.GroupVersionKind()
	namespace := u.GetNamespace()
	if namespace == "" {
		namespace = metav1.NamespaceDefault
	}
	return resourceKey(gvk.Group, gvk.Version, gvk.Kind, namespace, u.GetName())
}

func apiVersion(group, ver string) string {
	if group == "" {
		return ver
	}
	return group + "/" + ver
}

func parseAPIVersion(apiVer string) (string, string) {
	parts := strings.Split(apiVer, "/")
	if len(parts) == 1 {
		return "", parts[0]
	}
	if len(parts) == 2 {
		return parts[0], parts[1]
	}
	return "", ""
}
