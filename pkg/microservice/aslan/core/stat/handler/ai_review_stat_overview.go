package handler

import (
	"context"
	"math"
	"sort"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	feedbackmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	feedbackrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	statmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/stat/repository/models"
	statrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/stat/repository/mongodb"
	"github.com/koderover/zadig/v2/pkg/setting"
)

func aiReviewOverviewPipeline(start, end int64, scope aiReviewQueryScope) mongo.Pipeline {
	projection := bson.M{"_id": 0, "findings.severity": 1, "findings.category": 1, "findings.category_name": 1}
	for _, field := range []string{"project_display_name", "codehost_id", "repo_owner", "repo_name", "pr", "reviewed_at", "model", "usage", "duration_ms", "additions", "deletions", "changed_lines"} {
		projection[field] = 1
	}
	return mongo.Pipeline{
		{{Key: "$match", Value: aiReviewStatMatch(start, end, scope)}},
		{{Key: "$sort", Value: bson.D{{Key: "reviewed_at", Value: 1}}}},
		{{Key: "$project", Value: projection}},
	}
}

func loadAIReviewOverview(ctx context.Context, start, end int64, scope aiReviewQueryScope) (*aiReviewOverviewAggregate, error) {
	cursor, err := statrepo.NewAIReviewStatColl().Aggregate(ctx, aiReviewOverviewPipeline(start, end, scope), options.Aggregate().SetAllowDiskUse(true))
	if err != nil {
		return nil, err
	}
	defer cursor.Close(ctx)
	aggregate := newAIReviewOverviewAggregate(start, end)
	const batchSize = 200
	records := make([]statmodels.AIReviewStat, 0, batchSize)
	for cursor.Next(ctx) {
		var record statmodels.AIReviewStat
		if err := cursor.Decode(&record); err != nil {
			return nil, err
		}
		records = append(records, record)
		if len(records) == batchSize {
			if err := aggregate.addBatch(ctx, records); err != nil {
				return nil, err
			}
			clear(records)
			records = records[:0]
		}
	}
	if err := cursor.Err(); err != nil {
		return nil, err
	}
	if err := aggregate.addBatch(ctx, records); err != nil {
		return nil, err
	}
	return aggregate, nil
}

func (a *aiReviewOverviewAggregate) addBatch(ctx context.Context, records []statmodels.AIReviewStat) error {
	feedback := make(map[aiReviewPRKey]*feedbackmodels.AIReviewFeedback)
	filters := bson.A{}
	for _, record := range records {
		key := aiReviewKey(record)
		if _, seen := a.prs[key]; seen {
			continue
		}
		if _, seen := feedback[key]; seen {
			continue
		}
		// Keep missing feedback cached too, so later reports do not query it again.
		feedback[key] = nil
		filters = append(filters, bson.M{"codehost_id": record.CodehostID, "repo_owner": record.RepoOwner, "repo_name": record.RepoName, "pr": record.PR})
	}
	if len(filters) > 0 {
		projection := bson.M{"_id": 0, "codehost_id": 1, "repo_owner": 1, "repo_name": 1, "pr": 1, "provider": 1, "synced_at": 1, "up": 1, "down": 1, "inline_total": 1, "inline_resolved": 1, "resolution_synced_at": 1}
		cursor, err := feedbackrepo.NewAIReviewFeedbackColl().Find(ctx, bson.M{"$or": filters}, options.Find().SetProjection(projection))
		if err != nil {
			return err
		}
		defer cursor.Close(ctx)
		for cursor.Next(ctx) {
			var row feedbackmodels.AIReviewFeedback
			if err := cursor.Decode(&row); err != nil {
				return err
			}
			feedback[aiReviewPRKey{row.CodehostID, row.RepoOwner, row.RepoName, row.PR}] = &row
		}
		if err := cursor.Err(); err != nil {
			return err
		}
	}
	for _, record := range records {
		a.add(record, feedback[aiReviewKey(record)])
	}
	return nil
}

