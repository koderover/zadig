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

package registries

import (
	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/aws/aws-sdk-go/aws/session"
	"github.com/aws/aws-sdk-go/service/ecr"
)

// NewECRClient creates an ECR client.
// When useIAMRole is true, no static credential is set and the SDK default credential chain is used,
// which covers IRSA (web identity) and EKS Pod Identity (container credentials).
func NewECRClient(region, ak, sk string, useIAMRole bool) (*ecr.ECR, error) {
	sess, err := session.NewSession(newECRConfig(region, ak, sk, useIAMRole))
	if err != nil {
		return nil, err
	}
	return ecr.New(sess), nil
}

func newECRConfig(region, ak, sk string, useIAMRole bool) *aws.Config {
	cfg := &aws.Config{Region: aws.String(region)}
	if !useIAMRole {
		cfg.Credentials = credentials.NewStaticCredentials(ak, sk, "")
	}
	return cfg
}
