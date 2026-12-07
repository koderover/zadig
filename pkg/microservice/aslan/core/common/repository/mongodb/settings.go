/*
Copyright 2022 The KodeRover Authors.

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

package mongodb

import (
	"context"
	"time"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	"github.com/koderover/zadig/v2/pkg/config"
	aslanConfig "github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/setting"
	mongotool "github.com/koderover/zadig/v2/pkg/tool/mongo"
	"github.com/koderover/zadig/v2/pkg/types"
)

type SystemSettingColl struct {
	*mongo.Collection

	coll string
}

func NewSystemSettingColl() *SystemSettingColl {
	name := models.SystemSetting{}.TableName()
	return &SystemSettingColl{Collection: mongotool.Database(config.MongoDatabase()).Collection(name), coll: name}
}

func (c *SystemSettingColl) GetCollectionName() string {
	return c.coll
}

func (c *SystemSettingColl) EnsureIndex(ctx context.Context) error {
	return nil
}

func (c *SystemSettingColl) Get() (*models.SystemSetting, error) {
	query := bson.M{}
	resp := &models.SystemSetting{}

	err := c.FindOne(context.TODO(), query).Decode(resp)
	if resp.WorkflowTaskListRefreshInterval <= 0 {
		resp.WorkflowTaskListRefreshInterval = models.DefaultWorkflowTaskListRefreshInterval
	}
	return resp, err
}

func (c *SystemSettingColl) GetByID() (*models.SystemSetting, error) {
	objectID, err := primitive.ObjectIDFromHex(setting.LocalClusterID)
	if err != nil {
		return nil, err
	}

	query := bson.M{"_id": objectID}
	resp := &models.SystemSetting{}

	err = c.FindOne(context.TODO(), query).Decode(resp)
	if resp.WorkflowTaskListRefreshInterval <= 0 {
		resp.WorkflowTaskListRefreshInterval = models.DefaultWorkflowTaskListRefreshInterval
	}
	return resp, err
}

func (c *SystemSettingColl) UpdateDefaultLoginSetting(defaultLogin string) error {
	id, _ := primitive.ObjectIDFromHex(setting.LocalClusterID)
	change := bson.M{"$set": bson.M{
		"default_login": defaultLogin,
	}}
	query := bson.M{"_id": id}
	_, err := c.UpdateOne(context.TODO(), query, change)
	return err
}

func (c *SystemSettingColl) UpdateConcurrencySetting(workflowConcurrency, buildConcurrency int64) error {
	id, _ := primitive.ObjectIDFromHex(setting.LocalClusterID)
	change := bson.M{"$set": bson.M{
		"workflow_concurrency": workflowConcurrency,
		"build_concurrency":    buildConcurrency,
	}}
	query := bson.M{"_id": id}
	_, err := c.UpdateOne(context.TODO(), query, change)
	return err
}

func (c *SystemSettingColl) UpdateSecuritySetting(tokenExpirationTime int64, mfaEnabled bool) error {
	id, _ := primitive.ObjectIDFromHex(setting.LocalClusterID)
	change := bson.M{"$set": bson.M{
		"security.token_expiration_time": tokenExpirationTime,
		"security.mfa_enabled":           mfaEnabled,
	}}
	query := bson.M{"_id": id}
	_, err := c.UpdateOne(context.TODO(), query, change)
	return err
}

func (c *SystemSettingColl) UpdatePrivacySetting(improvementPlan bool) error {
	id, _ := primitive.ObjectIDFromHex(setting.LocalClusterID)
	change := bson.M{"$set": bson.M{
		"privacy.improvement_plan": improvementPlan,
	}}
	query := bson.M{"_id": id}
	_, err := c.UpdateOne(context.TODO(), query, change)
	return err
}

func (c *SystemSettingColl) InitSystemSettings() error {
	_, err := c.Get()
	// if we didn't find anything
	if err != nil {
		return c.CreateOrUpdate(setting.LocalClusterID, &models.SystemSetting{
			WorkflowTaskListRefreshInterval: models.DefaultWorkflowTaskListRefreshInterval,
			WorkflowConcurrency:             2,
			BuildConcurrency:                5,
			DefaultLogin:                    setting.DefaultLoginLocal,
			Theme: &models.Theme{
				ThemeType: aslanConfig.DEFAULT_THEME,
				CustomTheme: &models.CustomTheme{
					BorderGray:               "#d2d7dc",
					FontGray:                 "#888888",
					FontLightGray:            "#a0a0a0",
					ThemeColor:               "#0066ff",
					ThemeBorderColor:         "#66bbff",
					ThemeBackgroundColor:     "#eeeeff",
					ThemeLightColor:          "#66bbff",
					BackgroundColor:          "#e5e5e5",
					GlobalBackgroundColor:    "#ffffff",
					Success:                  "#67c23a",
					Danger:                   "#f56c6c",
					Warning:                  "#e6a23c",
					Info:                     "#909399",
					Primary:                  "#0066ff",
					WarningLight:             "#cdb62c",
					NotRunning:               "#303133",
					PrimaryColor:             "#000",
					SecondaryColor:           "#888888",
					SidebarBg:                "#f5f7fa",
					SidebarActiveColor:       "#0066ff12",
					ProjectItemIconColor:     "#0066ff",
					ProjectNameColor:         "#121212",
					TableCellBackgroundColor: "#eaeaea",
					LinkColor:                "#0066ff",
				},
			},
			Privacy:  &models.PrivacySettings{ImprovementPlan: true},
			Security: &models.SecuritySettings{TokenExpirationTime: 24, MFAEnabled: false},
		})
	}
	return nil
}

func (c *SystemSettingColl) CreateOrUpdate(id string, args *models.SystemSetting) error {
	var objectID primitive.ObjectID
	if id != "" {
		objectID, _ = primitive.ObjectIDFromHex(id)
	} else {
		objectID = primitive.NewObjectID()
	}

	args.UpdateTime = time.Now().Unix()

	query := bson.M{"_id": objectID}
	change := bson.M{"$set": args}
	_, err := c.UpdateOne(context.TODO(), query, change, options.Update().SetUpsert(true))
	return err
}

func (c *SystemSettingColl) UpdateTheme(theme *models.Theme) error {
	id, _ := primitive.ObjectIDFromHex(setting.LocalClusterID)
	query := bson.M{"_id": id}

	var change bson.M
	if theme.ThemeType != aslanConfig.CUSTOME_THEME {
		change = bson.M{"$set": bson.M{"theme.theme_type": theme.ThemeType}}
	} else {
		change = bson.M{"$set": bson.M{"theme": theme}}
	}

	_, err := c.UpdateOne(context.TODO(), query, change)
	return err
}

func (c *SystemSettingColl) UpdateLanguage(language string) error {
	id, _ := primitive.ObjectIDFromHex(setting.LocalClusterID)
	query := bson.M{"_id": id}

	change := bson.M{"$set": bson.M{"language": language}}

	_, err := c.UpdateOne(context.TODO(), query, change)
	return err
}

func (c *SystemSettingColl) UpdateServerURL(serverURL string) error {
	id, _ := primitive.ObjectIDFromHex(setting.LocalClusterID)
	change := bson.M{"$set": bson.M{
		"server_url": serverURL,
	}}
	query := bson.M{"_id": id}
	_, err := c.UpdateOne(context.TODO(), query, change)
	return err
}

func (c *SystemSettingColl) InitDindTLSCertsIfNeeded(certs *models.DindTLSCerts) (bool, error) {
	id, _ := primitive.ObjectIDFromHex(setting.LocalClusterID)
	query := bson.M{
		"_id": id,
		"$or": []bson.M{
			{"dind_tls_certs": bson.M{"$exists": false}},
			{"dind_tls_certs": nil},
		},
	}
	change := bson.M{"$set": bson.M{
		"dind_tls_certs": certs,
		"update_time":    time.Now().Unix(),
	}}
	result, err := c.UpdateOne(context.TODO(), query, change)
	if err != nil {
		return false, err
	}
	return result.ModifiedCount > 0, nil
}

func (c *SystemSettingColl) UpdateReleasePlanHookSetting(hookSetting *models.ReleasePlanHookSettings) error {
	id, _ := primitive.ObjectIDFromHex(setting.LocalClusterID)
	query := bson.M{"_id": id}

	change := bson.M{"$set": bson.M{"release_plan_hook": hookSetting}}

	_, err := c.UpdateOne(context.TODO(), query, change)
	return err
}

func (c *SystemSettingColl) GetReleasePlanHookSetting() (*models.ReleasePlanHookSettings, error) {
	query := bson.M{}
	resp := &models.SystemSetting{}

	err := c.FindOne(context.TODO(), query).Decode(resp)
	if err != nil {
		return nil, err
	}

	if resp.ReleasePlanHook == nil {
		return &models.ReleasePlanHookSettings{
			Enable:       false,
			CustomFields: []*models.ReleasePlanCustomFieldDefinition{},
		}, nil
	}
	if resp.ReleasePlanHook.CustomFields == nil {
		resp.ReleasePlanHook.CustomFields = []*models.ReleasePlanCustomFieldDefinition{}
	}

	return resp.ReleasePlanHook, nil
}

func (c *SystemSettingColl) UpdateWorkflowHookSetting(hookSetting *models.WorkflowHookSettings) error {
	id, _ := primitive.ObjectIDFromHex(setting.LocalClusterID)
	query := bson.M{"_id": id}

	change := bson.M{"$set": bson.M{"workflow_hook": hookSetting}}

	_, err := c.UpdateOne(context.TODO(), query, change)
	return err
}

func (c *SystemSettingColl) GetWorkflowHookSetting() (*models.WorkflowHookSettings, error) {
	query := bson.M{}
	resp := &models.SystemSetting{}

	err := c.FindOne(context.TODO(), query).Decode(resp)
	if err != nil {
		if err == mongo.ErrNoDocuments {
			return &models.WorkflowHookSettings{
				Enable: false,
			}, nil
		}
		return nil, err
	}

	if resp.WorkflowHook == nil {
		return &models.WorkflowHookSettings{
			Enable: false,
		}, nil
	}

	return resp.WorkflowHook, nil
}

func (c *SystemSettingColl) GetAIReviewConfig() (*models.AIReviewConfig, error) {
	query := bson.M{}
	resp := &models.SystemSetting{}

	err := c.FindOne(context.TODO(), query).Decode(resp)
	if err != nil {
		if err == mongo.ErrNoDocuments {
			return &models.AIReviewConfig{
				LLMIntegrationID: "",
				IncludePaths:     []string{},
				ExcludePaths:     []string{},
				Rules:            []*models.ReviewRule{},
			}, nil
		}
		return nil, err
	}

	if resp.AIReviewConfig == nil {
		return &models.AIReviewConfig{
			LLMIntegrationID: "",
			IncludePaths:     []string{},
			ExcludePaths:     []string{},
			Rules:            []*models.ReviewRule{},
		}, nil
	}

	return resp.AIReviewConfig, nil
}

func (c *SystemSettingColl) UpdateAIReviewConfig(reviewConfig *models.AIReviewConfig) error {
	id, _ := primitive.ObjectIDFromHex(setting.LocalClusterID)
	query := bson.M{"_id": id}

	change := bson.M{"$set": bson.M{"ai_review_config": reviewConfig}}

	_, err := c.UpdateOne(context.TODO(), query, change)
	return err
}

func (c *SystemSettingColl) UpdateWorkflowTaskListRefreshInterval(interval int64) error {
	id, _ := primitive.ObjectIDFromHex(setting.LocalClusterID)
	query := bson.M{"_id": id}
	change := bson.M{"$set": bson.M{"workflow_task_list_refresh_interval": interval}}
	result, err := c.UpdateOne(context.TODO(), query, change)
	if err != nil {
		return err
	}
	if result.MatchedCount == 0 {
		return mongo.ErrNoDocuments
	}
	return nil
}

func (c *SystemSettingColl) GetAIAssistantConfig(ctx context.Context) (*types.AIAssistantConfig, error) {
	settings, err := c.getAIAssistantSettings(ctx)
	if err != nil {
		return nil, err
	}
	return settings.AIAssistantConfig, nil
}

func (c *SystemSettingColl) getAIAssistantSettings(ctx context.Context) (*models.SystemSetting, error) {
	id, err := primitive.ObjectIDFromHex(setting.LocalClusterID)
	if err != nil {
		return nil, err
	}
	var settings models.SystemSetting
	if err := c.FindOne(ctx, bson.M{"_id": id}).Decode(&settings); err != nil && err != mongo.ErrNoDocuments {
		return nil, err
	}
	if settings.AIAssistantConfig == nil {
		settings.AIAssistantConfig = &types.AIAssistantConfig{HistoryRetentionDays: 90}
	}
	if settings.AIAssistantConfig.HistoryRetentionDays == 0 {
		settings.AIAssistantConfig.HistoryRetentionDays = 90
	}
	*settings.AIAssistantConfig = settings.AIAssistantConfig.WithRunDefaults()
	return &settings, nil
}

func (c *SystemSettingColl) UpdateAIAssistantConfig(ctx context.Context, config *types.AIAssistantConfig) error {
	id, err := primitive.ObjectIDFromHex(setting.LocalClusterID)
	if err != nil {
		return err
	}
	_, err = c.UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{"ai_assistant_config": config}}, options.Update().SetUpsert(true))
	return err
}

// GetAIInsightBaseline 未保存过配置时返回推荐值。
func (c *SystemSettingColl) GetAIInsightBaseline(ctx context.Context) (*models.AIInsightBaseline, error) {
	id, err := primitive.ObjectIDFromHex(setting.LocalClusterID)
	if err != nil {
		return nil, err
	}
	var settings models.SystemSetting
	if err := c.FindOne(ctx, bson.M{"_id": id}).Decode(&settings); err != nil && err != mongo.ErrNoDocuments {
		return nil, err
	}
	if settings.AIInsightBaseline == nil {
		return models.DefaultAIInsightBaseline(), nil
	}
	return settings.AIInsightBaseline, nil
}

func (c *SystemSettingColl) UpdateAIInsightBaseline(ctx context.Context, baseline *models.AIInsightBaseline) error {
	id, err := primitive.ObjectIDFromHex(setting.LocalClusterID)
	if err != nil {
		return err
	}
	_, err = c.UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{"ai_insight_baseline": baseline}}, options.Update().SetUpsert(true))
	return err
}

func (c *SystemSettingColl) GetAIReleaseSpecialistConfig(ctx context.Context) (*models.AIReleaseSpecialistConfig, error) {
	id, err := primitive.ObjectIDFromHex(setting.LocalClusterID)
	if err != nil {
		return nil, err
	}
	var settings models.SystemSetting
	if err := c.FindOne(ctx, bson.M{"_id": id}).Decode(&settings); err != nil && err != mongo.ErrNoDocuments {
		return nil, err
	}
	if settings.AIReleaseSpecialistConfig == nil {
		return &models.AIReleaseSpecialistConfig{}, nil
	}
	return settings.AIReleaseSpecialistConfig, nil
}

func (c *SystemSettingColl) UpdateAIReleaseSpecialistConfig(ctx context.Context, config *models.AIReleaseSpecialistConfig) error {
	id, err := primitive.ObjectIDFromHex(setting.LocalClusterID)
	if err != nil {
		return err
	}
	_, err = c.UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{"ai_release_specialist_config": config}}, options.Update().SetUpsert(true))
	return err
}

func (c *SystemSettingColl) GetAIAuditConfig(ctx context.Context) (*models.AIAuditConfig, error) {
	id, err := primitive.ObjectIDFromHex(setting.LocalClusterID)
	if err != nil {
		return nil, err
	}
	var settings models.SystemSetting
	if err := c.FindOne(ctx, bson.M{"_id": id}).Decode(&settings); err != nil && err != mongo.ErrNoDocuments {
		return nil, err
	}
	if settings.AIAuditConfig == nil {
		return &models.AIAuditConfig{}, nil
	}
	return settings.AIAuditConfig, nil
}

func (c *SystemSettingColl) UpdateAIAuditConfig(ctx context.Context, config *models.AIAuditConfig) error {
	id, err := primitive.ObjectIDFromHex(setting.LocalClusterID)
	if err != nil {
		return err
	}
	_, err = c.UpdateOne(ctx, bson.M{"_id": id}, bson.M{"$set": bson.M{"ai_audit_config": config}}, options.Update().SetUpsert(true))
	return err
}