// loadAIReviewComparisonMetrics 返回上期指标和估算节省人力所需的修改行数。
func loadAIReviewComparisonMetrics(ctx context.Context, start, end int64, scope aiReviewQueryScope) (AIReviewStatsMetrics, aiReviewEffort, error) {
	group := bson.M{}
	pipeline := aiReviewPRMetricsPipeline(aiReviewStatMatch(start, end, scope), group, "comparison")
	pipeline = append(pipeline, aiReviewFeedbackMetricsPipeline()...)
	pipeline = append(pipeline, aiReviewSummaryMetricsPipeline(group, "comparison")...)
	pipeline = append(pipeline, bson.D{{Key: "$project", Value: bson.M{"_id": 0, "pr_count": 1, "resolution_rate": 1, "up_down_ratio": 1, "total_tokens": 1, "approval_rate": 1, "line_total": 1}}})
	cursor, err := statrepo.NewAIReviewStatColl().Aggregate(ctx, pipeline, options.Aggregate().SetAllowDiskUse(true))
	if err != nil {
		return AIReviewStatsMetrics{}, aiReviewEffort{}, err
	}
	defer cursor.Close(ctx)
	metrics := AIReviewStatsMetrics{UpDownRatio: aiReviewRatio(0, 1)}
	var effort aiReviewEffort
	if cursor.Next(ctx) {
		var row struct {
			LineTotal      float64  `bson:"line_total"`
			PRCount        int64    `bson:"pr_count"`
			ResolutionRate *float64 `bson:"resolution_rate"`
			UpDownRatio    *float64 `bson:"up_down_ratio"`
			ApprovalRate   *float64 `bson:"approval_rate"`
			TotalTokens    int64    `bson:"total_tokens"`
		}
		if err := cursor.Decode(&row); err != nil {
			return AIReviewStatsMetrics{}, aiReviewEffort{}, err
		}
		effort.Lines = row.LineTotal
		metrics.PRCount, metrics.ResolutionRate, metrics.UpDownRatio, metrics.ApprovalRate, metrics.TotalTokens = row.PRCount, row.ResolutionRate, row.UpDownRatio, row.ApprovalRate, row.TotalTokens
	}
	return metrics, effort, cursor.Err()
}

type aiReviewOverviewAggregate struct {
	metrics                        AIReviewStatsMetrics
	prs                            map[aiReviewPRKey]*feedbackmodels.AIReviewFeedback
	lines                          map[aiReviewPRKey]float64
	repos                          map[aiReviewRepoKey]bool
	severity                       map[string]int64
	problemTypes                   map[string]AIReviewStatsDistributionItem
	models                         map[string]AIReviewStatsModelUsage
	feedbackKnown, resolutionKnown bool
	durationMS                     int64
	start, end                     int64
	weekly                         []AIReviewStatsWeeklyTrend
	weeklyPRs                      []map[aiReviewPRKey]bool
	weeklyUnknown                  []bool
	projectDisplayName             string
}

const aiReviewWeek = int64(7 * 24 * 60 * 60)

func newAIReviewOverviewAggregate(start, end int64) *aiReviewOverviewAggregate {
	a := &aiReviewOverviewAggregate{
		metrics: AIReviewStatsMetrics{ModelUsage: []AIReviewStatsModelUsage{}},
		prs:     make(map[aiReviewPRKey]*feedbackmodels.AIReviewFeedback), lines: make(map[aiReviewPRKey]float64),
		repos: make(map[aiReviewRepoKey]bool), severity: make(map[string]int64),
		problemTypes: make(map[string]AIReviewStatsDistributionItem), models: make(map[string]AIReviewStatsModelUsage),
		feedbackKnown: true, resolutionKnown: true, start: start, end: end,
		weekly: []AIReviewStatsWeeklyTrend{},
	}
	for from := start; from < end; {
		to := from + min(aiReviewWeek, end-from)
		a.weekly = append(a.weekly, AIReviewStatsWeeklyTrend{StartTime: from, EndTime: to})
		from = to
	}
	a.weeklyPRs = make([]map[aiReviewPRKey]bool, len(a.weekly))
	a.weeklyUnknown = make([]bool, len(a.weekly))
	return a
}

func (a *aiReviewOverviewAggregate) add(record statmodels.AIReviewStat, feedback *feedbackmodels.AIReviewFeedback) {
	key := aiReviewKey(record)
	knownFeedback, seen := a.prs[key]
	if seen {
		feedback = knownFeedback
	}
	if a.projectDisplayName == "" {
		a.projectDisplayName = record.ProjectDisplayName
	}
	a.repos[aiReviewRepoKey{record.CodehostID, record.RepoOwner, record.RepoName}] = true
	a.metrics.PromptTokens += record.Usage.PromptTokens
	a.metrics.CompletionTokens += record.Usage.CompletionTokens
	a.metrics.TotalTokens += record.Usage.TotalTokens
	usage := a.models[record.Model]
	usage.Model = record.Model
	usage.PromptTokens += record.Usage.PromptTokens
	usage.CompletionTokens += record.Usage.CompletionTokens
	usage.TotalTokens += record.Usage.TotalTokens
	a.models[record.Model] = usage
	for _, finding := range record.Findings {
		addAIReviewFinding(&a.metrics, a.severity, a.problemTypes, finding)
	}
	if !seen {
		a.prs[key] = feedback
		if feedback == nil {
			a.feedbackKnown, a.resolutionKnown = false, false
		} else {
			if feedback.Provider == "" || (feedback.Provider == setting.SourceFromGithub && feedback.SyncedAt.IsZero()) {
				a.feedbackKnown = false
			}
			a.metrics.Up += int64(feedback.Up)
			a.metrics.Down += int64(feedback.Down)
			a.metrics.InlineTotal += int64(feedback.InlineTotal)
			a.metrics.InlineResolved += int64(feedback.InlineResolved)
			if feedback.ResolutionSyncedAt.IsZero() && feedback.InlineTotal > 0 {
				a.resolutionKnown = false
			} else {
				a.metrics.InlineUnresolved += int64(max(0, feedback.InlineTotal-feedback.InlineResolved))
			}
		}
	}
	a.addReviewEffort(record)
	if record.ReviewedAt < a.start || record.ReviewedAt >= a.end {
		return
	}
	bucket := (record.ReviewedAt - a.start) / aiReviewWeek
	if a.weeklyPRs[bucket] == nil {
		a.weeklyPRs[bucket] = make(map[aiReviewPRKey]bool)
	}
	if a.weeklyPRs[bucket][key] {
		return
	}
	a.weeklyPRs[bucket][key] = true
	item := &a.weekly[bucket]
	item.PRCount++
	if feedback == nil {
		a.weeklyUnknown[bucket] = true
		return
	}
	item.InlineTotal += int64(feedback.InlineTotal)
	item.InlineResolved += int64(feedback.InlineResolved)
	if feedback.InlineTotal > 0 && feedback.ResolutionSyncedAt.IsZero() {
		a.weeklyUnknown[bucket] = true
	}
}

