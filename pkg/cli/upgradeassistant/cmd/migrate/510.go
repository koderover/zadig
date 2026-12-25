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

package migrate

import (
	"context"
	"crypto/md5"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"

	"go.mongodb.org/mongo-driver/bson"
	"go.mongodb.org/mongo-driver/bson/bsontype"
	"go.mongodb.org/mongo-driver/bson/primitive"
	"go.mongodb.org/mongo-driver/mongo"
	"go.mongodb.org/mongo-driver/mongo/options"

	internalmodels "github.com/koderover/zadig/v2/pkg/cli/upgradeassistant/internal/repository/models"
	internalmongodb "github.com/koderover/zadig/v2/pkg/cli/upgradeassistant/internal/repository/mongodb"
	"github.com/koderover/zadig/v2/pkg/cli/upgradeassistant/internal/upgradepath"
	"github.com/koderover/zadig/v2/pkg/config"
	aslanconfig "github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	commonrepo "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	connectormodels "github.com/koderover/zadig/v2/pkg/microservice/systemconfig/core/repository/models"
	"github.com/koderover/zadig/v2/pkg/setting"
	gormtool "github.com/koderover/zadig/v2/pkg/tool/gorm"
	"github.com/koderover/zadig/v2/pkg/tool/log"
	"gorm.io/gorm"
)

func init() {
	upgradepath.RegisterHandler("5.0.0", "5.1.0", V500ToV510)
	upgradepath.RegisterHandler("5.1.0", "5.0.0", V510ToV500)
}

func V500ToV510() error {
	migrationInfo, err := getMigrationInfo()
	if err != nil {
		return fmt.Errorf("failed to get migration info from db, err: %s", err)
	}
	defer func() {
		updateMigrationError(migrationInfo.ID, err)
	}()

	err = migrateClusterWorkflowProjects510()
	if err != nil {
		return err
	}

	err = migrateHostProjects510(migrationInfo)
	if err != nil {
		return err
	}

	err = migrateLarkPreferredUsernameClaim510(migrationInfo)
	if err != nil {
		return err
	}

	err = migrateDockerBuildProxy510(migrationInfo)
	if err != nil {
		return err
	}

	err = migrateWorkflowJobPolicies510(migrationInfo)
	return err
}

// Backfill policies in place so historical snapshots and workflow deltas keep
// their version IDs, and fields unknown to the current models are preserved.
func migrateWorkflowJobPolicies510(migrationInfo *internalmodels.Migration) error {
	if migrationInfo.Migration510WorkflowJobPolicies {
		return nil
	}
	var migrationErrors []error
	if err := backfillWorkflowJobPolicies510(commonrepo.NewWorkflowV4TemplateColl().Collection); err != nil {
		migrationErrors = append(migrationErrors, err)
	}
	if err := backfillWorkflowTemplateVersionJobPolicies510(); err != nil {
		migrationErrors = append(migrationErrors, err)
	}
	if err := backfillWorkflowJobPolicies510(commonrepo.NewWorkflowV4Coll().Collection); err != nil {
		migrationErrors = append(migrationErrors, err)
	}
	if err := errors.Join(migrationErrors...); err != nil {
		return err
	}
	return internalmongodb.NewMigrationColl().UpdateMigrationStatus(migrationInfo.ID, map[string]interface{}{
		getMigrationFieldBsonTag(migrationInfo, &migrationInfo.Migration510WorkflowJobPolicies): true,
	})
}

