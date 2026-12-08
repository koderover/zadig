/*
 * Copyright 2026 The KodeRover Authors.
 *
 * Licensed under the Apache License, Version 2.0 (the "License");
 * you may not use this file except in compliance with the License.
 * You may obtain a copy of the License at
 *
 *     http://www.apache.org/licenses/LICENSE-2.0
 *
 * Unless required by applicable law or agreed to in writing, software
 * distributed under the License is distributed on an "AS IS" BASIS,
 * WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
 * See the License for the specific language governing permissions and
 * limitations under the License.
 */

package service

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/pkg/errors"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/mongodb"
	e "github.com/koderover/zadig/v2/pkg/tool/errors"
)

const releasePlanCustomFieldSectionPrefix = releasePlanCollabSectionMetadataCustomFields + ":"

type CheckReleasePlanUpdateResponse struct {
	HasUpdate      bool   `json:"has_update"`
	CurrentVersion int64  `json:"current_version"`
	UpdatedBy      string `json:"updated_by"`
	UpdateTime     int64  `json:"update_time"`
	SectionKey     string `json:"section_key"`
	SectionName    string `json:"section_name"`
	// Verb is the operation of the latest related update, such as delete_approval.
	// It is empty when the check falls back to the whole plan version.
	Verb string `json:"verb"`
}

// releasePlanUpdateCheckTarget is the section a save will write.
// An empty sectionKey means the check falls back to the whole plan version.
type releasePlanUpdateCheckTarget struct {
	sectionKey     string
	customFieldKey string
}

// releasePlanUpdateCheckSectionByVerb lists the verbs whose section can be resolved without section_key.
var releasePlanUpdateCheckSectionByVerb = map[UpdateReleasePlanVerb]string{
	VerbUpdateName:                releasePlanCollabSectionMetadataName,
	VerbUpdateDesc:                releasePlanCollabSectionMetadataDescription,
	VerbUpdateTimeRange:           releasePlanCollabSectionMetadataTimeRange,
	VerbUpdateScheduleExecuteTime: releasePlanCollabSectionMetadataScheduleExecute,
	VerbUpdateManager:             releasePlanCollabSectionMetadataManager,
	VerbUpdateJiraSprint:          releasePlanCollabSectionMetadataJiraSprint,
	VerbUpdateCustomFields:        releasePlanCollabSectionMetadataCustomFields,
	VerbUpdateApproval:            releasePlanVersionSectionApproval,
	VerbDeleteApproval:            releasePlanVersionSectionApproval,
	VerbReorderReleaseJob:         releasePlanVersionSectionJobsOrder,
}

// releasePlanJobListChangeVerbs change the set of release jobs that a reorder submits.
var releasePlanJobListChangeVerbs = []string{
	string(VerbCreateReleaseJob),
	string(VerbDeleteReleaseJob),
}

func resolveReleasePlanUpdateCheckTarget(verb UpdateReleasePlanVerb, sectionKey string) (*releasePlanUpdateCheckTarget, error) {
	sectionKey = strings.TrimSpace(sectionKey)
	switch {
	case sectionKey == "":
		return &releasePlanUpdateCheckTarget{sectionKey: releasePlanUpdateCheckSectionByVerb[verb]}, nil
	case sectionKey == releasePlanVersionSectionPlan:
		return &releasePlanUpdateCheckTarget{}, nil
	case strings.HasPrefix(sectionKey, releasePlanCustomFieldSectionPrefix):
		fieldKey := strings.TrimPrefix(sectionKey, releasePlanCustomFieldSectionPrefix)
		if strings.TrimSpace(fieldKey) == "" {
			return nil, e.ErrInvalidParam.AddDesc("section_key is missing custom field key")
		}
		return &releasePlanUpdateCheckTarget{
			sectionKey:     releasePlanCollabSectionMetadataCustomFields,
			customFieldKey: fieldKey,
		}, nil
	case strings.HasPrefix(sectionKey, releasePlanVersionSectionJobPrefix):
		if strings.TrimSpace(strings.TrimPrefix(sectionKey, releasePlanVersionSectionJobPrefix)) == "" {
			return nil, e.ErrInvalidParam.AddDesc("section_key is missing release job id")
		}
		return &releasePlanUpdateCheckTarget{sectionKey: sectionKey}, nil
	case sectionKey == releasePlanVersionSectionApproval, sectionKey == releasePlanVersionSectionJobsOrder:
		return &releasePlanUpdateCheckTarget{sectionKey: sectionKey}, nil
	case sectionKey != releasePlanCollabSectionMetadata && releasePlanCollabMetadataSectionNames[sectionKey] != "":
		return &releasePlanUpdateCheckTarget{sectionKey: sectionKey}, nil
	default:
		return nil, e.ErrInvalidParam.AddDesc(fmt.Sprintf("unsupported section_key: %s", sectionKey))
	}
}

