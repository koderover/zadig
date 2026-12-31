package jobcontroller

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	batchv1 "k8s.io/api/batch/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/setting"
)

type kubeConfigTestClient struct {
	client.Client
	createErr, patchErr, deleteErr error
	patch                          string
	deleted                        client.Object
}

func (c *kubeConfigTestClient) Create(ctx context.Context, obj client.Object, opts ...client.CreateOption) error {
	return c.createErr
}
func (c *kubeConfigTestClient) Patch(ctx context.Context, obj client.Object, p client.Patch, opts ...client.PatchOption) error {
	if c.patchErr != nil {
		return c.patchErr
	}
	raw, err := p.Data(obj)
	c.patch = string(raw)
	return err
}
func (c *kubeConfigTestClient) Delete(ctx context.Context, obj client.Object, opts ...client.DeleteOption) error {
	c.deleted = obj
	return c.deleteErr
}

func TestKubeConfigJob(t *testing.T) {
	j := &batchv1.Job{ObjectMeta: metav1.ObjectMeta{Name: "job", UID: "uid"}}
	pod := &j.Spec.Template.Spec
	pod.InitContainers = []corev1.Container{{Command: []string{"/bin/sh", "-c", "cp /app/* /executor"}}}
	cluster := &commonmodels.K8SCluster{KubeConfig: "sensitive credential"}
	for _, typ := range []string{"", setting.AgentClusterType} {
		cluster.Type = typ
		secret, err := prepareJobKubeConfig(j, cluster)
		require.NoError(t, err)
		require.Nil(t, secret)
		require.Empty(t, pod.Volumes)
	}
	cluster.Type = setting.KubeConfigClusterType
	secret, err := prepareJobKubeConfig(j, cluster)
	require.NoError(t, err)
	require.Zero(t, *j.Spec.Parallelism)
	require.Equal(t, cluster.KubeConfig, string(secret.Data["config"]))
	j.Namespace = "test"
	require.Equal(t, secret.Name, pod.Volumes[0].Secret.SecretName)
	require.True(t, pod.InitContainers[0].VolumeMounts[0].ReadOnly)
	raw, err := json.Marshal(j)
	require.NoError(t, err)
	require.NotContains(t, string(raw), cluster.KubeConfig)
	cl := &kubeConfigTestClient{}
	require.NoError(t, createJobKubeConfig(t.Context(), cl, j, secret))
	require.Equal(t, j.Namespace, secret.Namespace)
	require.Equal(t, j.UID, secret.OwnerReferences[0].UID)
	require.Contains(t, cl.patch, `"path":"/metadata/uid"`)
	require.Contains(t, cl.patch, `"path":"/spec/parallelism","value":1`)
	cl.patchErr = errors.New("patch failed")
	require.ErrorIs(t, createJobKubeConfig(t.Context(), cl, j, secret), cl.patchErr)
	require.Same(t, j, cl.deleted)
	cl.deleted = nil
	cl.createErr = errors.New(cluster.KubeConfig)
	cl.deleteErr = errors.New("delete denied")
	err = createJobKubeConfig(t.Context(), cl, j, secret)
	require.ErrorIs(t, err, cl.createErr)
	require.ErrorIs(t, err, cl.deleteErr)
	require.ErrorContains(t, err, "delete denied")
	require.NotContains(t, err.Error(), cluster.KubeConfig)
	require.Same(t, j, cl.deleted)
}