func backfillWorkflowJobPolicies510(coll *mongo.Collection) error {
	ctx := context.Background()
	filter := bson.M{"stages": bson.M{"$elemMatch": bson.M{
		"jobs": bson.M{"$elemMatch": bson.M{"$or": bson.A{
			bson.M{"execute_policy": nil},
			bson.M{"execute_policy.type": nil},
			bson.M{"execute_policy.match_rule": bson.M{"$in": bson.A{nil, ""}}},
			bson.M{"execute_policy.rules": nil},
			bson.M{"error_policy": nil},
			bson.M{"error_policy.policy": bson.M{"$in": bson.A{nil, ""}}},
			bson.M{"error_policy.maximum_retry": nil},
			bson.M{"error_policy.approval_users": nil},
		}}},
	}}}
	cursor, err := coll.Find(ctx, filter)
	if err != nil {
		return fmt.Errorf("failed to list jobs without policies in %s: %w", coll.Name(), err)
	}
	defer cursor.Close(ctx)

	var modified int64
	var failures []error
	for cursor.Next(ctx) {
		var document struct {
			ID     primitive.ObjectID            `bson:"_id"`
			Stages []*commonmodels.WorkflowStage `bson:"stages"`
		}
		if err := cursor.Decode(&document); err != nil {
			err = fmt.Errorf("failed to decode document %s in %s: %w", cursor.Current.Lookup("_id").String(), coll.Name(), err)
			log.Error(err)
			failures = append(failures, err)
			continue
		}
		updates := bson.M{}
		for stageIndex, stage := range document.Stages {
			if stage == nil {
				continue
			}
			for jobIndex, job := range stage.Jobs {
				if job == nil {
					continue
				}
				rawJob := cursor.Current.Lookup("stages", strconv.Itoa(stageIndex), "jobs", strconv.Itoa(jobIndex)).Document()
				backfillJobPolicies510(job, rawJob, fmt.Sprintf("stages.%d.jobs.%d", stageIndex, jobIndex), updates)
			}
		}
		if len(updates) == 0 {
			continue
		}
		if coll.Name() == (commonmodels.WorkflowV4{}).TableName() {
			workflow := new(commonmodels.WorkflowV4)
			if err := cursor.Decode(workflow); err != nil {
				err = fmt.Errorf("failed to decode workflow %s in %s: %w", document.ID.Hex(), coll.Name(), err)
				log.Error(err)
				failures = append(failures, err)
				continue
			}
			workflow.Stages = document.Stages
			workflow.UpdateHash()
			updates["hash"] = workflow.Hash
		}
		res, err := coll.UpdateOne(ctx, bson.M{"_id": document.ID}, bson.M{"$set": updates})
		if err != nil {
			err = fmt.Errorf("failed to backfill job policies in %s for %s: %w", coll.Name(), document.ID.Hex(), err)
			log.Error(err)
			failures = append(failures, err)
			continue
		}
		modified += res.ModifiedCount
	}
	if err := cursor.Err(); err != nil {
		return errors.Join(append(failures, fmt.Errorf("failed to iterate %s: %w", coll.Name(), err))...)
	}
	log.Infof("migration 5.1.0: backfilled job policies for %d documents in %s, failed: %d", modified, coll.Name(), len(failures))
	return errors.Join(failures...)
}

func backfillWorkflowTemplateVersionJobPolicies510() error {
	coll := commonrepo.NewWorkflowV4TemplateVersionColl().Collection
	ctx := context.Background()
	filter := bson.M{"snapshot.stages": bson.M{"$elemMatch": bson.M{
		"jobs": bson.M{"$elemMatch": bson.M{"$or": bson.A{
			bson.M{"execute_policy": nil},
			bson.M{"execute_policy.type": nil},
			bson.M{"execute_policy.match_rule": bson.M{"$in": bson.A{nil, ""}}},
			bson.M{"execute_policy.rules": nil},
			bson.M{"error_policy": nil},
			bson.M{"error_policy.policy": bson.M{"$in": bson.A{nil, ""}}},
			bson.M{"error_policy.maximum_retry": nil},
			bson.M{"error_policy.approval_users": nil},
		}}},
	}}}
	cursor, err := coll.Find(ctx, filter)
	if err != nil {
		return fmt.Errorf("failed to list jobs without policies in %s: %w", coll.Name(), err)
	}
	defer cursor.Close(ctx)

	var modified int64
	var failures []error
	for cursor.Next(ctx) {
		var version commonmodels.WorkflowV4TemplateVersion
		if err := cursor.Decode(&version); err != nil {
			err = fmt.Errorf("failed to decode document %s in %s: %w", cursor.Current.Lookup("_id").String(), coll.Name(), err)
			log.Error(err)
			failures = append(failures, err)
			continue
		}
		if version.Snapshot == nil {
			continue
		}
		updates := bson.M{}
		for stageIndex, stage := range version.Snapshot.Stages {
			if stage == nil {
				continue
			}
			for jobIndex, job := range stage.Jobs {
				if job == nil {
					continue
				}
				rawJob := cursor.Current.Lookup("snapshot", "stages", strconv.Itoa(stageIndex), "jobs", strconv.Itoa(jobIndex)).Document()
				backfillJobPolicies510(job, rawJob, fmt.Sprintf("snapshot.stages.%d.jobs.%d", stageIndex, jobIndex), updates)
			}
		}
		if len(updates) == 0 {
			continue
		}
		snapshot, err := json.Marshal(version.Snapshot)
		if err != nil {
			err = fmt.Errorf("failed to marshal template snapshot %s in %s: %w", version.ID.Hex(), coll.Name(), err)
			log.Error(err)
			failures = append(failures, err)
			continue
		}
		updates["hash"] = fmt.Sprintf("%x", md5.Sum(snapshot))
		res, err := coll.UpdateOne(ctx, bson.M{"_id": version.ID}, bson.M{"$set": updates})
		if err != nil {
			err = fmt.Errorf("failed to backfill job policies in %s for %s: %w", coll.Name(), version.ID.Hex(), err)
			log.Error(err)
			failures = append(failures, err)
			continue
		}
		modified += res.ModifiedCount
	}
	if err := cursor.Err(); err != nil {
		return errors.Join(append(failures, fmt.Errorf("failed to iterate %s: %w", coll.Name(), err))...)
	}
	log.Infof("migration 5.1.0: backfilled job policies for %d documents in %s, failed: %d", modified, coll.Name(), len(failures))
	return errors.Join(failures...)
}

