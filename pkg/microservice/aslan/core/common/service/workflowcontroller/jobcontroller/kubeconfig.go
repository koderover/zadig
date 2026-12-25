package jobcontroller

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/setting"
	"github.com/koderover/zadig/v2/pkg/tool/crypto"
)

// The Pod spec (including its last-applied annotation) must only contain a
// Secret reference. Keep the executor's writable .kube directory for kubectl.
func prepareJobKubeConfig(job *batchv1.Job, cluster *commonmodels.K8SCluster) (*corev1.Secret, error) {
	if cluster.Type != setting.KubeConfigClusterType {
		return nil, nil
	}
	plain, err := crypto.OpenKubeConfig(cluster.ID.Hex(), cluster.KubeConfig)
	if err != nil {
		return nil, err
	}
	if plain == "" {
		return nil, errors.New("missing direct cluster kubeconfig")
	}
	name := "zadig-kubeconfig-" + strings.ToLower(rand.Text())
	secret := &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: name},
		Type: corev1.SecretTypeOpaque, Data: map[string][]byte{"config": []byte(plain)}}
	// Unlike suspend, zero parallelism keeps activeDeadlineSeconds running
	// if Aslan exits before the Secret is created. The Job TTL handles GC.
	job.Spec.Parallelism = new(int32)
	pod := &job.Spec.Template.Spec
	mode := int32(0400)
	pod.Volumes = append(pod.Volumes, corev1.Volume{Name: "cluster-credential", VolumeSource: corev1.VolumeSource{
		Secret: &corev1.SecretVolumeSource{SecretName: name, DefaultMode: &mode},
	}})
	init := &pod.InitContainers[0]
	init.VolumeMounts = append(init.VolumeMounts, corev1.VolumeMount{Name: "cluster-credential", ReadOnly: true, MountPath: "/var/run/zadig-kubeconfig"})
	init.Command[2] += " && cp /var/run/zadig-kubeconfig/config /root/.kube/config"
	return secret, nil
}

// The Job UID both owns the Secret and guards the resume/delete operations
// against a replacement Job with the same name.
func createJobKubeConfig(ctx context.Context, cl client.Client, job *batchv1.Job, secret *corev1.Secret) error {
	if secret == nil {
		return nil
	}
	if job.UID == "" {
		return errors.New("missing Job UID")
	}
	secret.Namespace = job.Namespace
	secret.OwnerReferences = []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "Job", Name: job.Name, UID: job.UID}}
	failure := startKubeConfigJob(ctx, cl, job, secret)
	if failure == nil {
		return nil
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := cl.Delete(cleanup, job, client.Preconditions{UID: &job.UID}); err != nil {
		return fmt.Errorf("%w; remove pending Job: %w", failure, err)
	}
	return failure
}

// Admission errors may quote Secret data. Expose the Kubernetes reason in
// workflow logs while keeping the original error available to errors.As.
type secretCreateError struct{ cause error }

func (e secretCreateError) Error() string {
	return fmt.Sprintf("create kubeconfig Secret: %s (%T)", apierrors.ReasonForError(e.cause), e.cause)
}
func (e secretCreateError) Unwrap() error { return e.cause }

func startKubeConfigJob(ctx context.Context, cl client.Client, job *batchv1.Job, secret *corev1.Secret) error {
	if err := cl.Create(ctx, secret); err != nil {
		return secretCreateError{err}
	}
	patch, err := json.Marshal([]map[string]any{
		{"op": "test", "path": "/metadata/uid", "value": job.UID},
		{"op": "test", "path": "/spec/parallelism", "value": 0},
		{"op": "replace", "path": "/spec/parallelism", "value": 1},
	})
	if err != nil {
		return fmt.Errorf("encode Job start patch: %w", err)
	}
	if err := cl.Patch(ctx, job, client.RawPatch(types.JSONPatchType, patch)); err != nil {
		return fmt.Errorf("start Job after creating kubeconfig Secret: %w", err)
	}
	return nil
}
