package service

import (
	"slices"
	"testing"

	"go.mongodb.org/mongo-driver/bson"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/tool/llm"
)

func TestIntegrationReasoningEffortsPreserveLegacyDefaultsAndExplicitLists(t *testing.T) {
	for _, configured := range [][]string{nil, {}, {"low", "high"}} {
		item := commonmodels.LLMIntegration{Protocol: llm.ProtocolOpenAI, ReasoningEfforts: configured}
		data, err := bson.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		var stored commonmodels.LLMIntegration
		if err := bson.Unmarshal(data, &stored); err != nil {
			t.Fatal(err)
		}
		if (stored.ReasoningEfforts == nil) != (configured == nil) || !slices.Equal(stored.ReasoningEfforts, configured) {
			t.Fatalf("BSON changed configured list %v to %v", configured, stored.ReasoningEfforts)
		}
		expected := configured
		if expected == nil {
			expected = llm.ReasoningEfforts(item.Protocol)
		}
		if !slices.Equal(stored.AvailableReasoningEfforts(), expected) {
			t.Fatalf("available efforts = %v, want %v", stored.AvailableReasoningEfforts(), expected)
		}
		update := commonmodels.LLMIntegration{}
		preserveLLMIntegrationFields(&update, &stored)
		if (update.ReasoningEfforts == nil) != (configured == nil) || !slices.Equal(update.ReasoningEfforts, configured) {
			t.Fatalf("omitted update lost configured efforts %v", configured)
		}
	}
	update := commonmodels.LLMIntegration{ReasoningEfforts: []string{}}
	preserveLLMIntegrationFields(&update, &commonmodels.LLMIntegration{ReasoningEfforts: []string{"low"}})
	if update.ReasoningEfforts == nil || len(update.ReasoningEfforts) != 0 {
		t.Fatal("an explicit empty list must replace previously configured efforts")
	}
}

func TestIntegrationRejectsInvalidReasoningEffortLists(t *testing.T) {
	for _, test := range []struct {
		efforts   []string
		preferred string
		wantError bool
	}{
		{[]string{"low", "high"}, "low", false},
		{[]string{"low", "low"}, "", true},
		{[]string{"minimal"}, "", true},
		{[]string{"low"}, "high", true},
		{[]string{}, "", false},
	} {
		item := commonmodels.LLMIntegration{Protocol: llm.ProtocolAnthropic,
			ReasoningEfforts: test.efforts, ModelParameters: llm.ModelParameters{ReasoningEffort: test.preferred}}
		if err := item.ValidateReasoningEfforts(); (err != nil) != test.wantError {
			t.Errorf("efforts %v, default %q: %v", test.efforts, test.preferred, err)
		}
	}
}
