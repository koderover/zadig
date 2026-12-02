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
	"encoding/base64"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/sets"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/setting"
)

func TestCalculateHealthStatus(t *testing.T) {
	t.Run("historical replicaset with replicas=0 is healthy", func(t *testing.T) {
		rs := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "apps/v1",
				"kind":       "ReplicaSet",
				"metadata":   map[string]interface{}{"name": "web-old"},
				"spec":       map[string]interface{}{"replicas": int64(0)},
				"status":     map[string]interface{}{"readyReplicas": int64(0), "availableReplicas": int64(0)},
			},
		}
		got := calculateHealthStatus(rs)
		if got.Status != TopologyHealthStatusHealthy || got.Ready != "0/0" {
			t.Fatalf("got %+v, want healthy 0/0", got)
		}
	})

	t.Run("daemonset uses desiredNumberScheduled and numberReady", func(t *testing.T) {
		ds := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "apps/v1",
				"kind":       "DaemonSet",
				"metadata":   map[string]interface{}{"name": "agent", "generation": int64(2)},
				"status": map[string]interface{}{
					"desiredNumberScheduled": int64(3),
					"numberReady":            int64(3),
					"numberAvailable":        int64(3),
					"updatedNumberScheduled": int64(3),
					"observedGeneration":     int64(2),
				},
			},
		}
		got := calculateHealthStatus(ds)
		if got.Status != TopologyHealthStatusHealthy || got.Ready != "3/3" {
			t.Fatalf("got %+v, want healthy 3/3", got)
		}
	})

	t.Run("deployment rolling update with updatedReplicas < desired is progressing", func(t *testing.T) {
		deploy := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "apps/v1",
				"kind":       "Deployment",
				"metadata":   map[string]interface{}{"name": "checkout", "generation": int64(3)},
				"spec":       map[string]interface{}{"replicas": int64(2)},
				"status": map[string]interface{}{
					"observedGeneration": int64(3),
					"readyReplicas":      int64(2),
					"availableReplicas":  int64(2),
					"updatedReplicas":    int64(1),
				},
			},
		}
		got := calculateHealthStatus(deploy)
		if got.Status != TopologyHealthStatusProgressing {
			t.Fatalf("got %+v, want progressing", got)
		}
	})

	t.Run("completed job pod is healthy", func(t *testing.T) {
		pod := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "Pod",
				"metadata":   map[string]interface{}{"name": "migrate-abc"},
				"status": map[string]interface{}{
					"phase": "Succeeded",
					"containerStatuses": []interface{}{
						map[string]interface{}{
							"name":  "migrate",
							"ready": false,
							"state": map[string]interface{}{
								"terminated": map[string]interface{}{"exitCode": int64(0), "reason": "Completed"},
							},
						},
					},
				},
			},
		}
		got := calculateHealthStatus(pod)
		if got.Status != TopologyHealthStatusHealthy {
			t.Fatalf("got %+v, want healthy", got)
		}
	})

	t.Run("pod with init container ImagePullBackOff is degraded", func(t *testing.T) {
		pod := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "Pod",
				"metadata":   map[string]interface{}{"name": "checkout-1"},
				"status": map[string]interface{}{
					"phase": "Pending",
					"initContainerStatuses": []interface{}{
						map[string]interface{}{
							"name":  "init-db",
							"ready": false,
							"state": map[string]interface{}{
								"waiting": map[string]interface{}{
									"reason":  "ImagePullBackOff",
									"message": "Back-off pulling image",
								},
							},
						},
					},
				},
			},
		}
		got := calculateHealthStatus(pod)
		if got.Status != TopologyHealthStatusDegraded || got.Reason != "Init:ImagePullBackOff" {
			t.Fatalf("got %+v, want degraded Init:ImagePullBackOff", got)
		}
	})

	t.Run("unschedulable pod surfaces condition reason and message", func(t *testing.T) {
		pod := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "Pod",
				"metadata":   map[string]interface{}{"name": "checkout-2"},
				"status": map[string]interface{}{
					"phase": "Pending",
					"conditions": []interface{}{
						map[string]interface{}{
							"type":    "PodScheduled",
							"status":  "False",
							"reason":  "Unschedulable",
							"message": "0/3 nodes are available: Insufficient cpu",
						},
					},
				},
			},
		}
		got := calculateHealthStatus(pod)
		if got.Status != TopologyHealthStatusDegraded || got.Reason != "Unschedulable" {
			t.Fatalf("got %+v, want degraded Unschedulable", got)
		}
	})

	t.Run("job that succeeded after a retry is healthy", func(t *testing.T) {
		job := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "batch/v1",
				"kind":       "Job",
				"metadata":   map[string]interface{}{"name": "migrate"},
				"status": map[string]interface{}{
					"failed":    int64(1),
					"succeeded": int64(1),
					"conditions": []interface{}{
						map[string]interface{}{"type": "Complete", "status": "True"},
					},
				},
			},
		}
		got := calculateHealthStatus(job)
		if got.Status != TopologyHealthStatusHealthy {
			t.Fatalf("got %+v, want healthy", got)
		}
	})

	t.Run("pvc pending and lost states", func(t *testing.T) {
		pending := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "PersistentVolumeClaim",
				"status":     map[string]interface{}{"phase": "Pending"},
			},
		}
		if got := calculateHealthStatus(pending); got.Status != TopologyHealthStatusProgressing {
			t.Fatalf("pending pvc got %+v, want progressing", got)
		}
		lost := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "PersistentVolumeClaim",
				"status":     map[string]interface{}{"phase": "Lost"},
			},
		}
		if got := calculateHealthStatus(lost); got.Status != TopologyHealthStatusDegraded {
			t.Fatalf("lost pvc got %+v, want degraded", got)
		}
	})
}

