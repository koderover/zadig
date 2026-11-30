/*
Copyright 2023 The KodeRover Authors.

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
	"fmt"
	"slices"

	"go.mongodb.org/mongo-driver/bson/primitive"

	"github.com/koderover/zadig/v2/pkg/tool/llm"
)

type LLMIntegration struct {
	ID           primitive.ObjectID `bson:"_id,omitempty"  json:"id"`
	Name         string             `bson:"name"           json:"name"`
	ProviderName llm.Provider       `bson:"provider_name"  json:"provider_name"`
	Protocol     llm.Protocol       `bson:"protocol"       json:"protocol"`
	Token        string             `bson:"token"          json:"token"`
	BaseURL      string             `bson:"base_url"       json:"base_url"`
	Model        string             `bson:"model"          json:"model"`
	EnableProxy  bool               `bson:"enable_proxy"   json:"enable_proxy"`
	IsDefault    bool               `bson:"is_default"     json:"is_default"`
	UpdatedBy    string             `bson:"updated_by"     json:"updated_by"`
	UpdateTime   int64              `bson:"update_time"    json:"update_time"`

	ReasoningEffortOptions []string `bson:"reasoning_effort_options" json:"reasoning_effort_options"`
	llm.ModelParameters    `bson:",inline"`
}

func (llm LLMIntegration) TableName() string {
	return "llm_integration"
}

func (m LLMIntegration) SupportsAIAssistant() bool {
	return (m.Protocol == "" || m.Protocol == llm.ProtocolOpenAI) &&
		m.ProviderName != llm.ProviderAzure && m.ProviderName != llm.ProviderAzureAD
}

// AvailableReasoningEffortOptions represents an unconfigured selection as an empty array.
func (m LLMIntegration) AvailableReasoningEffortOptions() []string {
	if m.ReasoningEffortOptions == nil {
		return []string{}
	}
	return m.ReasoningEffortOptions
}

func (m LLMIntegration) ValidateReasoningEffortOptions() error {
	supported := llm.ReasoningEfforts(m.Protocol)
	seen := make(map[string]bool, len(m.ReasoningEffortOptions))
	for _, effort := range m.ReasoningEffortOptions {
		if !slices.Contains(supported, effort) || seen[effort] {
			return fmt.Errorf("reasoning_effort_options 包含无效或重复的值 %q", effort)
		}
		seen[effort] = true
	}
	if len(m.ReasoningEffortOptions) > 0 && m.ReasoningEffort != "" && !slices.Contains(m.ReasoningEffortOptions, m.ReasoningEffort) {
		return fmt.Errorf("reasoning_effort 必须在 reasoning_effort_options 列表中")
	}
	return nil
}
