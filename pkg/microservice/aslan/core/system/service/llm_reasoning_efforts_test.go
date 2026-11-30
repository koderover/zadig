package service

import (
	"slices"
	"testing"

	"go.mongodb.org/mongo-driver/bson"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/tool/llm"
)

func TestIntegrationReasoningEffortOptionsPreserveEmptyDefaultsAndExplicitLists(t *testing.T) {
	for _, configured := range [][]string{nil, {}, {"low", "high"}} {
		item := commonmodels.LLMIntegration{Protocol: llm.ProtocolOpenAI, ReasoningEffortOptions: configured}
		data, err := bson.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		var stored commonmodels.LLMIntegration
		if err := bson.Unmarshal(data, &stored); err != nil {
			t.Fatal(err)
		}
		if (stored.ReasoningEffortOptions == nil) != (configured == nil) || !slices.Equal(stored.ReasoningEffortOptions, configured) {
			t.Fatalf("BSON changed configured list %v to %v", configured, stored.ReasoningEffortOptions)
		}
		expected := configured
		if expected == nil {
			expected = []string{}
		}
		if got := stored.AvailableReasoningEffortOptions(); got == nil || !slices.Equal(got, expected) {
			t.Fatalf("available efforts = %v, want %v", stored.AvailableReasoningEffortOptions(), expected)
		}
		update := commonmodels.LLMIntegration{}
		preserveLLMIntegrationFields(&update, &stored)
		if (update.ReasoningEffortOptions == nil) != (configured == nil) || !slices.Equal(update.ReasoningEffortOptions, configured) {
			t.Fatalf("omitted update lost configured efforts %v", configured)
		}
	}
	update := commonmodels.LLMIntegration{ReasoningEffortOptions: []string{}}
	preserveLLMIntegrationFields(&update, &commonmodels.LLMIntegration{ReasoningEffortOptions: []string{"low"}})
	if update.ReasoningEffortOptions == nil || len(update.ReasoningEffortOptions) != 0 {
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
		{[]string{}, "high", false},
	} {
		item := commonmodels.LLMIntegration{Protocol: llm.ProtocolAnthropic,
			ReasoningEffortOptions: test.efforts, ModelParameters: llm.ModelParameters{ReasoningEffort: test.preferred}}
		if err := item.ValidateReasoningEffortOptions(); (err != nil) != test.wantError {
			t.Errorf("efforts %v, default %q: %v", test.efforts, test.preferred, err)
		}
	}
}
