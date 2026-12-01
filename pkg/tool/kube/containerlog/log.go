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

package containerlog

import (
	"context"
	"fmt"
	"io"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/koderover/zadig/v2/pkg/tool/log"
)

func GetContainerLogs(namespace, podName, containerName string, follow bool, tailLines int64, out io.Writer, clientset *kubernetes.Clientset) error {
	readCloser, err := GetContainerLogStream(context.TODO(), namespace, podName, containerName, follow, tailLines, nil, clientset)
	if err != nil {
		streamErr := err
		log.Warnf("Failed to get pod log from stream: %s. Try to get logs from pod object.", err)

		// For Serverless K8s, we may not be able to get logs from Pod in the Failed state, but we can configure
		// `container.terminationMessagePolicy=FallbackToLogsOnError` to get the latest exception information from the Pod Object.
		pod, err := clientset.CoreV1().Pods(namespace).Get(context.TODO(), podName, metav1.GetOptions{})
		if err != nil {
			return fmt.Errorf("failed to get pod %s in %s: %s", podName, namespace, err)
		}

		if containerName == "" && len(pod.Spec.Containers) == 1 {
			containerName = pod.Spec.Containers[0].Name
		}

		isInitContainer := false
		for _, container := range pod.Spec.InitContainers {
			if container.Name == containerName {
				isInitContainer = true
				break
			}
		}
		if pod.Status.Phase == corev1.PodUnknown || (pod.Status.Phase == corev1.PodPending && !isInitContainer) {
			return fmt.Errorf("phase of Pod %s in ns %s is %s", pod.Name, pod.Namespace, pod.Status.Phase)
		}

		for _, statuses := range [][]corev1.ContainerStatus{pod.Status.ContainerStatuses, pod.Status.InitContainerStatuses, pod.Status.EphemeralContainerStatuses} {
			for _, status := range statuses {
				if status.Name != containerName || status.State.Terminated == nil || status.State.Terminated.Message == "" {
					continue
				}
				_, err = io.WriteString(out, status.State.Terminated.Message)
				return err
			}
		}
		return streamErr
	}

	defer func() {
		_ = readCloser.Close()
	}()

	_, err = io.Copy(out, readCloser)
	return err
}

func GetContainerLogStream(ctx context.Context, namespace, podName, containerName string, follow bool, tailLines int64, sinceSeconds *int64, clientset *kubernetes.Clientset) (io.ReadCloser, error) {
	logOptions := &corev1.PodLogOptions{
		Container: containerName,
		Follow:    follow,
	}

	if tailLines > 0 {
		logOptions.TailLines = &tailLines
	}
	if sinceSeconds != nil && *sinceSeconds > 0 {
		logOptions.SinceSeconds = sinceSeconds
	}

	req := clientset.CoreV1().Pods(namespace).GetLogs(podName, logOptions)
	return req.Stream(ctx)
}
