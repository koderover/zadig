package service

import (
	"context"

	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
	"github.com/koderover/zadig/v2/pkg/tool/log"
)

// LoadAIInsightBaseline 读取统计使用的人工基准，测试可替换。
var LoadAIInsightBaseline = func(ctx context.Context) (*commonmodels.AIInsightBaseline, error) {
	return commonrepo.NewSystemSettingColl().GetAIInsightBaseline(ctx)
}

func GetAIInsightBaseline(ctx context.Context) (*commonmodels.AIInsightBaseline, error) {
	baseline, err := LoadAIInsightBaseline(ctx)
	if err != nil {
		log.Errorf("读取人工基准配置失败: %v", err)
		return nil, e.NewWithDesc(e.ErrInternalError, "人工基准配置读取失败，请稍后重试")
	}
	return baseline, nil
}

func UpdateAIInsightBaseline(ctx context.Context, baseline *commonmodels.AIInsightBaseline) error {
	if err := baseline.Validate(); err != nil {
		return e.NewWithDesc(e.ErrInvalidParam, err.Error())
	}
	baseline.SortScenarios()
	if err := commonrepo.NewSystemSettingColl().UpdateAIInsightBaseline(ctx, baseline); err != nil {
		log.Errorf("保存人工基准配置失败: %v", err)
		return e.NewWithDesc(e.ErrInternalError, "人工基准配置保存失败，请稍后重试")
	}
	return nil
}