func CheckReleasePlanUpdate(planID string, version int64, verb UpdateReleasePlanVerb, sectionKey string) (*CheckReleasePlanUpdateResponse, error) {
	target, err := resolveReleasePlanUpdateCheckTarget(verb, sectionKey)
	if err != nil {
		return nil, err
	}

	ctx := context.Background()
	plan, err := mongodb.NewReleasePlanColl().GetVersionByID(ctx, planID)
	if err != nil {
		return nil, errors.Wrap(err, "get release plan version")
	}

	resp := &CheckReleasePlanUpdateResponse{
		HasUpdate:      plan.Version != version,
		CurrentVersion: plan.Version,
		UpdatedBy:      plan.UpdatedBy,
		UpdateTime:     plan.UpdateTime,
	}
	if !resp.HasUpdate || target.sectionKey == "" || version > plan.Version {
		return resp, nil
	}

	versionColl := mongodb.NewReleasePlanVersionColl()
	// Fall back to the whole plan version when some versions have no record to inspect.
	recordCount, err := versionColl.CountByVersionRange(ctx, planID, version, plan.Version)
	if err != nil {
		return nil, errors.Wrap(err, "count release plan versions")
	}
	if recordCount < plan.Version-version {
		return resp, nil
	}

	latest, err := findLatestRelatedReleasePlanVersion(ctx, planID, version, plan.Version, target)
	if err != nil {
		return nil, err
	}
	if latest == nil {
		resp.HasUpdate = false
		return resp, nil
	}

	resp.UpdatedBy = latest.Operator
	resp.UpdateTime = latest.CreatedAt
	resp.SectionKey = latest.SectionKey
	resp.SectionName = latest.SectionName
	resp.Verb = latest.Verb
	return resp, nil
}

// findLatestRelatedReleasePlanVersion only reads records up to currentVersion, because a save without
// transaction writes its record before the plan.
func findLatestRelatedReleasePlanVersion(ctx context.Context, planID string, version, currentVersion int64, target *releasePlanUpdateCheckTarget) (*models.ReleasePlanVersion, error) {
	versionColl := mongodb.NewReleasePlanVersionColl()

	// Whole plan updates and records without section_key may touch any section.
	sectionKeys := []interface{}{releasePlanVersionSectionPlan, nil}
	if isReleasePlanVersionMetadataSection(target.sectionKey) {
		// Early metadata records use the shared metadata section.
		sectionKeys = append(sectionKeys, releasePlanVersionSectionMetadata)
	}
	if target.customFieldKey == "" {
		sectionKeys = append(sectionKeys, target.sectionKey)
	}

	candidates := make([]*models.ReleasePlanVersion, 0, 2)
	latest, err := versionColl.GetLatestSummaryBySectionsAfter(ctx, planID, sectionKeys, version, currentVersion, "")
	if err != nil {
		return nil, errors.Wrap(err, "get latest release plan version")
	}
	candidates = append(candidates, latest)

	switch {
	case target.customFieldKey != "":
		fieldLatest, err := versionColl.GetLatestSummaryBySectionsAfter(ctx, planID, []interface{}{target.sectionKey}, version, currentVersion, target.customFieldKey)
		if err != nil {
			return nil, errors.Wrap(err, "get latest release plan custom field version")
		}
		candidates = append(candidates, fieldLatest)
	case target.sectionKey == releasePlanVersionSectionJobsOrder:
		// Reordering reads the latest jobs by id, so only changes to the job set matter.
		jobListLatest, err := versionColl.GetLatestSummaryByVerbsAfter(ctx, planID, releasePlanJobListChangeVerbs, version, currentVersion)
		if err != nil {
			return nil, errors.Wrap(err, "get latest release plan job list version")
		}
		candidates = append(candidates, jobListLatest)
	}

	var resp *models.ReleasePlanVersion
	for _, candidate := range candidates {
		if candidate != nil && (resp == nil || candidate.Version > resp.Version) {
			resp = candidate
		}
	}
	return resp, nil
}

// changedReleasePlanCustomFieldKeys returns the keys whose values differ, including removed keys.
// It uses the snapshot comparison rules, so missing, null, "" and [] are treated as the same value.
func changedReleasePlanCustomFieldKeys(before, after map[string]interface{}) ([]string, error) {
	beforeValues, err := releasePlanCustomFieldGenericValues(before)
	if err != nil {
		return nil, err
	}
	afterValues, err := releasePlanCustomFieldGenericValues(after)
	if err != nil {
		return nil, err
	}

	keys := make([]string, 0)
	seen := make(map[string]struct{}, len(beforeValues)+len(afterValues))
	for _, values := range []map[string]interface{}{beforeValues, afterValues} {
		for key := range values {
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = struct{}{}
			if hasReleasePlanSnapshotChanges(beforeValues[key], afterValues[key]) {
				keys = append(keys, key)
			}
		}
	}
	sort.Strings(keys)
	return keys, nil
}

// releasePlanCustomFieldGenericValues converts values to JSON types, matching how snapshots are built.
func releasePlanCustomFieldGenericValues(values map[string]interface{}) (map[string]interface{}, error) {
	genericValue, err := toReleasePlanGenericValue(values)
	if err != nil {
		return nil, errors.Wrap(err, "convert custom fields")
	}
	resp, _ := genericValue.(map[string]interface{})
	return resp, nil
}