func TestNormalizedEqual(t *testing.T) {
	t.Run("secret stringData matches base64 live data", func(t *testing.T) {
		expected := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "Secret",
				"metadata":   map[string]interface{}{"name": "app-secret", "namespace": "dev"},
				"stringData": map[string]interface{}{"token": "abc123"},
			},
		}
		live := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "Secret",
				"metadata": map[string]interface{}{
					"name":            "app-secret",
					"namespace":       "dev",
					"resourceVersion": "42",
					"labels":          map[string]interface{}{setting.ProductLabel: "demo", setting.ServiceLabel: "checkout"},
				},
				"data": map[string]interface{}{"token": base64.StdEncoding.EncodeToString([]byte("abc123"))},
			},
		}
		if !normalizedEqual(expected, live) {
			t.Fatalf("expected Secret with stringData to equal live base64 Secret")
		}
	})

	t.Run("extra key added manually in live configmap is detected as out_of_sync", func(t *testing.T) {
		expected := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "ConfigMap",
				"metadata":   map[string]interface{}{"name": "app-cfg", "namespace": "dev"},
				"data":       map[string]interface{}{"a": "1"},
			},
		}
		live := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "v1",
				"kind":       "ConfigMap",
				"metadata":   map[string]interface{}{"name": "app-cfg", "namespace": "dev"},
				"data":       map[string]interface{}{"a": "1", "extra": "manual"},
			},
		}
		if normalizedEqual(expected, live) {
			t.Fatalf("expected extra key in live ConfigMap to be detected as drift")
		}
	})

	t.Run("cpu quantity 1000m equals live 1", func(t *testing.T) {
		expected := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "apps/v1",
				"kind":       "Deployment",
				"metadata":   map[string]interface{}{"name": "web", "namespace": "dev"},
				"spec": map[string]interface{}{
					"template": map[string]interface{}{
						"spec": map[string]interface{}{
							"containers": []interface{}{
								map[string]interface{}{
									"name":  "web",
									"image": "nginx:1.25",
									"resources": map[string]interface{}{
										"requests": map[string]interface{}{"cpu": "1000m"},
									},
								},
							},
						},
					},
				},
			},
		}
		live := &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "apps/v1",
				"kind":       "Deployment",
				"metadata":   map[string]interface{}{"name": "web", "namespace": "dev"},
				"spec": map[string]interface{}{
					"template": map[string]interface{}{
						"spec": map[string]interface{}{
							"containers": []interface{}{
								map[string]interface{}{
									"name":  "web",
									"image": "nginx:1.25",
									"resources": map[string]interface{}{
										"requests": map[string]interface{}{"cpu": "1"},
									},
								},
							},
						},
					},
				},
			},
		}
		if !normalizedEqual(expected, live) {
			t.Fatalf("expected cpu 1000m to equal canonicalized live cpu 1")
		}
	})
}

