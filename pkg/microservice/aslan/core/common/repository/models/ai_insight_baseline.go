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

package models

import "errors"

// AIInsightBaseline 是 AI 洞察报告估算节省人力使用的人工基准，Zadig AI 报告和 AI 审查分析共用。
type AIInsightBaseline struct {
	DayCost   float64                    `bson:"day_cost" json:"day_cost"`   // 企业平均人天成本，单位元，两份报告共用
	Assistant AIInsightAssistantBaseline `bson:"assistant" json:"assistant"` // Zadig AI 报告的人工基准
	AIReview  AIInsightReviewBaseline    `bson:"ai_review" json:"ai_review"` // AI 审查分析的人工基准
}

type AIInsightAssistantBaseline struct {
	Scenarios []AIInsightScenarioBaseline `bson:"scenarios" json:"scenarios"` // 固定四个场景，顺序为故障排查、发布辅助、实施辅助、巡检诊断
}

type AIInsightScenarioBaseline struct {
	Category        string  `bson:"category" json:"category"`                 // 场景，对应 Skill 分类
	ManualMinutes   float64 `bson:"manual_minutes" json:"manual_minutes"`     // 完全人工单次任务耗时，单位分钟
	AssistedMinutes float64 `bson:"assisted_minutes" json:"assisted_minutes"` // AI 辅助后人工单次任务耗时，单位分钟，包含人工阅读 AI 建议并确认采纳的时间
}

type AIInsightReviewBaseline struct {
	ManualMinutesPerLine   float64 `bson:"manual_minutes_per_line" json:"manual_minutes_per_line"`     // 完全人工平均每行审查耗时，单位分钟
	AssistedMinutesPerLine float64 `bson:"assisted_minutes_per_line" json:"assisted_minutes_per_line"` // AI 辅助后人工平均每行审查耗时，单位分钟，包含人工阅读 AI 建议并确认采纳的时间
}

// AIInsightScenarioCategories 是参与节省人力估算的 Skill 分类，也是配置的返回顺序。
var AIInsightScenarioCategories = []string{"故障排查", "发布辅助", "实施辅助", "巡检诊断"}

func DefaultAIInsightBaseline() *AIInsightBaseline {
	return &AIInsightBaseline{
		DayCost: 1500,
		Assistant: AIInsightAssistantBaseline{Scenarios: []AIInsightScenarioBaseline{
			{Category: "故障排查", ManualMinutes: 30, AssistedMinutes: 10},
			{Category: "发布辅助", ManualMinutes: 20, AssistedMinutes: 6},
			{Category: "实施辅助", ManualMinutes: 40, AssistedMinutes: 12},
			{Category: "巡检诊断", ManualMinutes: 15, AssistedMinutes: 5},
		}},
		AIReview: AIInsightReviewBaseline{ManualMinutesPerLine: 3, AssistedMinutesPerLine: 0.2},
	}
}

// SortScenarios 把场景按固定顺序排列，保存前调用，读取时直接按此顺序返回。需先通过 Validate。
func (b *AIInsightBaseline) SortScenarios() {
	saved := make(map[string]AIInsightScenarioBaseline, len(b.Assistant.Scenarios))
	for _, scenario := range b.Assistant.Scenarios {
		saved[scenario.Category] = scenario
	}
	b.Assistant.Scenarios = b.Assistant.Scenarios[:0]
	for _, category := range AIInsightScenarioCategories {
		b.Assistant.Scenarios = append(b.Assistant.Scenarios, saved[category])
	}
}

func (b *AIInsightBaseline) Validate() error {
	if b.DayCost < 0 || b.AIReview.ManualMinutesPerLine < 0 || b.AIReview.AssistedMinutesPerLine < 0 {
		return errors.New("耗时和人天成本不能小于 0")
	}
	if len(b.Assistant.Scenarios) != len(AIInsightScenarioCategories) {
		return errors.New("场景必须包含故障排查、发布辅助、实施辅助、巡检诊断且不能重复")
	}
	allowed := make(map[string]bool, len(AIInsightScenarioCategories))
	for _, category := range AIInsightScenarioCategories {
		allowed[category] = true
	}
	for _, scenario := range b.Assistant.Scenarios {
		if !allowed[scenario.Category] {
			return errors.New("场景必须包含故障排查、发布辅助、实施辅助、巡检诊断且不能重复")
		}
		allowed[scenario.Category] = false
		if scenario.ManualMinutes < 0 || scenario.AssistedMinutes < 0 {
			return errors.New("耗时和人天成本不能小于 0")
		}
		if scenario.AssistedMinutes > scenario.ManualMinutes {
			return errors.New("AI 辅助后人工单次任务耗时不能高于完全人工单次任务耗时")
		}
	}
	if b.AIReview.AssistedMinutesPerLine > b.AIReview.ManualMinutesPerLine {
		return errors.New("AI 辅助后人工审查耗时不能高于完全人工审查耗时")
	}
	return nil
}

// ScenarioSavedMinutes 返回场景单次任务节省的分钟数，非负由写入时的 Validate 保证；不参与估算的分类返回 false。
func (b *AIInsightBaseline) ScenarioSavedMinutes(category string) (float64, bool) {
	for _, scenario := range b.Assistant.Scenarios {
		if scenario.Category == category {
			return scenario.ManualMinutes - scenario.AssistedMinutes, true
		}
	}
	return 0, false
}

// ReviewSavedMinutesPerLine 返回每行审查节省的分钟数，非负由写入时的 Validate 保证。
func (b *AIInsightBaseline) ReviewSavedMinutesPerLine() float64 {
	return b.AIReview.ManualMinutesPerLine - b.AIReview.AssistedMinutesPerLine
}
