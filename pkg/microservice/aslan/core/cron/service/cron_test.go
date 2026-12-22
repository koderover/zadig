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
	"testing"
	"time"

	"go.uber.org/zap"
	batchv1 "k8s.io/api/batch/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type fakeCronReader struct {
	listCalls int
	listFn    func(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error
	getFn     func(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error
}

func (f *fakeCronReader) Get(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
	return f.getFn(ctx, key, obj, opts...)
}

func (f *fakeCronReader) List(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
	f.listCalls++
	return f.listFn(ctx, list, opts...)
}

type fakeCronDeleteClient struct {
	client.Client
	deleteFn func(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error
}

func (f *fakeCronDeleteClient) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	return f.deleteFn(ctx, obj, opts...)
}

func TestCleanExpiredResourcesPaginatesBeforeDeletingAndRetriesExpiredToken(t *testing.T) {
	now := time.Now()
	oldTime := metav1.NewTime(now.Add(-48 * time.Hour))
	newTime := metav1.NewTime(now.Add(-1 * time.Hour))

	var events []string
	var deletedUIDs []types.UID
	expiredOnce := false

	reader := &fakeCronReader{
		listFn: func(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
			lo := &client.ListOptions{}
			for _, opt := range opts {
				opt.ApplyToList(lo)
			}
			metaList, ok := list.(*metav1.PartialObjectMetadataList)
			if !ok {
				t.Fatalf("expected *PartialObjectMetadataList, got %T", list)
			}
			pType := lo.LabelSelector.String()
			if pType != "p-type=workflow" {
				return nil
			}
			events = append(events, "list:"+lo.Continue)
			if lo.Continue == "" {
				metaList.Items = []metav1.PartialObjectMetadata{
					{ObjectMeta: metav1.ObjectMeta{Name: "expired-1", UID: "uid-1", CreationTimestamp: oldTime}},
					{ObjectMeta: metav1.ObjectMeta{Name: "fresh-1", UID: "uid-fresh", CreationTimestamp: newTime}},
				}
				metaList.Continue = "page-2"
				return nil
			}
			if lo.Continue == "page-2" && !expiredOnce {
				expiredOnce = true
				return apierrors.NewResourceExpired("continue token expired")
			}
			metaList.Items = []metav1.PartialObjectMetadata{
				{ObjectMeta: metav1.ObjectMeta{Name: "expired-conflict", UID: "uid-conflict", CreationTimestamp: oldTime}},
				{ObjectMeta: metav1.ObjectMeta{Name: "expired-2", UID: "uid-2", CreationTimestamp: oldTime}},
			}
			metaList.Continue = ""
			return nil
		},
		getFn: func(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			if key.Name == "expired-2" {
				// Simulate recreation with a new UID.
				metaObj := obj.(*metav1.PartialObjectMetadata)
				metaObj.UID = "uid-2-new"
				return nil
			}
			return apierrors.NewNotFound(schema.GroupResource{Group: "batch", Resource: "jobs"}, key.Name)
		},
	}

	delClient := &fakeCronDeleteClient{
		deleteFn: func(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
			do := &client.DeleteOptions{}
			for _, opt := range opts {
				opt.ApplyToDelete(do)
			}
			if do.Preconditions == nil || do.Preconditions.UID == nil {
				t.Fatalf("expected UID precondition on delete for %s", obj.GetName())
			}
			events = append(events, "delete:"+obj.GetName())
			if obj.GetName() == "expired-conflict" {
				return apierrors.NewConflict(schema.GroupResource{Group: "batch", Resource: "jobs"}, obj.GetName(), nil)
			}
			deletedUIDs = append(deletedUIDs, *do.Preconditions.UID)
			return nil
		},
	}

	cleanExpiredResources("test-ns", batchv1.SchemeGroupVersion.WithKind("Job"), 24*time.Hour, 5*time.Second, reader, delClient, zap.NewNop().Sugar())

	// Verify all list pages completed (including one retry after 410) before any delete started.
	expectedEvents := []string{
		"list:",
		"list:page-2",
		"list:",
		"list:page-2",
		"delete:expired-1",
		"delete:expired-conflict",
		"delete:expired-2",
	}
	if len(events) != len(expectedEvents) {
		t.Fatalf("unexpected event sequence: got %v, want %v", events, expectedEvents)
	}
	for i := range expectedEvents {
		if events[i] != expectedEvents[i] {
			t.Fatalf("event[%d] = %q, want %q (all=%v)", i, events[i], expectedEvents[i], events)
		}
	}
	if len(deletedUIDs) != 2 || deletedUIDs[0] != "uid-1" || deletedUIDs[1] != "uid-2" {
		t.Fatalf("unexpected deleted UIDs: %v", deletedUIDs)
	}
}

func TestCleanExpiredResourcesRetriesTransientGetErrorAndFailsFastOnForbidden(t *testing.T) {
	oldTime := metav1.NewTime(time.Now().Add(-48 * time.Hour))

	transientAttempts := 0
	forbiddenAttempts := 0

	reader := &fakeCronReader{
		listFn: func(ctx context.Context, list client.ObjectList, opts ...client.ListOption) error {
			lo := &client.ListOptions{}
			for _, opt := range opts {
				opt.ApplyToList(lo)
			}
			if lo.LabelSelector.String() != "p-type=workflow" {
				return nil
			}
			metaList := list.(*metav1.PartialObjectMetadataList)
			metaList.Items = []metav1.PartialObjectMetadata{
				{ObjectMeta: metav1.ObjectMeta{Name: "transient-job", UID: "uid-t", CreationTimestamp: oldTime}},
				{ObjectMeta: metav1.ObjectMeta{Name: "forbidden-job", UID: "uid-f", CreationTimestamp: oldTime}},
			}
			return nil
		},
		getFn: func(ctx context.Context, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			switch key.Name {
			case "transient-job":
				transientAttempts++
				if transientAttempts == 1 {
					return apierrors.NewTooManyRequests("throttled", 1)
				}
				return apierrors.NewNotFound(schema.GroupResource{Group: "batch", Resource: "jobs"}, key.Name)
			case "forbidden-job":
				forbiddenAttempts++
				return apierrors.NewForbidden(schema.GroupResource{Group: "batch", Resource: "jobs"}, key.Name, nil)
			default:
				return apierrors.NewNotFound(schema.GroupResource{Group: "batch", Resource: "jobs"}, key.Name)
			}
		},
	}

	delClient := &fakeCronDeleteClient{
		deleteFn: func(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
			return nil
		},
	}

	start := time.Now()
	cleanExpiredResources("test-ns", batchv1.SchemeGroupVersion.WithKind("Job"), 24*time.Hour, 5*time.Second, reader, delClient, zap.NewNop().Sugar())
	elapsed := time.Since(start)

	if transientAttempts != 2 {
		t.Fatalf("expected transient error to retry once and succeed, got %d get calls", transientAttempts)
	}
	if forbiddenAttempts != 1 {
		t.Fatalf("expected forbidden error to fail fast on first attempt, got %d get calls", forbiddenAttempts)
	}
	if elapsed >= 4*time.Second {
		t.Fatalf("expected forbidden error not to wait for delete timeout, elapsed=%v", elapsed)
	}
}
