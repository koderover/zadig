package helmclient

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	hc "github.com/mittwald/go-helm-client"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
	"helm.sh/helm/v3/pkg/repo"
	"k8s.io/client-go/rest"
)

func TestHelmClientCloneRendersWithClusterVersion(t *testing.T) {
	t.Setenv("HELM_DRIVER", "memory")
	client, err := NewClientFromRestConf(&rest.Config{Host: "https://127.0.0.1:6443"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	client.ClusterID = "cluster-1"
	client.KubeVersion, err = chartutil.ParseKubeVersion("v1.30.0")
	if err != nil {
		t.Fatal(err)
	}
	client.ActionConfig.Capabilities = &chartutil.Capabilities{
		KubeVersion: *client.KubeVersion,
		APIVersions: chartutil.VersionSet{"v1", "apps/v1"},
		HelmVersion: chartutil.DefaultCapabilities.HelmVersion,
	}

	clone, err := client.Clone()
	if err != nil {
		t.Fatal(err)
	}
	if clone.ClusterID != "cluster-1" {
		t.Fatalf("expected clone ClusterID %q, got %q", "cluster-1", clone.ClusterID)
	}
	if clone.ActionConfig.Capabilities == nil || clone.ActionConfig.Capabilities == client.ActionConfig.Capabilities {
		t.Fatal("expected clone to receive a copied Capabilities instance")
	}
	if clone.ActionConfig.Capabilities.KubeVersion.Version != "v1.30.0" {
		t.Fatalf("unexpected cloned Capabilities KubeVersion: %q", clone.ActionConfig.Capabilities.KubeVersion.Version)
	}

	origReleases := clone.ActionConfig.Releases
	origKubeClient := clone.ActionConfig.KubeClient

	chartDir := t.TempDir()
	err = chartutil.SaveDir(&chart.Chart{
		Metadata: &chart.Metadata{
			APIVersion:  "v2",
			Name:        "version-check",
			Version:     "0.1.0",
			KubeVersion: ">=1.24.0-0",
		},
		Templates: []*chart.File{{
			Name: "templates/configmap.yaml",
			Data: []byte("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: version-check\ndata:\n  kubeVersion: {{ .Capabilities.KubeVersion.Version | quote }}\n"),
		}},
	}, chartDir)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			manifest, renderErr := clone.TemplateChart(&hc.ChartSpec{
				ReleaseName: "version-check",
				ChartName:   filepath.Join(chartDir, "version-check"),
			}, &hc.HelmTemplateOptions{KubeVersion: clone.KubeVersion})
			if renderErr != nil {
				t.Errorf("TemplateChart failed: %v", renderErr)
				return
			}
			if !strings.Contains(string(manifest), `kubeVersion: "v1.30.0"`) {
				t.Errorf("rendered manifest does not use the cluster version:\n%s", manifest)
			}
		}()
	}
	wg.Wait()

	if clone.ActionConfig.Releases != origReleases {
		t.Fatalf("TemplateChart mutated ActionConfig.Releases")
	}
	if clone.ActionConfig.KubeClient != origKubeClient {
		t.Fatalf("TemplateChart mutated ActionConfig.KubeClient")
	}

	sharedClone, err := client.CloneWithSharedDiscovery()
	if err != nil {
		t.Fatal(err)
	}
	if sharedClone.restClientGetter == nil || sharedClone.restClientGetter != client.restClientGetter {
		t.Fatal("expected CloneWithSharedDiscovery to share cachedRESTClientGetter with base client")
	}
	baseDC, err := client.ActionConfig.RESTClientGetter.ToDiscoveryClient()
	if err != nil {
		t.Fatal(err)
	}
	cloneDC, err := sharedClone.ActionConfig.RESTClientGetter.ToDiscoveryClient()
	if err != nil {
		t.Fatal(err)
	}
	if baseDC != cloneDC {
		t.Fatal("expected base and sharedClone to share the same cached discovery client")
	}

	// CRD changes recorded on a worker clone must be visible to the base client.
	if client.ConsumeCRDsChanged() {
		t.Fatal("expected ConsumeCRDsChanged to be false initially")
	}
	sharedClone.markCRDsChanged()
	if !client.ConsumeCRDsChanged() {
		t.Fatal("expected ConsumeCRDsChanged to observe sharedClone CRD change")
	}
	if client.ConsumeCRDsChanged() {
		t.Fatal("expected ConsumeCRDsChanged to reset after consumption")
	}
}

