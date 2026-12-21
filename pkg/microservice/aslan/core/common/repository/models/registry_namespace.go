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

package models

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	"github.com/koderover/zadig/v2/pkg/shared/client/plutusenterprise"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
)

type RegistryNamespace struct {
	ID          primitive.ObjectID `bson:"_id,omitempty"               json:"id,omitempty"`
	RegAddr     string             `bson:"reg_addr"                    json:"reg_addr"`
	RegType     string             `bson:"reg_type"                    json:"reg_type"`
	RegProvider string             `bson:"reg_provider"                json:"reg_provider"`
	IsDefault   bool               `bson:"is_default"                  json:"is_default"`
	Projects    []string           `bson:"projects"                    json:"projects"`
	// Namespace is NOT a required field, this could be empty when the registry is AWS ECR or so.
	// use with CAUTION !!!!
	Namespace string `bson:"namespace,omitempty"         json:"namespace,omitempty"`
	AccessKey string `bson:"access_key"                  json:"access_key"`
	SecretKey string `bson:"secret_key"                  json:"secret_key"`
	Region    string `bson:"region,omitempty"            json:"region,omitempty"`
	// AuthType is how zadig authenticates with the registry, empty means access_key.
	// iam_role is only supported by ECR, and the access key and secret key are not used.
	// No bson omitempty, so that an update with empty auth_type switches the registry back to access_key.
	AuthType   string `bson:"auth_type"                   json:"auth_type,omitempty"`
	UpdateTime int64  `bson:"update_time"                 json:"update_time"`
	UpdateBy   string `bson:"update_by"                   json:"update_by"`

	AdvancedSetting *RegistryAdvancedSetting `bson:"advanced_setting" json:"advanced_setting"`
}

type RegistryAdvancedSetting struct {
	// indicator to make sure if the advanced has been modified
	// This is solely a field for frontend display and not used anywhere else in the backend system
	// TODO: whether this field should exist needs a discussion
	Modified bool `bson:"modified" json:"modified"`
	// New field since v1.11 to support self-signed TLS certificate
	TLSEnabled bool   `bson:"enable_tls" json:"enable_tls"`
	TLSCert    string `bson:"tls_cert" json:"tls_cert"`
}

func (ns *RegistryNamespace) Validate() error {
	if ns.RegAddr == "" {
		return errors.New("empty reg_addr")
	}

	if ns.RegProvider == "" {
		return errors.New("empty reg_provider")
	}

	// if the registry type is aws ECR, then the RegAddr is the registry's full
	if ns.Namespace == "" && ns.RegProvider != config.RegistryTypeAWS {
		return errors.New("empty namespace")
	}

	return ns.ValidateAuth()
}

func (ns *RegistryNamespace) HasCredentials() bool {
	return ns.AccessKey != "" && ns.SecretKey != ""
}

// ValidateAuth checks the auth type and the credential it requires.
func (ns *RegistryNamespace) ValidateAuth() error {
	switch ns.AuthType {
	case "", config.RegistryAuthTypeAccessKey:
		if ns.RegProvider == config.RegistryTypeAWS && !ns.HasCredentials() {
			return errors.New("access_key and secret_key are required for ECR with access_key auth type")
		}
		if ns.RegProvider == config.RegistryTypeSWR && !ns.HasCredentials() {
			return fmt.Errorf("access_key and secret_key are required for %s", ns.RegProvider)
		}
		if !ns.HasCredentials() && (ns.AccessKey != "" || ns.SecretKey != "") {
			return errors.New("access_key and secret_key must be provided together")
		}
	case config.RegistryAuthTypeIAMRole:
		if ns.RegProvider != config.RegistryTypeAWS {
			return errors.New("iam_role auth type is only supported by ECR")
		}
	default:
		return fmt.Errorf("unsupported auth_type: %s", ns.AuthType)
	}

	return nil
}

// UseIAMRole returns whether the registry uses the IAM role of aslan instead of the access key.
func (ns *RegistryNamespace) UseIAMRole() bool {
	return ns.RegProvider == config.RegistryTypeAWS && ns.AuthType == config.RegistryAuthTypeIAMRole
}

func (ns *RegistryNamespace) GetRegistryAddress() (string, error) {
	u, err := url.Parse(ns.RegAddr)
	if err != nil {
		return "", fmt.Errorf("failed to parse registry address, error: %s", err)
	}
	if len(u.Scheme) > 0 {
		return strings.TrimPrefix(ns.RegAddr, fmt.Sprintf("%s://", u.Scheme)), nil
	}
	return ns.RegAddr, nil
}

func (args *RegistryNamespace) LicenseValidate() error {
	licenseStatus, err := plutusenterprise.New().CheckZadigXLicenseStatus()
	if err != nil {
		return fmt.Errorf("failed to validate zadig license status, error: %s", err)
	}
	if args.RegProvider == config.RegistryProviderACREnterprise ||
		args.RegProvider == config.RegistryProviderTCREnterprise ||
		args.RegProvider == config.RegistryProviderECR ||
		args.RegProvider == config.RegistryProviderJFrog {
		if !((licenseStatus.Type == plutusenterprise.ZadigSystemTypeProfessional ||
			licenseStatus.Type == plutusenterprise.ZadigSystemTypeEnterprise) &&
			licenseStatus.Status == plutusenterprise.ZadigXLicenseStatusNormal) {
			return e.ErrLicenseInvalid.AddDesc("")
		}
	}
	return nil
}

func (RegistryNamespace) TableName() string {
	return "registry_namespace"
}
