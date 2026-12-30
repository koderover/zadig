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
	"go.mongodb.org/mongo-driver/bson/primitive"
)

type Migration struct {
	ID                                          primitive.ObjectID `bson:"_id,omitempty"`
	SonarMigration                              bool               `bson:"sonar_migration"`
	UpdateWorkflow340JobSpec                    bool               `bson:"update_workflow_340_job_spec"`
	UpdateWorkflow340JobTemplateSpec            bool               `bson:"update_workflow_340_job_template_spec"`
	WorkflowV4341HookMigration                  bool               `bson:"workflow_v4_341_hook_migration"`
	Migration341VMDeploy                        bool               `bson:"migration_341_vm_deploy"`
	UpdateLarkEventSetting                      bool               `bson:"update_lark_event_setting"`
	Migration400DeliveryVersionV2               bool               `bson:"migration_400_delivery_version_v2"`
	Migration400AllUserGroup                    bool               `bson:"migration_400_all_user_group"`
	Migration400CollaborationInstance           bool               `bson:"migration_400_collaboration_instance"`
	Migration400ProjectManagement               bool               `bson:"migration_400_project_management"`
	Migration400ProjectReleaseMaxHistory        bool               `bson:"migration_400_project_release_max_history"`
	Migration420VMDeploy                        bool               `bson:"migration_420_vm_deploy"`
	Migration420VMDeployEnvSource               bool               `bson:"migration_420_vm_deploy_env_source"`
	Migration420EditReleasePlanAction           bool               `bson:"migration_420_edit_release_plan_action"`
	Migration420SAE                             bool               `bson:"migration_420_sae"`
	Migration421RollbackPermission              bool               `bson:"migration_421_rollback_permission"`
	Migration421CollaborationRollbackPermission bool               `bson:"migration_421_collaboration_rollback_permission"`
	Migration421WorkflowDeploySpec              bool               `bson:"migration_421_workflow_deploy_spec"`
	Migration430UserAPITokenEnabled             bool               `bson:"migration_430_user_api_token_enabled"`
	Migration430GlobalReadOnlyRole              bool               `bson:"migration_430_global_read_only_role"`
	Migration430ScalePermission                 bool               `bson:"migration_430_scale_permission"`
	Migration430CollaborationScalePermission    bool               `bson:"migration_430_collaboration_scale_permission"`
	Migration500LogOperationPermission          bool               `bson:"migration_500_log_operation_permission"`
	Migration500UserContactIndexes              bool               `bson:"migration_500_user_contact_indexes"`
	Migration500WorkflowTemplateVersion         bool               `bson:"migration_500_workflow_template_version"`
	Migration500ServiceModule                   bool               `bson:"migration_500_service_module"`
	Migration500ServiceModuleSkipped            int                `bson:"migration_500_service_module_skipped"`
	Migration500ServiceModuleErrors             []string           `bson:"migration_500_service_module_errors"`
	Migration510LarkPreferredUsernameClaim      bool               `bson:"migration_510_lark_preferred_username_claim"`
	Migration510DockerBuildProxy                bool               `bson:"migration_510_docker_build_proxy"`
	Migration510WorkflowJobPolicies             bool               `bson:"migration_510_workflow_job_policies"`
	Migration510HostProjects                    bool               `bson:"migration_510_host_projects"`
	Error                                       string             `bson:"error"`
}

func (Migration) TableName() string {
	return "migration"
}
