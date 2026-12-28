/*
Copyright 2025 The KodeRover Authors.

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

package helm

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonutil "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/util"
	helmtool "github.com/koderover/zadig/v2/pkg/tool/helmclient"
	"gopkg.in/yaml.v3"
)

var helmOverrideVariableRegexp = regexp.MustCompile(config.VariableRegEx)

func GetValuesMapFromString(values string) (map[string]interface{}, error) {
	ret := make(map[string]interface{})
	err := yaml.Unmarshal([]byte(values), &ret)
	if err != nil {
		return nil, err
	}
	return ret, nil
}

func MergeHelmValues(oldVals, newVals map[string]interface{}) map[string]interface{} {
	result := make(map[string]interface{})

	for k, v := range oldVals {
		result[k] = v
	}

	for k, newVal := range newVals {
		if existingVal, exists := result[k]; exists {
			if existingMap, ok := existingVal.(map[string]interface{}); ok {
				if newMap, ok := newVal.(map[string]interface{}); ok {
					result[k] = MergeHelmValues(existingMap, newMap)
					continue
				}
			}
		}
		result[k] = newVal
	}
	return result
}

// MergeOverrideKVStrings merges Helm --set values by key. Values in overlay
// take precedence over values in base. This is used when a request only
// contains user-editable values: environment-persisted values must remain in
// the result when they are omitted from the request.
func MergeOverrideKVStrings(base, overlay string) (string, error) {
	merged := make([]*helmtool.KV, 0)
	upsert := func(kv *helmtool.KV) {
		if kv == nil || kv.Key == "" {
			return
		}
		for i := len(merged) - 1; i >= 0; i-- {
			if merged[i].Key == kv.Key {
				merged[i].Value = kv.Value
				return
			}
		}
		merged = append(merged, kv)
	}
	decode := func(values string) error {
		kvs := make([]*helmtool.KV, 0)
		if err := json.Unmarshal([]byte(values), &kvs); err != nil {
			return err
		}
		for _, kv := range kvs {
			upsert(kv)
		}
		return nil
	}

	if base != "" {
		if err := decode(base); err != nil {
			return "", err
		}
	}
	if overlay != "" {
		if err := decode(overlay); err != nil {
			return "", err
		}
	}
	if len(merged) == 0 {
		if overlay != "" {
			return overlay, nil
		}
		return base, nil
	}

	result, err := json.Marshal(merged)
	if err != nil {
		return "", err
	}
	return string(result), nil
}

// ServiceVariableConfigsForService returns the variable configs matching serviceName.
func ServiceVariableConfigsForService(serviceConfigs []*commonmodels.DeployServiceVariableConfig, serviceName string) []*commonmodels.DeployVariableConfig {
	var configs []*commonmodels.DeployVariableConfig
	for _, svcCfg := range serviceConfigs {
		if svcCfg == nil || svcCfg.ServiceName != serviceName {
			continue
		}
		configs = append(configs, svcCfg.VariableConfigs...)
	}
	return configs
}

func decodeOverrideKVString(origin string) ([]*helmtool.KV, error) {
	trimmed := strings.TrimSpace(origin)
	if trimmed == "" || trimmed == "null" {
		return nil, nil
	}
	var kvs []*helmtool.KV
	if err := json.Unmarshal([]byte(trimmed), &kvs); err != nil {
		return nil, err
	}
	return kvs, nil
}

// FilterRuntimeHelmOverrideKVs keeps only keys explicitly declared with
// source="runtime" in configs (excluding keys overridden by source="other").
// When configs declare no runtime keys, taskOrigin is ignored without decoding
// and "" is returned.
func FilterRuntimeHelmOverrideKVs(taskOrigin string, configs []*commonmodels.DeployVariableConfig) (string, error) {
	return buildHelmOverrideKVs(taskOrigin, configs, false)
}

// BuildWorkflowHelmOverrideKVPatch constructs the workflow override KV patch
// containing only allowed source="runtime" inputs from taskOrigin and
// source="other" expressions from configs (with "other" taking precedence).
// Returns "" when there are no overrides to apply.
func BuildWorkflowHelmOverrideKVPatch(taskOrigin string, configs []*commonmodels.DeployVariableConfig) (string, error) {
	return buildHelmOverrideKVs(taskOrigin, configs, true)
}

func buildHelmOverrideKVs(taskOrigin string, configs []*commonmodels.DeployVariableConfig, includeOther bool) (string, error) {
	runtimeKeys := make(map[string]struct{})
	otherKeys := make(map[string]struct{})
	otherConfigs := make([]*commonmodels.DeployVariableConfig, 0)
	for _, cfg := range configs {
		if cfg == nil || cfg.VariableKey == "" {
			continue
		}
		switch cfg.Source {
		case "runtime":
			runtimeKeys[cfg.VariableKey] = struct{}{}
		case "other":
			otherKeys[cfg.VariableKey] = struct{}{}
			if includeOther {
				otherConfigs = append(otherConfigs, cfg)
			}
		}
	}
	for k := range otherKeys {
		delete(runtimeKeys, k)
	}
	if len(runtimeKeys) == 0 && len(otherConfigs) == 0 {
		return "", nil
	}

	result := make([]*helmtool.KV, 0)
	upsert := func(kv *helmtool.KV) {
		for i := len(result) - 1; i >= 0; i-- {
			if result[i].Key == kv.Key {
				result[i].Value = kv.Value
				return
			}
		}
		result = append(result, &helmtool.KV{Key: kv.Key, Value: kv.Value})
	}

	if len(runtimeKeys) > 0 {
		inputKVs, err := decodeOverrideKVString(taskOrigin)
		if err != nil {
			return "", err
		}
		for _, kv := range inputKVs {
			if kv == nil || kv.Key == "" {
				continue
			}
			if _, ok := runtimeKeys[kv.Key]; ok {
				upsert(kv)
			}
		}
	}

	for _, cfg := range otherConfigs {
		upsert(&helmtool.KV{Key: cfg.VariableKey, Value: cfg.Value})
	}

	if len(result) == 0 {
		return "", nil
	}
	data, err := json.Marshal(result)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// RenderHelmOverrideKVs renders workflow variable expressions inside a
// JSON-encoded Helm override KV list as structured JSON values so quotes,
// backslashes, and newlines are safely encoded. When strict is true, any
// unresolved expression returns an error and leading/trailing newlines are
// trimmed to match job runtime variable rendering; when strict is false,
// unresolved expressions are preserved for later execution-time resolution.
func RenderHelmOverrideKVs(origin string, variables map[string]string, strict bool) (string, error) {
	trimmed := strings.TrimSpace(origin)
	if trimmed == "" || trimmed == "null" {
		return "", nil
	}
	var kvs []*helmtool.KV
	if err := json.Unmarshal([]byte(trimmed), &kvs); err != nil {
		return "", fmt.Errorf("failed to decode helm override values: %w", err)
	}

	normalizedVars := commonutil.WorkflowGlobalContextToKeyMap(variables)
	for _, kv := range kvs {
		if kv == nil {
			continue
		}
		value, ok := kv.Value.(string)
		if !ok {
			continue
		}
		unresolved := ""
		rendered := helmOverrideVariableRegexp.ReplaceAllStringFunc(value, func(ref string) string {
			key := strings.TrimSuffix(strings.TrimPrefix(ref, "{{."), "}}")
			resolved, exists := normalizedVars[key]
			if !exists {
				if strict {
					unresolved = ref
				}
				return ref
			}
			if strict {
				return strings.Trim(resolved, "\n")
			}
			return resolved
		})
		if unresolved != "" {
			return "", fmt.Errorf("unresolved helm override variable %s", unresolved)
		}
		kv.Value = rendered
	}

	rendered, err := json.Marshal(kvs)
	if err != nil {
		return "", fmt.Errorf("failed to encode helm override values: %w", err)
	}
	return string(rendered), nil
}