func TestTopologyRelationsSyncInheritanceAndActions(t *testing.T) {
	ns := "demo-dev"
	product := &commonmodels.Product{
		ProductName: "demo",
		EnvName:     "dev",
		Namespace:   ns,
		Status:      setting.ProductStatusSuccess,
		Services: [][]*commonmodels.ProductService{
			{
				{ServiceName: "checkout", Type: setting.K8SDeployType},
				{ServiceName: "payment", Type: setting.K8SDeployType},
			},
		},
	}

	b := &topologyBuilder{
		args:         &TopologyArgs{ProjectName: "demo", EnvName: "dev", ServiceName: "checkout"},
		product:      product,
		now:          1750000000,
		nodes:        map[string]*TopologyNode{},
		live:         map[string]*unstructured.Unstructured{},
		expected:     map[string]*expectedResource{},
		serviceOwned: map[string]string{},
		ownerParents: map[string][]string{},
		warnings:     make([]*TopologyWarning, 0),
		edges:        make([]*TopologyEdge, 0),
	}

	deployObj := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "apps/v1",
			"kind":       "Deployment",
			"metadata":   map[string]interface{}{"name": "web-frontend", "namespace": ns},
			"spec": map[string]interface{}{
				"replicas": int64(1),
				"template": map[string]interface{}{
					"metadata": map[string]interface{}{"labels": map[string]interface{}{"app": "web"}},
					"spec": map[string]interface{}{
						"containers": []interface{}{
							map[string]interface{}{
								"name":  "web",
								"image": "example.com/web:v1",
								"envFrom": []interface{}{
									map[string]interface{}{
										"configMapRef": map[string]interface{}{"name": "shared-cfg"},
									},
								},
							},
						},
					},
				},
			},
			"status": map[string]interface{}{
				"readyReplicas":     int64(1),
				"availableReplicas": int64(1),
				"updatedReplicas":   int64(1),
			},
		},
	}
	rsObj := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "apps/v1",
			"kind":       "ReplicaSet",
			"metadata": map[string]interface{}{
				"name":      "web-frontend-7689b675bc",
				"namespace": ns,
				"ownerReferences": []interface{}{
					map[string]interface{}{"kind": "Deployment", "name": "web-frontend"},
				},
			},
			"spec":   map[string]interface{}{"replicas": int64(1)},
			"status": map[string]interface{}{"readyReplicas": int64(1), "availableReplicas": int64(1)},
		},
	}
	podObj := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata": map[string]interface{}{
				"name":      "web-frontend-7689b675bc-qb2dk",
				"namespace": ns,
				"labels":    map[string]interface{}{"app": "web"},
				"ownerReferences": []interface{}{
					map[string]interface{}{"kind": "ReplicaSet", "name": "web-frontend-7689b675bc"},
				},
			},
			"status": map[string]interface{}{
				"phase": "Running",
				"containerStatuses": []interface{}{
					map[string]interface{}{
						"name":  "web",
						"ready": false,
						"state": map[string]interface{}{
							"waiting": map[string]interface{}{"reason": "ImagePullBackOff", "message": "pull failed"},
						},
					},
				},
			},
		},
	}
	cmObj := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "ConfigMap",
			"metadata":   map[string]interface{}{"name": "shared-cfg", "namespace": ns},
			"data":       map[string]interface{}{"k": "v"},
		},
	}
	unrelatedObj := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "ConfigMap",
			"metadata":   map[string]interface{}{"name": "kube-root-ca.crt", "namespace": ns},
		},
	}

	deployKey := objectKey(deployObj)
	b.expected[deployKey] = &expectedResource{ServiceName: "checkout", Object: deployObj.DeepCopy()}
	b.serviceOwned[deployKey] = "checkout"
	cmKey := objectKey(cmObj)
	b.expected[cmKey] = &expectedResource{ServiceName: "checkout", Object: cmObj.DeepCopy()}
	b.serviceOwned[cmKey] = "checkout"

	b.addLiveUnstructured(deployObj, "Deployment", "apps", "v1")
	b.addLiveUnstructured(rsObj, "ReplicaSet", "apps", "v1")
	b.addLiveUnstructured(podObj, "Pod", "", "v1")
	b.addLiveUnstructured(cmObj, "ConfigMap", "", "v1")
	b.addLiveUnstructured(unrelatedObj, "ConfigMap", "", "v1")

	b.buildRelations()
	b.propagateOwnerServiceNames()
	b.filterToServiceSubgraph("checkout")
	b.decorateAllNodes()
	resp := b.response()

	if resp.Env.SyncStatus != TopologySyncStatusSynced {
		t.Fatalf("env sync_status = %q, want synced", resp.Env.SyncStatus)
	}
	if resp.Env.HealthStatus != TopologyHealthStatusDegraded {
		t.Fatalf("env health_status = %q, want degraded", resp.Env.HealthStatus)
	}
	if resp.Env.DisplayStatus != "配置已同步，但运行异常" {
		t.Fatalf("env display_status = %q, want 配置已同步，但运行异常", resp.Env.DisplayStatus)
	}
	if _, exists := b.nodes[topologyNodeID("ConfigMap", ns, "kube-root-ca.crt")]; exists {
		t.Fatalf("unrelated kube-root-ca.crt should be filtered out of single-service subgraph")
	}

	rsNode := b.nodes[topologyNodeID("ReplicaSet", ns, "web-frontend-7689b675bc")]
	if rsNode == nil {
		t.Fatalf("expected ReplicaSet node to be kept via ownerReferences even without serviceName prefix")
	}
	if rsNode.SyncStatus != TopologySyncStatusSynced {
		t.Fatalf("ReplicaSet sync_status = %q, want inherited synced", rsNode.SyncStatus)
	}
	rsActions := sets.NewString(rsNode.Actions...)
	if rsActions.Has(TopologyActionViewYAML) || rsActions.Has(TopologyActionSyncNode) {
		t.Fatalf("ReplicaSet should hide view_yaml and sync_node, got %v", rsNode.Actions)
	}

	podNode := b.nodes[topologyNodeID("Pod", ns, "web-frontend-7689b675bc-qb2dk")]
	if podNode == nil || podNode.SyncStatus != TopologySyncStatusSynced || podNode.DisplayStatus != "配置已同步，但运行异常" {
		t.Fatalf("unexpected Pod node state: %+v", podNode)
	}

	cmNode := b.nodes[topologyNodeID("ConfigMap", ns, "shared-cfg")]
	if cmNode == nil {
		t.Fatalf("expected referenced ConfigMap to be kept")
	}
	if !sets.NewString(cmNode.Actions...).Has(TopologyActionViewDiff) {
		t.Fatalf("ConfigMap should retain view_diff action, got %v", cmNode.Actions)
	}
	foundMountEdge := false
	for _, edge := range resp.Edges {
		if edge.From == topologyNodeID("Deployment", ns, "web-frontend") &&
			edge.To == topologyNodeID("ConfigMap", ns, "shared-cfg") &&
			edge.Relation == "mounts" {
			foundMountEdge = true
		}
	}
	if !foundMountEdge {
		t.Fatalf("expected Deployment -> ConfigMap mounts edge, got %+v", resp.Edges)
	}
}

func TestResolveServiceNameLongestPrefixDeterministic(t *testing.T) {
	b := &topologyBuilder{
		product: &commonmodels.Product{
			Services: [][]*commonmodels.ProductService{
				{
					{ServiceName: "order"},
					{ServiceName: "order-worker"},
				},
			},
		},
		serviceOwned: map[string]string{},
	}
	u := &unstructured.Unstructured{
		Object: map[string]interface{}{
			"apiVersion": "v1",
			"kind":       "ConfigMap",
			"metadata":   map[string]interface{}{"name": "order-worker-config", "namespace": "dev"},
		},
	}
	for i := 0; i < 20; i++ {
		if got := b.resolveServiceName(u); got != "order-worker" {
			t.Fatalf("resolveServiceName got %q, want order-worker", got)
		}
	}
}
