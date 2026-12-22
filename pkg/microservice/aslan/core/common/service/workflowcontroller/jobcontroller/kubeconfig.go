package jobcontroller

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"time"

	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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

// Create the Secret only once the Job has a UID. The required volume keeps the
// Pod from starting until the credential exists. Job deletion also collects it.
func createJobKubeConfig(ctx context.Context, cl client.Client, job *batchv1.Job, secret *corev1.Secret) error {
	if secret == nil {
		return nil
	}
	secret.Namespace = job.Namespace
	secret.OwnerReferences = []metav1.OwnerReference{{APIVersion: "batch/v1", Kind: "Job", Name: job.Name, UID: job.UID}}
	if err := cl.Create(ctx, secret); err != nil {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err := cl.Delete(cleanup, job, client.Preconditions{UID: &job.UID}); err != nil {
			return errors.New("failed to create kubeconfig Secret and remove pending Job")
		}
		return errors.New("failed to create kubeconfig Secret")
	}
	return nil
}
