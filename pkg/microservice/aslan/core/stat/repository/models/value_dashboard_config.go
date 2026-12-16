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

// ValueDashboardConfig 是价值大盘某一年的价值模型配置，每年一条。
type ValueDashboardConfig struct {
	Year       int         `bson:"year"        json:"year"`
	Config     ValueConfig `bson:"config"      json:"config"`
	UpdateBy   string      `bson:"update_by"   json:"update_by"`
	UpdateTime int64       `bson:"update_time" json:"update_time"`
}

func (ValueDashboardConfig) TableName() string {
	return "value_dashboard_config"
}

// ValueConfig 是价值模型配置，耗时的单位见各字段注释。
type ValueConfig struct {
	Delivery ValueDeliveryConfig `bson:"delivery" json:"delivery"`
	Incident ValueIncidentConfig `bson:"incident" json:"incident"`
	Resource ValueResourceConfig `bson:"resource" json:"resource"`
	Labor    ValueLaborConfig    `bson:"labor"    json:"labor"`
}

// ValuePair 是一项配置在引入 Zadig 前和当前的值。
type ValuePair struct {
	Before  float64 `bson:"before"  json:"before"`
	Current float64 `bson:"current" json:"current"`
}

type ValueDeliveryConfig struct {
	Build          ValuePair `bson:"build"           json:"build"`           // 构建平均耗时，分钟
	NonProdDeploy  ValuePair `bson:"non_prod_deploy" json:"non_prod_deploy"` // 非生产部署平均耗时，分钟
	Test           ValuePair `bson:"test"            json:"test"`            // 自动化测试平均耗时，分钟
	ReleasePrepare ValuePair `bson:"release_prepare" json:"release_prepare"` // 上线前人工准备耗时，小时
	Approval       ValuePair `bson:"approval"        json:"approval"`        // 发布审批平均耗时，小时
	ProdDeploy     ValuePair `bson:"prod_deploy"     json:"prod_deploy"`     // 生产部署平均耗时，小时
	Change         ValuePair `bson:"change"          json:"change"`          // 配置/数据变更平均耗时，小时
	FirstRelease   ValuePair `bson:"first_release"   json:"first_release"`   // 从建项到首次上线周期，天
}

type ValueIncidentConfig struct {
	Count ValuePair `bson:"count" json:"count"` // 年故障次数，次
	Loss  ValuePair `bson:"loss"  json:"loss"`  // 单次故障损失，元
}

type ValueResourceConfig struct {
	ServiceCost ValuePair `bson:"service_cost" json:"service_cost"` // 单服务资源消耗，元/服务
}

type ValueLaborConfig struct {
	AnnualSalary float64 `bson:"annual_salary" json:"annual_salary"` // 研发综合年薪，元/年
}