// Keep existing policy values and unknown fields; only fill absent/defaulted fields.
func backfillJobPolicies510(job *commonmodels.Job, rawJob bson.Raw, jobPath string, updates bson.M) {
	if job.ExecutePolicy == nil {
		job.ExecutePolicy = &commonmodels.JobExecutePolicy{
			MatchRule: aslanconfig.JobExecutePolicyMatchRuleAll,
			Rules:     []*commonmodels.JobExecuteRule{},
		}
		updates[jobPath+".execute_policy"] = job.ExecutePolicy
	} else {
		policyType := rawJob.Lookup("execute_policy", "type")
		if policyType.Type == 0 || policyType.Type == bsontype.Null {
			updates[jobPath+".execute_policy.type"] = job.ExecutePolicy.Type
		}
		if job.ExecutePolicy.MatchRule == "" {
			job.ExecutePolicy.MatchRule = aslanconfig.JobExecutePolicyMatchRuleAll
			updates[jobPath+".execute_policy.match_rule"] = job.ExecutePolicy.MatchRule
		}
		if job.ExecutePolicy.Rules == nil {
			job.ExecutePolicy.Rules = []*commonmodels.JobExecuteRule{}
			updates[jobPath+".execute_policy.rules"] = job.ExecutePolicy.Rules
		}
	}
	if job.ErrorPolicy == nil {
		job.ErrorPolicy = &commonmodels.JobErrorPolicy{
			Policy:        aslanconfig.JobErrorPolicyStop,
			MaximumRetry:  3,
			ApprovalUsers: []*commonmodels.User{},
		}
		updates[jobPath+".error_policy"] = job.ErrorPolicy
	} else {
		if job.ErrorPolicy.Policy == "" {
			job.ErrorPolicy.Policy = aslanconfig.JobErrorPolicyStop
			updates[jobPath+".error_policy.policy"] = job.ErrorPolicy.Policy
		}
		// Inspect BSON so an explicitly configured zero retry count is preserved.
		maximumRetry := rawJob.Lookup("error_policy", "maximum_retry")
		if maximumRetry.Type == 0 || maximumRetry.Type == bsontype.Null {
			job.ErrorPolicy.MaximumRetry = 3
			updates[jobPath+".error_policy.maximum_retry"] = job.ErrorPolicy.MaximumRetry
		}
		if job.ErrorPolicy.ApprovalUsers == nil {
			job.ErrorPolicy.ApprovalUsers = []*commonmodels.User{}
			updates[jobPath+".error_policy.approval_users"] = job.ErrorPolicy.ApprovalUsers
		}
	}
}