// aiReviewEffort 是估算节省人力的输入：每个 PR 最近一次有效修改行数之和，以及全部审查的 AI 耗时。
type aiReviewEffort struct {
	Lines      float64
	DurationMS int64
}

// addReviewEffort 依赖记录按审查时间升序读取，同一 PR 后出现的有效修改行数覆盖之前的值。
func (a *aiReviewOverviewAggregate) addReviewEffort(record statmodels.AIReviewStat) {
	if record.DurationMS > 0 {
		a.durationMS += record.DurationMS
	}
	if lines, ok := aiReviewChangedLines(record); ok {
		a.lines[aiReviewKey(record)] = lines
	}
}

// aiReviewChangedLines 优先使用新增与删除行数之和，缺失时使用修改行数；任一值为负数视为无效。
func aiReviewChangedLines(record statmodels.AIReviewStat) (float64, bool) {
	if record.Additions != nil && record.Deletions != nil {
		if *record.Additions < 0 || *record.Deletions < 0 {
			return 0, false
		}
		return float64(*record.Additions) + float64(*record.Deletions), true
	}
	if record.ChangedLines != nil && *record.ChangedLines >= 0 {
		return float64(*record.ChangedLines), true
	}
	return 0, false
}

func (a *aiReviewOverviewAggregate) result() (AIReviewStatsMetrics, AIReviewStatsDistributions, int64, aiReviewEffort, []AIReviewStatsWeeklyTrend) {
	metrics := a.metrics
	metrics.PRCount = int64(len(a.prs))
	if a.resolutionKnown && metrics.InlineTotal > 0 {
		metrics.ResolutionRate = aiReviewRatio(metrics.InlineResolved, metrics.InlineTotal)
	}
	if a.feedbackKnown {
		ratio := math.Round(float64(metrics.Up)/float64(max(1, metrics.Down))*10) / 10
		metrics.UpDownRatio = &ratio
		metrics.ApprovalRate = aiReviewRatio(metrics.Up, max(1, metrics.Up+metrics.Down))
	}
	for _, usage := range a.models {
		metrics.ModelUsage = append(metrics.ModelUsage, usage)
	}
	sort.Slice(metrics.ModelUsage, func(i, j int) bool { return metrics.ModelUsage[i].Model < metrics.ModelUsage[j].Model })
	distributions := AIReviewStatsDistributions{Severities: []AIReviewStatsDistributionItem{}, ProblemTypes: []AIReviewStatsDistributionItem{}}
	for id, count := range a.severity {
		distributions.Severities = append(distributions.Severities, AIReviewStatsDistributionItem{ID: id, Name: id, Count: count})
	}
	for _, item := range a.problemTypes {
		distributions.ProblemTypes = append(distributions.ProblemTypes, item)
	}
	sort.Slice(distributions.Severities, func(i, j int) bool { return distributions.Severities[i].ID < distributions.Severities[j].ID })
	sort.Slice(distributions.ProblemTypes, func(i, j int) bool { return distributions.ProblemTypes[i].ID < distributions.ProblemTypes[j].ID })
	effort := aiReviewEffort{DurationMS: a.durationMS}
	for _, lines := range a.lines {
		effort.Lines += lines
	}
	for i := range a.weekly {
		if !a.weeklyUnknown[i] && a.weekly[i].InlineTotal > 0 {
			a.weekly[i].ResolutionRate = aiReviewRatio(a.weekly[i].InlineResolved, a.weekly[i].InlineTotal)
		}
	}
	return metrics, distributions, int64(len(a.repos)), effort, a.weekly
}
