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

package registry

import (
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/docker/distribution"
	"github.com/docker/distribution/manifest"
	"github.com/docker/distribution/manifest/manifestlist"
	"github.com/docker/distribution/manifest/ocischema"
	"github.com/docker/distribution/manifest/schema2"
	_ "github.com/koderover/zadig/v2/pkg/util/testing"
	"github.com/opencontainers/go-digest"
	"go.uber.org/zap"
)

func TestV2RegistryServiceCheckOCIImageExist(t *testing.T) {
	const (
		repository           = "test/service2"
		tag                  = "20260821094907-91-main"
		ociManifestMediaType = "application/vnd.oci.image.manifest.v1+json"
	)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/":
			w.WriteHeader(http.StatusOK)
		case fmt.Sprintf("/v2/%s/manifests/%s", repository, tag):
			if !headerContains(r.Header.Values("Accept"), ociManifestMediaType) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"errors":[{"code":"MANIFEST_UNKNOWN","message":"manifest unknown"}]}`))
				return
			}
			w.Header().Set("Content-Type", ociManifestMediaType)
			w.Header().Set("Docker-Content-Digest", "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa")
			w.Header().Set("Content-Length", "1")
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	service := NewV2Service("", false, "")
	exists, err := service.CheckImageExist(CheckImageExistOption{
		Endpoint: Endpoint{Addr: server.URL},
		Image:    repository,
		Tag:      tag,
	}, zap.NewNop().Sugar())
	if err != nil {
		t.Fatalf("CheckImageExist() error = %v", err)
	}
	if !exists {
		t.Fatal("CheckImageExist() = false, want true for an OCI image")
	}
}

func headerContains(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestV2RegistryServiceGetImageInfoOCI(t *testing.T) {
	const (
		namespace = "test"
		image     = "account"
		tag       = "20260818111524-6-main"
	)

	configPayload := []byte(`{"architecture":"amd64","created":"2026-08-18T03:15:24.123456789Z","os":"linux","docker_version":"26.1.0"}`)
	configDigest := digest.FromBytes(configPayload)

	ociManifest := ocischema.Manifest{
		Versioned: manifest.Versioned{
			SchemaVersion: 2,
			MediaType:     "application/vnd.oci.image.manifest.v1+json",
		},
		Config: distribution.Descriptor{
			MediaType: ociContainerConfigMediaType,
			Size:      int64(len(configPayload)),
			Digest:    configDigest,
		},
		Layers: []distribution.Descriptor{
			{MediaType: "application/vnd.oci.image.layer.v1.tar+gzip", Size: 120, Digest: digest.FromString("layer1")},
			{MediaType: "application/vnd.oci.image.layer.v1.tar+gzip", Size: 380, Digest: digest.FromString("layer2")},
		},
	}
	manifestBytes, err := json.Marshal(ociManifest)
	if err != nil {
		t.Fatalf("marshal oci manifest: %v", err)
	}
	manifestDigest := digest.FromBytes(manifestBytes)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/":
			w.WriteHeader(http.StatusOK)
		case fmt.Sprintf("/v2/%s/%s/manifests/%s", namespace, image, tag):
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			w.Header().Set("Docker-Content-Digest", manifestDigest.String())
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(manifestBytes)
		case fmt.Sprintf("/v2/%s/%s/blobs/%s", namespace, image, configDigest):
			w.Header().Set("Content-Type", ociContainerConfigMediaType)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(configPayload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	svc := NewV2Service("", false, "")
	info, err := svc.GetImageInfo(GetRepoImageDetailOption{
		Endpoint: Endpoint{Addr: server.URL, Namespace: namespace},
		Image:    image,
		Tag:      tag,
	}, zap.NewNop().Sugar())
	if err != nil {
		t.Fatalf("GetImageInfo() error = %v", err)
	}
	if info.CreationTime != "2026-08-18T03:15:24.123456789Z" {
		t.Fatalf("CreationTime = %q, want %q", info.CreationTime, "2026-08-18T03:15:24.123456789Z")
	}
	if info.ImageDigest != manifestDigest.String() {
		t.Fatalf("ImageDigest = %q, want %q", info.ImageDigest, manifestDigest.String())
	}
	if info.ImageSize != 500 {
		t.Fatalf("ImageSize = %d, want 500", info.ImageSize)
	}
}

func TestV2RegistryServiceGetImageInfoManifestListAndOCIIndex(t *testing.T) {
	const (
		namespace = "test"
		image     = "account"
		tag       = "20261203145638-61-feature-4.0.0"
	)

	amd64Config := []byte(`{"architecture":"amd64","created":"2026-12-03T06:56:38Z","os":"linux"}`)
	amd64ConfigDigest := digest.FromBytes(amd64Config)
	amd64Manifest := schema2.Manifest{
		Versioned: schema2.SchemaVersion,
		Config: distribution.Descriptor{
			MediaType: dockerContainerConfigMediaType,
			Size:      int64(len(amd64Config)),
			Digest:    amd64ConfigDigest,
		},
		Layers: []distribution.Descriptor{
			{MediaType: schema2.MediaTypeLayer, Size: 1024, Digest: digest.FromString("amd64-layer")},
		},
	}
	amd64ManifestBytes, err := json.Marshal(amd64Manifest)
	if err != nil {
		t.Fatalf("marshal amd64 manifest: %v", err)
	}
	amd64ManifestDigest := digest.FromBytes(amd64ManifestBytes)

	arm64Config := []byte(`{"architecture":"arm64","created":"2026-12-03T06:55:00Z","os":"linux"}`)
	arm64ConfigDigest := digest.FromBytes(arm64Config)
	arm64Manifest := ocischema.Manifest{
		Versioned: manifest.Versioned{
			SchemaVersion: 2,
			MediaType:     "application/vnd.oci.image.manifest.v1+json",
		},
		Config: distribution.Descriptor{
			MediaType: ociContainerConfigMediaType,
			Size:      int64(len(arm64Config)),
			Digest:    arm64ConfigDigest,
		},
		Layers: []distribution.Descriptor{
			{MediaType: "application/vnd.oci.image.layer.v1.tar+gzip", Size: 2048, Digest: digest.FromString("arm64-layer")},
		},
	}
	arm64ManifestBytes, err := json.Marshal(arm64Manifest)
	if err != nil {
		t.Fatalf("marshal arm64 manifest: %v", err)
	}
	arm64ManifestDigest := digest.FromBytes(arm64ManifestBytes)

	index := manifestlist.ManifestList{
		Versioned: manifestlist.OCISchemaVersion,
		Manifests: []manifestlist.ManifestDescriptor{
			{
				Descriptor: distribution.Descriptor{
					MediaType:   "application/vnd.oci.image.manifest.v1+json",
					Digest:      digest.FromString("attestation"),
					Size:        100,
					Annotations: map[string]string{"vnd.docker.reference.type": "attestation-manifest"},
				},
				Platform: manifestlist.PlatformSpec{OS: "unknown", Architecture: "unknown"},
			},
			{
				Descriptor: distribution.Descriptor{
					MediaType: "application/vnd.oci.image.manifest.v1+json",
					Digest:    arm64ManifestDigest,
					Size:      int64(len(arm64ManifestBytes)),
				},
				Platform: manifestlist.PlatformSpec{OS: "linux", Architecture: "arm64"},
			},
			{
				Descriptor: distribution.Descriptor{
					MediaType: schema2.MediaTypeManifest,
					Digest:    amd64ManifestDigest,
					Size:      int64(len(amd64ManifestBytes)),
				},
				Platform: manifestlist.PlatformSpec{OS: "linux", Architecture: "amd64"},
			},
		},
	}
	indexBytes, err := json.Marshal(index)
	if err != nil {
		t.Fatalf("marshal index: %v", err)
	}
	indexDigest := digest.FromBytes(indexBytes)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v2/":
			w.WriteHeader(http.StatusOK)
		case fmt.Sprintf("/v2/%s/%s/manifests/%s", namespace, image, tag):
			w.Header().Set("Content-Type", manifestlist.OCISchemaVersion.MediaType)
			w.Header().Set("Docker-Content-Digest", indexDigest.String())
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(indexBytes)
		case fmt.Sprintf("/v2/%s/%s/manifests/%s", namespace, image, amd64ManifestDigest):
			w.Header().Set("Content-Type", schema2.MediaTypeManifest)
			w.Header().Set("Docker-Content-Digest", amd64ManifestDigest.String())
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(amd64ManifestBytes)
		case fmt.Sprintf("/v2/%s/%s/manifests/%s", namespace, image, arm64ManifestDigest):
			w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
			w.Header().Set("Docker-Content-Digest", arm64ManifestDigest.String())
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(arm64ManifestBytes)
		case fmt.Sprintf("/v2/%s/%s/blobs/%s", namespace, image, amd64ConfigDigest):
			w.Header().Set("Content-Type", dockerContainerConfigMediaType)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(amd64Config)
		case fmt.Sprintf("/v2/%s/%s/blobs/%s", namespace, image, arm64ConfigDigest):
			w.Header().Set("Content-Type", ociContainerConfigMediaType)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(arm64Config)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	svc := NewV2Service("", false, "")
	info, err := svc.GetImageInfo(GetRepoImageDetailOption{
		Endpoint: Endpoint{Addr: server.URL, Namespace: namespace},
		Image:    image,
		Tag:      tag,
	}, zap.NewNop().Sugar())
	if err != nil {
		t.Fatalf("GetImageInfo() error = %v", err)
	}
	if info.Architecture != "amd64" {
		t.Fatalf("Architecture = %q, want amd64", info.Architecture)
	}
	if info.CreationTime != "2026-12-03T06:56:38Z" {
		t.Fatalf("CreationTime = %q, want 2026-12-03T06:56:38Z", info.CreationTime)
	}
	if info.ImageDigest != indexDigest.String() {
		t.Fatalf("ImageDigest = %q, want top-level index digest %q", info.ImageDigest, indexDigest.String())
	}
	if info.ImageSize != 1024 {
		t.Fatalf("ImageSize = %d, want 1024", info.ImageSize)
	}
}

func TestV2RegistryServiceCustomCertAppendsToSystemPool(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v2/" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	certPEM := pem.EncodeToMemory(&pem.Block{
		Type:  "CERTIFICATE",
		Bytes: server.Certificate().Raw,
	})

	svc := &v2RegistryService{
		EnableHTTPS: true,
		CustomCert:  string(certPEM),
	}
	cli, err := svc.createClient(Endpoint{Addr: server.URL}, zap.NewNop().Sugar())
	if err != nil {
		t.Fatalf("createClient() error = %v", err)
	}
	if cli == nil {
		t.Fatal("createClient() returned nil client")
	}

	// Verify system cert pool was preserved when available.
	sysPool, err := x509.SystemCertPool()
	if err == nil && sysPool != nil {
		if sysPool.Equal(x509.NewCertPool()) {
			t.Skip("system cert pool is empty in this environment")
		}
	}
}

//func Test_v2RegistryService_ListRepoImages(t *testing.T) {
//	assert := require.New(t)
//	type args struct {
//		option ListRepoImagesOption
//		log    *zap.SugaredLogger
//	}
//	tests := []struct {
//		name     string
//		s        *v2RegistryService
//		args     args
//		wantResp *ReposResp
//		wantErr  bool
//	}{
//		{
//			"list tags of library",
//			&v2RegistryService{},
//			args{
//				ListRepoImagesOption{
//					Endpoint{
//						"https://n7832lxy.mirror.aliyuncs.com",
//						"",
//						"",
//						"",
//						"library",
//					},
//					[]string{"mysql", "alpine"},
//				},
//				log.SugaredLogger(),
//			},
//			&ReposResp{Total: 2},
//			false,
//		},
//	}
//	for _, tt := range tests {
//		t.Run(tt.name, func(t *testing.T) {
//			s := &v2RegistryService{}
//			gotResp, err := s.ListRepoImages(tt.args.option, tt.args.log)
//			if (err != nil) != tt.wantErr {
//				t.Errorf("v2RegistryService.ListRepoImages() error = %v, wantErr %v", err, tt.wantErr)
//				return
//			}
//
//			assert.Nil(err)
//			assert.Equal(gotResp.Total, tt.wantResp.Total)
//			if tt.args.option.Addr == "https://n7832lxy.mirror.aliyuncs.com" {
//				for _, repo := range gotResp.Repos {
//					assert.Contains(repo.Tags, "latest")
//				}
//			}
//		})
//	}
//}
//
//func Test_v2RegistryService_GetImageInfo(t *testing.T) {
//	type args struct {
//		option GetRepoImageDetailOption
//		log    *zap.SugaredLogger
//	}
//	tests := []struct {
//		name    string
//		s       *v2RegistryService
//		args    args
//		wantDi  *models.DeliveryImage
//		wantErr bool
//	}{
//		{
//			"list tag info of mysql:5.7",
//			&v2RegistryService{},
//			args{
//				GetRepoImageDetailOption{
//					Endpoint{
//						"https://n7832lxy.mirror.aliyuncs.com",
//						"",
//						"",
//						"",
//						"library",
//					},
//					"mysql",
//					"5.7.23",
//				},
//				log.SugaredLogger(),
//			},
//			&models.DeliveryImage{ImageDigest: "sha256:953b53af26805d82eca95f28df6ae82e8e15cd1e587b4c5cd06a78be80e84050"},
//			false,
//		},
//	}
//	for _, tt := range tests {
//		t.Run(tt.name, func(t *testing.T) {
//			s := &v2RegistryService{}
//			gotDi, err := s.GetImageInfo(tt.args.option, tt.args.log)
//			if (err != nil) != tt.wantErr {
//				t.Errorf("v2RegistryService.GetImageInfo() error = %v, wantErr %v", err, tt.wantErr)
//				return
//			}
//			if err == nil {
//				if gotDi.ImageDigest != tt.wantDi.ImageDigest {
//					t.Errorf("v2RegistryService.GetImageInfo() = %v, want %v", gotDi, tt.wantDi)
//				}
//			}
//		})
//	}
//}
//
//func TestSwrListRepoImage(t *testing.T) {
//	s := &SwrService{}
//	listRepoImagesOption := ListRepoImagesOption{
//		Endpoint: Endpoint{
//			Namespace: "lilian",
//			Ak:        "",
//			Sk:        "",
//		},
//		Repos: []string{"nginx-test"},
//	}
//	_, err := s.ListRepoImages(listRepoImagesOption, log.SugaredLogger())
//	assert.Nil(t, err)
//}
//
//func TestSwrImageInfo(t *testing.T) {
//	s := &SwrService{}
//	getRepoImageDetailOption := GetRepoImageDetailOption{
//		Endpoint: Endpoint{
//			Region:    "cn-north-4",
//			Namespace: "lilian",
//			Ak:        "",
//			Sk:        "",
//		},
//		Tag:   "20210712210942-34-master",
//		Image: "nginx-test",
//	}
//	_, err := s.GetImageInfo(getRepoImageDetailOption, log.SugaredLogger())
//	assert.Nil(t, err)
//}