func TestCachedRESTClientGetterConcurrencyAndCaching(t *testing.T) {
	baseCfg := &rest.Config{
		Host:  "https://127.0.0.1:6443",
		QPS:   50,
		Burst: 300,
	}
	getter := newCachedRESTClientGetter("test-ns", baseCfg)

	dc1, err := getter.ToDiscoveryClient()
	if err != nil {
		t.Fatal(err)
	}
	rm1, err := getter.ToRESTMapper()
	if err != nil {
		t.Fatal(err)
	}
	if rm1 == nil {
		t.Fatal("expected non-nil RESTMapper")
	}

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			cfg, cfgErr := getter.ToRESTConfig()
			if cfgErr != nil {
				t.Errorf("ToRESTConfig error: %v", cfgErr)
				return
			}
			if cfg == baseCfg || cfg.Burst != 300 {
				t.Errorf("unexpected REST config copy: ptrEq=%v burst=%d", cfg == baseCfg, cfg.Burst)
			}
			// Mutating caller copy must not affect getter state.
			cfg.Burst = 1

			dc, dcErr := getter.ToDiscoveryClient()
			if dcErr != nil {
				t.Errorf("ToDiscoveryClient error: %v", dcErr)
				return
			}
			if dc != dc1 {
				t.Errorf("expected cached discovery client instance to be reused")
			}

			rm, rmErr := getter.ToRESTMapper()
			if rmErr != nil {
				t.Errorf("ToRESTMapper error: %v", rmErr)
				return
			}
			if rm == nil {
				t.Errorf("expected non-nil RESTMapper")
			}
		}()
	}
	wg.Wait()

	// InvalidateDiscovery must be safe to invoke concurrently with reads.
	for i := 0; i < 4; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			getter.InvalidateDiscovery()
		}()
		go func() {
			defer wg.Done()
			if _, dcErr := getter.ToDiscoveryClient(); dcErr != nil {
				t.Errorf("ToDiscoveryClient during invalidate: %v", dcErr)
			}
		}()
	}
	wg.Wait()
}

func TestLockACREnvRestoresEnvironment(t *testing.T) {
	t.Setenv("HELM_REPO_USERNAME", "orig-user")
	t.Setenv("HELM_REPO_PASSWORD", "orig-pass")

	release, err := lockACREnv(&repo.Entry{
		Name:     "acr-repo",
		URL:      "acr://registry.example.com/ns",
		Username: "acr-user",
		Password: "acr-pass",
	}, true)
	if err != nil {
		t.Fatalf("lockACREnv failed: %v", err)
	}
	if got := os.Getenv("HELM_REPO_USERNAME"); got != "acr-user" {
		t.Fatalf("expected HELM_REPO_USERNAME=acr-user, got %q", got)
	}
	if got := os.Getenv("HELM_REPO_PASSWORD"); got != "acr-pass" {
		t.Fatalf("expected HELM_REPO_PASSWORD=acr-pass, got %q", got)
	}

	release()
	if got := os.Getenv("HELM_REPO_USERNAME"); got != "orig-user" {
		t.Fatalf("expected HELM_REPO_USERNAME restored to orig-user, got %q", got)
	}
	if got := os.Getenv("HELM_REPO_PASSWORD"); got != "orig-pass" {
		t.Fatalf("expected HELM_REPO_PASSWORD restored to orig-pass, got %q", got)
	}
}

