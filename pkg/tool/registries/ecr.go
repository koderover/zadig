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
	"errors"
	"os"
	"sync"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/credentials"
	"github.com/aws/aws-sdk-go/aws/credentials/stscreds"
	"github.com/aws/aws-sdk-go/aws/defaults"
	"github.com/aws/aws-sdk-go/aws/session"
	"github.com/aws/aws-sdk-go/service/ecr"
)

const (
	// set by the EKS pod identity webhook for IRSA
	envRoleARN              = "AWS_ROLE_ARN"
	envWebIdentityTokenFile = "AWS_WEB_IDENTITY_TOKEN_FILE"
	envRoleSessionName      = "AWS_ROLE_SESSION_NAME"
	// set by the EKS Pod Identity agent
	envContainerCredentialsFullURI = "AWS_CONTAINER_CREDENTIALS_FULL_URI"
)

var (
	iamRoleCredsMu sync.Mutex
	iamRoleCreds   *credentials.Credentials
)

// NewECRClient creates an ECR client.
// When useIAMRole is true, only the IAM role credential of aslan itself is used, which is IRSA (web identity)
// or EKS Pod Identity. Long-term credentials such as AWS_ACCESS_KEY_ID or a shared credentials file are never used.
func NewECRClient(region, ak, sk string, useIAMRole bool) (*ecr.ECR, error) {
	cfg := &aws.Config{Region: aws.String(region)}
	if useIAMRole {
		creds, err := getIAMRoleCredentials(region)
		if err != nil {
			return nil, err
		}
		cfg.Credentials = creds
	} else {
		cfg.Credentials = credentials.NewStaticCredentials(ak, sk, "")
	}

	sess, err := session.NewSession(cfg)
	if err != nil {
		return nil, err
	}
	return ecr.New(sess), nil
}

// getIAMRoleCredentials returns the cached IAM role credential of aslan, the credential refreshes itself when it expires.
func getIAMRoleCredentials(region string) (*credentials.Credentials, error) {
	iamRoleCredsMu.Lock()
	defer iamRoleCredsMu.Unlock()

	if iamRoleCreds != nil {
		return iamRoleCreds, nil
	}
	creds, err := newIAMRoleCredentials(region)
	if err != nil {
		return nil, err
	}
	iamRoleCreds = creds
	return creds, nil
}

// newIAMRoleCredentials constructs refreshable IRSA or EKS Pod Identity credentials from environment variables.
// Caching is handled by getIAMRoleCredentials.
func newIAMRoleCredentials(region string) (*credentials.Credentials, error) {
	if roleARN, tokenFile := os.Getenv(envRoleARN), os.Getenv(envWebIdentityTokenFile); roleARN != "" && tokenFile != "" {
		if envRegion := os.Getenv("AWS_REGION"); envRegion != "" {
			region = envRegion
		}
		// the STS AssumeRoleWithWebIdentity request is not signed, so no credential is needed here
		sess, err := session.NewSession(&aws.Config{Region: aws.String(region), Credentials: credentials.AnonymousCredentials})
		if err != nil {
			return nil, err
		}
		return stscreds.NewWebIdentityCredentials(sess, roleARN, os.Getenv(envRoleSessionName), tokenFile), nil
	}

	if os.Getenv(envContainerCredentialsFullURI) != "" {
		cfg := defaults.Config()
		return credentials.NewCredentials(defaults.RemoteCredProvider(*cfg, defaults.Handlers())), nil
	}

	return nil, errors.New("no IAM role credential found for aslan, configure IRSA or EKS Pod Identity for its service account")
}
