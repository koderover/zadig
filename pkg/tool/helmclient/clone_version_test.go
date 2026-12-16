package helmclient

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	hc "github.com/mittwald/go-helm-client"
	"helm.sh/helm/v3/pkg/chart"
	"helm.sh/helm/v3/pkg/chartutil"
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
}