func TestPerRepoLockAllowsParallelDifferentRepos(t *testing.T) {
	muA := getRepoLock("parallel-repo-a")
	muB := getRepoLock("parallel-repo-b")
	if muA == muB {
		t.Fatal("expected distinct mutexes for different repository names")
	}
	if getRepoLock("parallel-repo-a") != muA {
		t.Fatal("expected identical mutex for the same repository name")
	}

	enteredA := make(chan struct{})
	enteredB := make(chan struct{})
	release := make(chan struct{})

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		muA.Lock()
		defer muA.Unlock()
		close(enteredA)
		<-release
	}()
	go func() {
		defer wg.Done()
		muB.Lock()
		defer muB.Unlock()
		close(enteredB)
		<-release
	}()

	select {
	case <-enteredA:
	case <-time.After(time.Second):
		t.Fatal("repo-a failed to acquire lock")
	}
	select {
	case <-enteredB:
	case <-time.After(time.Second):
		t.Fatal("repo-b was blocked by repo-a lock")
	}
	close(release)
	wg.Wait()
}

func TestUpdateRepoInfoAtomicallyConcurrent(t *testing.T) {
	oldInfo := repoInfo
	repoInfo = &repo.File{}
	t.Cleanup(func() { repoInfo = oldInfo })

	configPath := filepath.Join(t.TempDir(), "repositories.yaml")
	if err := updateRepoInfoAtomically(&repo.Entry{Name: "init-repo", URL: "https://example.com/init"}, configPath); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		i := i
		wg.Add(2)
		go func() {
			defer wg.Done()
			entry := &repo.Entry{
				Name: fmt.Sprintf("repo-%d", i),
				URL:  fmt.Sprintf("https://example.com/repo-%d", i),
			}
			if err := updateRepoInfoAtomically(entry, configPath); err != nil {
				t.Errorf("updateRepoInfoAtomically(%s) failed: %v", entry.Name, err)
			}
		}()
		go func() {
			defer wg.Done()
			if _, err := repo.LoadFile(configPath); err != nil {
				t.Errorf("concurrent repo.LoadFile failed: %v", err)
			}
		}()
	}
	wg.Wait()

	finalFile, err := repo.LoadFile(configPath)
	if err != nil {
		t.Fatalf("final repo.LoadFile failed: %v", err)
	}
	for i := 0; i < 6; i++ {
		name := fmt.Sprintf("repo-%d", i)
		if !finalFile.Has(name) {
			t.Fatalf("expected final repositories.yaml to contain %s", name)
		}
	}
}

func TestContainsCRDManifest(t *testing.T) {
	if containsCRDManifest("apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: demo\n") {
		t.Fatal("expected Deployment manifest not to match CRD")
	}
	if containsCRDManifest("apiVersion: v1\nkind: ConfigMap\ndata:\n  note: CustomResourceDefinition\n") {
		t.Fatal("expected ConfigMap mentioning CustomResourceDefinition in data not to match")
	}
	if !containsCRDManifest("apiVersion: apiextensions.k8s.io/v1\nkind: CustomResourceDefinition\nmetadata:\n  name: widgets.example.io\n") {
		t.Fatal("expected CRD manifest to match")
	}
	if !containsCRDManifest("apiVersion: apiextensions.k8s.io/v1\nkind: \"CustomResourceDefinition\"\nmetadata:\n  name: widgets.example.io\n") {
		t.Fatal("expected quoted CRD kind manifest to match")
	}
}

func TestInvalidateBeforeTemplateRenderClearsCapabilities(t *testing.T) {
	t.Setenv("HELM_DRIVER", "memory")
	base, err := NewClientFromRestConf(&rest.Config{Host: "https://127.0.0.1:6443"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	base.ActionConfig.Capabilities = &chartutil.Capabilities{
		APIVersions: chartutil.VersionSet{"v1", "apps/v1"},
		HelmVersion: chartutil.DefaultCapabilities.HelmVersion,
	}
	worker, err := base.CloneWithSharedDiscovery()
	if err != nil {
		t.Fatal(err)
	}

	worker.invalidateBeforeTemplateRender()
	if worker.ActionConfig.Capabilities != nil {
		t.Fatal("expected worker ActionConfig.Capabilities to be cleared before CRD chart template rendering")
	}
	if base.ActionConfig.Capabilities == nil {
		t.Fatal("expected sibling base client Capabilities to remain intact")
	}
}