func migrateLarkPreferredUsernameClaim510(migrationInfo *internalmodels.Migration) error {
	if migrationInfo.Migration510LarkPreferredUsernameClaim {
		return nil
	}
	if err := gormtool.Open(config.MysqlUser(), config.MysqlPassword(), config.MysqlHost(), config.MysqlDexDB()); err != nil {
		return fmt.Errorf("failed to open dex database, err: %s", err)
	}

	err := gormtool.DB(config.MysqlDexDB()).Transaction(func(tx *gorm.DB) error {
		var connectors []*connectormodels.Connector
		if err := tx.Where("type IN ?", []string{"lark", "lark_intl"}).Find(&connectors).Error; err != nil {
			return fmt.Errorf("failed to list lark connectors, err: %s", err)
		}
		for _, connector := range connectors {
			config, err := migrateLarkConnectorConfig510(connector.Config)
			if err != nil {
				return fmt.Errorf("failed to migrate lark connector %s config, err: %s", connector.ID, err)
			}
			connector.IncreaseResourceVersion()
			if err := tx.Model(connector).Updates(map[string]interface{}{
				"config":           config,
				"resource_version": connector.ResourceVersion,
			}).Error; err != nil {
				return fmt.Errorf("failed to update lark connector %s, err: %s", connector.ID, err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	return internalmongodb.NewMigrationColl().UpdateMigrationStatus(migrationInfo.ID, map[string]interface{}{
		getMigrationFieldBsonTag(migrationInfo, &migrationInfo.Migration510LarkPreferredUsernameClaim): true,
	})
}

func migrateLarkConnectorConfig510(config string) (string, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(config), &fields); err != nil {
		return "", err
	}
	var emailClaim *string
	if json.Unmarshal(fields["emailClaim"], &emailClaim) != nil || emailClaim == nil {
		return "", fmt.Errorf("emailClaim must be a string")
	}
	fields["preferredUsernameClaim"] = fields["emailClaim"]
	updated, err := json.Marshal(fields)
	return string(updated), err
}

func V510ToV500() error {
	return nil
}

// migrateDockerBuildProxy510 turns on the new per-build proxy switch for existing docker build steps.
// The proxy is injected only when both the build switch and the system proxy are on, so these steps
// keep following the system proxy as they did before 5.1.0.
func migrateDockerBuildProxy510(migrationInfo *internalmodels.Migration) error {
	if migrationInfo.Migration510DockerBuildProxy {
		return nil
	}

	filter := bson.M{
		"post_build.docker_build":              bson.M{"$ne": nil},
		"post_build.docker_build.enable_proxy": bson.M{"$exists": false},
	}
	update := bson.M{"$set": bson.M{"post_build.docker_build.enable_proxy": true}}
	for _, coll := range []*mongo.Collection{
		commonrepo.NewBuildColl().Collection,
		commonrepo.NewBuildTemplateColl().Collection,
	} {
		res, err := coll.UpdateMany(context.Background(), filter, update)
		if err != nil {
			return fmt.Errorf("failed to set docker build proxy switch in %s, err: %s", coll.Name(), err)
		}
		log.Infof("migration 5.1.0: enabled proxy switch for %d docker build steps in %s", res.ModifiedCount, coll.Name())
	}

	return internalmongodb.NewMigrationColl().UpdateMigrationStatus(migrationInfo.ID, map[string]interface{}{
		getMigrationFieldBsonTag(migrationInfo, &migrationInfo.Migration510DockerBuildProxy): true,
	})
}

// migrateClusterWorkflowProjects510 copies the original environment project
// range when workflow scheduling was enabled. Explicit workflow ranges are kept.
func migrateClusterWorkflowProjects510() error {
	ctx := context.Background()
	coll := commonrepo.NewK8SClusterColl()
	cursor, err := coll.Collection.Find(ctx, bson.M{"advanced_config.workflow_project_names": nil})
	if err != nil {
		return fmt.Errorf("failed to list cluster project scopes: %w", err)
	}
	defer cursor.Close(ctx)
	var clusters []*commonmodels.K8SCluster
	if err := cursor.All(ctx, &clusters); err != nil {
		return fmt.Errorf("failed to decode cluster project scopes: %w", err)
	}
	if len(clusters) == 0 {
		return nil
	}
	relations, err := commonrepo.NewProjectClusterRelationColl().List(&commonrepo.ProjectClusterRelationOption{})
	if err != nil {
		return fmt.Errorf("failed to list cluster project relations: %w", err)
	}
	projects := make(map[string][]string)
	for _, relation := range relations {
		projects[relation.ClusterID] = append(projects[relation.ClusterID], relation.ProjectName)
	}
	for _, cluster := range clusters {
		workflowProjects := []string{}
		// Before cluster access settings existed, workflow scheduling was enabled by default.
		if cluster.AdvancedConfig == nil || cluster.AdvancedConfig.ClusterAccessYaml == "" || cluster.AdvancedConfig.ScheduleWorkflow {
			workflowProjects = append(workflowProjects, projects[cluster.ID.Hex()]...)
		}
		filter := bson.M{
			"_id":                                    cluster.ID,
			"advanced_config.workflow_project_names": nil,
		}
		fields := bson.M{
			"advanced_config.workflow_project_names": workflowProjects,
		}
		if cluster.AdvancedConfig == nil {
			// A dotted update cannot create a child under an explicit null parent.
			filter["advanced_config"] = nil
			fields = bson.M{"advanced_config": bson.M{"workflow_project_names": workflowProjects}}
		}
		_, err := coll.UpdateOne(ctx, filter, bson.M{"$set": fields})
		if err != nil {
			return fmt.Errorf("failed to migrate cluster %s workflow projects: %w", cluster.Name, err)
		}
	}
	return nil
}

const hostProjectsBatchSize510 = 500

func migrateHostProjects510(migrationInfo *internalmodels.Migration) error {
	// A rollback can introduce more unscoped hosts, so the marker records completion only.
	if err := backfillHostProjects510(); err != nil {
		return err
	}
	return internalmongodb.NewMigrationColl().UpdateMigrationStatus(migrationInfo.ID, map[string]interface{}{
		getMigrationFieldBsonTag(migrationInfo, &migrationInfo.Migration510HostProjects): true,
	})
}

// backfillHostProjects510 fills the project scope of legacy system hosts with the projects
// that reference them by host ID or label. Hosts no project references keep the pre-5.1.0
// behavior and are stored as available to all projects.
func backfillHostProjects510() error {
	ctx := context.Background()
	hostColl := commonrepo.NewPrivateKeyColl().Collection
	hostFilter := bson.M{
		"project_name": bson.M{"$in": bson.A{nil, ""}},
		"projects":     nil,
	}
	cursor, err := hostColl.Find(ctx, hostFilter)
	if err != nil {
		return fmt.Errorf("failed to list system hosts: %w", err)
	}
	var hosts []*commonmodels.PrivateKey
	if err := cursor.All(ctx, &hosts); err != nil {
		return fmt.Errorf("failed to decode system hosts: %w", err)
	}
	if len(hosts) == 0 {
		return nil
	}

	resolver := newHostProjectResolver510(hosts)
	if err := resolver.collect(ctx); err != nil {
		return err
	}
	hostProjects := resolver.resolve()

	// The projects: nil condition keeps scopes users set meanwhile, so reruns stay safe.
	writes := make([]mongo.WriteModel, 0, hostProjectsBatchSize510)
	flush := func() error {
		if len(writes) == 0 {
			return nil
		}
		if _, err := hostColl.BulkWrite(ctx, writes, options.BulkWrite().SetOrdered(true)); err != nil {
			return fmt.Errorf("failed to migrate host project scopes: %w", err)
		}
		writes = writes[:0]
		return nil
	}
	scoped := 0
	for _, host := range hosts {
		projects := []string{setting.AllProjects}
		if projectSet := hostProjects[host.ID.Hex()]; len(projectSet) > 0 {
			projects = make([]string, 0, len(projectSet))
			for project := range projectSet {
				projects = append(projects, project)
			}
			sort.Strings(projects)
			scoped++
		}
		writes = append(writes, mongo.NewUpdateOneModel().
			SetFilter(bson.M{"_id": host.ID, "projects": nil}).
			SetUpdate(bson.M{"$set": bson.M{"projects": projects}}))
		if len(writes) == hostProjectsBatchSize510 {
			if err := flush(); err != nil {
				return err
			}
		}
	}
	if err := flush(); err != nil {
		return err
	}
	log.Infof("migration 5.1.0: migrated project scope for %d system hosts, %d scoped to referencing projects", len(hosts), scoped)
	return nil
}

// hostSelector510 records how hosts are chosen, so labels are expanded once per project
// at the end instead of on every reference.
type hostSelector510 struct {
	ids      map[string]struct{}
	labels   map[string]struct{}
	anyAgent bool
}

func newHostSelector510() *hostSelector510 {
	return &hostSelector510{ids: make(map[string]struct{}), labels: make(map[string]struct{})}
}

func (s *hostSelector510) empty() bool {
	return len(s.ids) == 0 && len(s.labels) == 0 && !s.anyAgent
}

func (s *hostSelector510) addLabels(labels []string) {
	for _, label := range labels {
		if label == setting.VMLabelAnyOne {
			s.anyAgent = true
			continue
		}
		s.labels[label] = struct{}{}
	}
}

// addVMLabels adds the labels only when the infrastructure is VM, as stale labels are
// kept after switching away.
func (s *hostSelector510) addVMLabels(doc bson.Raw, infraField, labelsField string) {
	if lookupString510(doc, infraField) == setting.JobVMInfrastructure {
		s.addLabels(lookupStrings510(doc, labelsField))
	}
}

func (s *hostSelector510) merge(other *hostSelector510) {
	if other == nil {
		return
	}
	for id := range other.ids {
		s.ids[id] = struct{}{}
	}
	for label := range other.labels {
		s.labels[label] = struct{}{}
	}
	s.anyAgent = s.anyAgent || other.anyAgent
}

type hostProjectResolver510 struct {
	ids     map[string]struct{}
	byLabel map[string][]string
	agents  []string
	// selectors of each project, resolved to hosts at the end
	projects map[string]*hostSelector510
	// selectors of each build and test, looked up by name from workflows of any project
	builds map[string]*hostSelector510
	tests  map[string]*hostSelector510
}

func newHostProjectResolver510(hosts []*commonmodels.PrivateKey) *hostProjectResolver510 {
	r := &hostProjectResolver510{
		ids:      make(map[string]struct{}, len(hosts)),
		byLabel:  make(map[string][]string),
		projects: make(map[string]*hostSelector510),
		builds:   make(map[string]*hostSelector510),
		tests:    make(map[string]*hostSelector510),
	}
	for _, host := range hosts {
		id := host.ID.Hex()
		r.ids[id] = struct{}{}
		if host.Label != "" {
			r.byLabel[host.Label] = append(r.byLabel[host.Label], id)
		}
		if host.ScheduleWorkflow {
			r.agents = append(r.agents, id)
		}
	}
	return r
}

// addIDs keeps only legacy system hosts, which are the ones being migrated.
func (r *hostProjectResolver510) addIDs(s *hostSelector510, ids []string) {
	for _, id := range ids {
		if _, ok := r.ids[id]; ok {
			s.ids[id] = struct{}{}
		}
	}
}

func (r *hostProjectResolver510) project(name string) *hostSelector510 {
	if name == "" {
		// Unowned configs cannot run, so their selections are dropped.
		return newHostSelector510()
	}
	s := r.projects[name]
	if s == nil {
		s = newHostSelector510()
		r.projects[name] = s
	}
	return s
}

func (r *hostProjectResolver510) remember(byName map[string]*hostSelector510, name string, s *hostSelector510) {
	if name == "" || s.empty() {
		return
	}
	if byName[name] == nil {
		byName[name] = newHostSelector510()
	}
	byName[name].merge(s)
}

// resolve expands each project's selections once and returns the projects of each host.
func (r *hostProjectResolver510) resolve() map[string]map[string]struct{} {
	result := make(map[string]map[string]struct{})
	add := func(project string, ids []string) {
		for _, id := range ids {
			if result[id] == nil {
				result[id] = make(map[string]struct{})
			}
			result[id][project] = struct{}{}
		}
	}
	for project, s := range r.projects {
		for id := range s.ids {
			add(project, []string{id})
		}
		for label := range s.labels {
			add(project, r.byLabel[label])
		}
		if s.anyAgent {
			add(project, r.agents)
		}
	}
	return result
}

func (r *hostProjectResolver510) collect(ctx context.Context) error {
	// PM services bind hosts per environment by host ID or label.
	for _, coll := range []*mongo.Collection{
		commonrepo.NewServiceColl().Collection,
		commonrepo.NewProductionServiceColl().Collection,
	} {
		filter := bson.M{"env_configs.0": bson.M{"$exists": true}}
		projection := bson.M{"product_name": 1, "env_configs": 1}
		err := r.scan(ctx, coll, filter, projection, func(doc bson.Raw) {
			var service struct {
				EnvConfigs []*commonmodels.EnvConfig `bson:"env_configs"`
			}
			if err := bson.Unmarshal(doc, &service); err != nil {
				log.Warnf("migration 5.1.0: skip service %s in %s: %s", doc.Lookup("_id").String(), coll.Name(), err)
				return
			}
			s := r.project(lookupString510(doc, "product_name"))
			for _, envConfig := range service.EnvConfigs {
				if envConfig == nil {
					continue
				}
				r.addIDs(s, envConfig.HostIDs)
				s.addLabels(envConfig.Labels)
			}
		})
		if err != nil {
			return err
		}
	}

	// Builds and scans created from a template take these fields from the template at runtime.
	buildTemplates, err := r.loadTemplates(ctx, commonrepo.NewBuildTemplateColl().Collection)
	if err != nil {
		return err
	}
	scanningTemplates, err := r.loadTemplates(ctx, commonrepo.NewScanningTemplateColl().Collection)
	if err != nil {
		return err
	}

	// Builds run on agent hosts by label and deploy to hosts by ID or label.
	err = r.scan(ctx, commonrepo.NewBuildColl().Collection, bson.M{}, bson.M{
		"name": 1, "product_name": 1, "template_id": 1, "sshs": 1, "infrastructure": 1, "vm_labels": 1,
		"deploy_infrastructure": 1, "deploy_vm_labels": 1,
	}, func(doc bson.Raw) {
		source := doc
		if templateID := lookupString510(doc, "template_id"); templateID != "" {
			if source = buildTemplates[templateID]; source == nil {
				return
			}
		}
		s := newHostSelector510()
		r.addIDs(s, lookupStrings510(source, "sshs"))
		s.addVMLabels(source, "infrastructure", "vm_labels")
		s.addVMLabels(doc, "deploy_infrastructure", "deploy_vm_labels")
		r.project(lookupString510(doc, "product_name")).merge(s)
		r.remember(r.builds, lookupString510(doc, "name"), s)
	})
	if err != nil {
		return err
	}

	// Tests and scans run on agent hosts by label.
	err = r.scan(ctx, commonrepo.NewTestingColl().Collection, bson.M{}, bson.M{
		"name": 1, "product_name": 1, "infrastructure": 1, "vm_labels": 1,
	}, func(doc bson.Raw) {
		s := newHostSelector510()
		s.addVMLabels(doc, "infrastructure", "vm_labels")
		r.project(lookupString510(doc, "product_name")).merge(s)
		r.remember(r.tests, lookupString510(doc, "name"), s)
	})
	if err != nil {
		return err
	}
	err = r.scan(ctx, commonrepo.NewScanningColl().Collection, bson.M{}, bson.M{
		"project_name": 1, "template_id": 1, "infrastructure": 1, "vm_labels": 1,
	}, func(doc bson.Raw) {
		source := doc
		if templateID := lookupString510(doc, "template_id"); templateID != "" {
			if source = scanningTemplates[templateID]; source == nil {
				return
			}
		}
		r.project(lookupString510(doc, "project_name")).addVMLabels(source, "infrastructure", "vm_labels")
	})
	if err != nil {
		return err
	}

	// Host deploy jobs deploy to hosts by ID and run on agent hosts by label.
	err = r.scan(ctx, commonrepo.NewDeployColl().Collection, bson.M{}, bson.M{
		"project_name": 1, "sshs": 1, "infrastructure": 1, "vm_labels": 1,
	}, func(doc bson.Raw) {
		s := r.project(lookupString510(doc, "project_name"))
		r.addIDs(s, lookupStrings510(doc, "sshs"))
		s.addVMLabels(doc, "infrastructure", "vm_labels")
	})
	if err != nil {
		return err
	}

	// Workflow jobs keep their runtime settings at varying depths under stages.
	// Build and test jobs look up builds and tests by name across projects, while the
	// job runs under the workflow project, so that project also needs their hosts.
	return r.scan(ctx, commonrepo.NewWorkflowV4Coll().Collection, bson.M{}, bson.M{
		"project": 1, "stages": 1,
	}, func(doc bson.Raw) {
		s := r.project(lookupString510(doc, "project"))
		walkVMLabels510(s, doc)
		r.addJobReferences(s, doc)
	})
}

var jobReferences510 = map[string]struct {
	fields  []string
	nameKey string
}{
	string(aslanconfig.JobZadigBuild): {
		fields:  []string{"default_service_and_builds", "service_and_builds", "service_and_builds_options"},
		nameKey: "build_name",
	},
	string(aslanconfig.JobZadigTesting): {
		fields:  []string{"test_modules", "test_module_options", "service_and_tests", "service_test_options"},
		nameKey: "name",
	},
}

func (r *hostProjectResolver510) addJobReferences(s *hostSelector510, workflow bson.Raw) {
	for _, stage := range lookupDocs510(workflow, "stages") {
		for _, job := range lookupDocs510(stage, "jobs") {
			jobType := lookupString510(job, "type")
			ref, ok := jobReferences510[jobType]
			if !ok {
				continue
			}
			byName := r.builds
			if jobType == string(aslanconfig.JobZadigTesting) {
				byName = r.tests
			}
			spec, ok := job.Lookup("spec").DocumentOK()
			if !ok {
				continue
			}
			for _, field := range ref.fields {
				for _, item := range lookupDocs510(spec, field) {
					s.merge(byName[lookupString510(item, ref.nameKey)])
				}
			}
		}
	}
}

func (r *hostProjectResolver510) loadTemplates(ctx context.Context, coll *mongo.Collection) (map[string]bson.Raw, error) {
	templates := make(map[string]bson.Raw)
	projection := bson.M{"sshs": 1, "infrastructure": 1, "vm_labels": 1}
	err := r.scan(ctx, coll, bson.M{}, projection, func(doc bson.Raw) {
		if id, ok := doc.Lookup("_id").ObjectIDOK(); ok {
			templates[id.Hex()] = append(bson.Raw(nil), doc...)
		}
	})
	return templates, err
}

func (r *hostProjectResolver510) scan(ctx context.Context, coll *mongo.Collection, filter, projection bson.M, handle func(bson.Raw)) error {
	cursor, err := coll.Find(ctx, filter, options.Find().SetProjection(projection))
	if err != nil {
		return fmt.Errorf("failed to list host references in %s: %w", coll.Name(), err)
	}
	defer cursor.Close(ctx)
	for cursor.Next(ctx) {
		handle(cursor.Current)
	}
	if err := cursor.Err(); err != nil {
		return fmt.Errorf("failed to iterate host references in %s: %w", coll.Name(), err)
	}
	return nil
}

// walkVMLabels510 collects vm_labels at any depth whose sibling infrastructure is VM.
func walkVMLabels510(s *hostSelector510, doc bson.Raw) {
	elements, err := doc.Elements()
	if err != nil {
		return
	}
	s.addVMLabels(doc, "infrastructure", "vm_labels")
	for _, element := range elements {
		walkVMLabelsValue510(s, element.Value())
	}
}

func walkVMLabelsValue510(s *hostSelector510, value bson.RawValue) {
	switch value.Type {
	case bsontype.EmbeddedDocument:
		walkVMLabels510(s, value.Document())
	case bsontype.Array:
		values, err := value.Array().Values()
		if err != nil {
			return
		}
		for _, item := range values {
			walkVMLabelsValue510(s, item)
		}
	}
}

func lookupDocs510(doc bson.Raw, key string) []bson.Raw {
	value, err := doc.LookupErr(key)
	if err != nil {
		return nil
	}
	array, ok := value.ArrayOK()
	if !ok {
		return nil
	}
	values, err := array.Values()
	if err != nil {
		return nil
	}
	docs := make([]bson.Raw, 0, len(values))
	for _, item := range values {
		if d, ok := item.DocumentOK(); ok {
			docs = append(docs, d)
		}
	}
	return docs
}

func lookupString510(doc bson.Raw, key string) string {
	value, err := doc.LookupErr(key)
	if err != nil {
		return ""
	}
	str, _ := value.StringValueOK()
	return str
}

func lookupStrings510(doc bson.Raw, key string) []string {
	value, err := doc.LookupErr(key)
	if err != nil {
		return nil
	}
	array, ok := value.ArrayOK()
	if !ok {
		return nil
	}
	values, err := array.Values()
	if err != nil {
		return nil
	}
	result := make([]string, 0, len(values))
	for _, item := range values {
		if str, ok := item.StringValueOK(); ok {
			result = append(result, str)
		}
	}
	return result
}
