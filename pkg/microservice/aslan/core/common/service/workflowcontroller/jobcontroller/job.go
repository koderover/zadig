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

package jobcontroller

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"regexp"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"go.uber.org/zap"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
	"github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/instantmessage"
	commonutil "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/util"
	"github.com/koderover/zadig/v2/pkg/tool/log"
	workflowtool "github.com/koderover/zadig/v2/pkg/tool/workflow"
	"github.com/koderover/zadig/v2/pkg/util"
	"github.com/koderover/zadig/v2/pkg/util/rand"
)

type JobCtl interface {
	Run(ctx context.Context)
	// do some clean stuff when workflow finished, like collect reports or clean up resources.
	Clean(ctx context.Context)
	// SaveInfo is used to update the basic information of the job task to the mongoDB
	SaveInfo(ctx context.Context) error
}

var sendTaskNotifications = func(input *instantmessage.TaskNotifyInput) error {
	return instantmessage.NewWeChatClient().SendTaskNotifications(input)
}

func detachHelmOverrideKVPatch(job *commonmodels.JobTask) func() {
	if job == nil || job.JobType != string(config.JobZadigHelmDeploy) {
		return func() {}
	}
	spec, ok := job.Spec.(*commonmodels.JobTaskHelmDeploySpec)
	if !ok || spec == nil {
		return func() {}
	}
	patch := spec.OverrideKVPatch
	spec.OverrideKVPatch = ""
	return func() {
		spec.OverrideKVPatch = patch
	}
}

func removeUnrenderedVariables(job *commonmodels.JobTask) error {
	if job == nil {
		return nil
	}
	// NotificationJobCtl owns notification spec rendering because it has the
	// webhook and task runtime context required by notification templates.
	defer commonutil.DetachJobTaskNotificationFields(job)()
	// HelmDeployJobCtl owns OverrideKVPatch rendering so unresolved expressions
	// fail deployment instead of being silently cleared to empty strings.
	defer detachHelmOverrideKVPatch(job)()

	b, err := json.Marshal(job)
	if err != nil {
		return fmt.Errorf("failed to marshal job: %w", err)
	}
	variableRegexp := regexp.MustCompile(config.VariableRegEx)
	replacedJob := variableRegexp.ReplaceAll(b, []byte(""))
	if err := json.Unmarshal(replacedJob, job); err != nil {
		return fmt.Errorf("failed to unmarshal job: %w", err)
	}
	return nil
}

func renderJobGlobalVariables(job *commonmodels.JobTask, variables map[string]string) error {
	if job == nil || len(variables) == 0 {
		return nil
	}
	// NotificationJobCtl renders its own spec at send time so typed recipient
	// templates survive until dynamic recipient resolution.
	defer commonutil.DetachJobTaskNotificationFields(job)()
	// HelmDeployJobCtl renders OverrideKVPatch as structured JSON values so
	// special characters are safely encoded and unresolved expressions are caught.
	defer detachHelmOverrideKVPatch(job)()

	jobBytes, err := json.Marshal(job)
	if err != nil {
		return fmt.Errorf("failed to marshal job: %w", err)
	}

	jobJSON := string(jobBytes)
	keys := make([]string, 0, len(variables))
	for key := range variables {
		if strings.Contains(jobJSON, key) {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)

	replacements := make([]string, 0, len(keys)*2)
	for _, key := range keys {
		value := strings.Trim(variables[key], "\n")
		escapedValue, err := util.JsonEscapeString(value)
		if err != nil {
			return fmt.Errorf("failed to escape global variable %s: %w", key, err)
		}
		replacements = append(replacements, key, escapedValue)
	}
	if len(replacements) == 0 {
		return nil
	}

	replacedJob := strings.NewReplacer(replacements...).Replace(jobJSON)
	if err := json.Unmarshal([]byte(replacedJob), job); err != nil {
		return fmt.Errorf("failed to unmarshal rendered job: %w", err)
	}
	return nil
}

func initJobCtl(job *commonmodels.JobTask, workflowCtx *commonmodels.WorkflowTaskCtx, logger *zap.SugaredLogger, ack func()) JobCtl {
	var jobCtl JobCtl
	switch job.JobType {
	case string(config.JobZadigDeploy):
		jobCtl = NewDeployJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobZadigHelmDeploy):
		jobCtl = NewHelmDeployJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobZadigHelmChartDeploy):
		jobCtl = NewHelmChartDeployJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobZadigRestart):
		jobCtl = NewRestartJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobCustomDeploy):
		jobCtl = NewCustomDeployJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobPlugin):
		jobCtl = NewPluginsJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobK8sCanaryDeploy):
		jobCtl = NewCanaryDeployJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobK8sCanaryRelease):
		jobCtl = NewCanaryReleaseJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobK8sBlueGreenDeploy):
		jobCtl = NewBlueGreenDeployV2JobCtl(job, workflowCtx, ack, logger)
	case string(config.JobK8sBlueGreenRelease):
		jobCtl = NewBlueGreenReleaseV2JobCtl(job, workflowCtx, ack, logger)
	case string(config.JobK8sGrayRelease):
		jobCtl = NewGrayReleaseJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobK8sGrayRollback):
		jobCtl = NewGrayRollbackJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobK8sPatch):
		jobCtl = NewK8sPatchJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobIstioRelease):
		jobCtl = NewIstioReleaseJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobIstioRollback):
		jobCtl = NewIstioRollbackJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobUpdateEnvIstioConfig):
		jobCtl = NewUpdateEnvIstioConfigJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobJira):
		jobCtl = NewJiraJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobNacos):
		jobCtl = NewNacosJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobPingCode):
		jobCtl = NewPingCodeJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobTapd):
		jobCtl = NewTapdJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobApollo):
		jobCtl = NewApolloJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobMeegoTransition):
		jobCtl = NewMeegoTransitionJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobWorkflowTrigger):
		jobCtl = NewWorkflowTriggerJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobOfflineService):
		jobCtl = NewOfflineServiceJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobMseGrayRelease):
		jobCtl = NewMseGrayReleaseJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobMseGrayOffline):
		jobCtl = NewMseGrayOfflineJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobGuanceyunCheck):
		jobCtl = NewGuanceyunCheckJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobGrafana):
		jobCtl = NewGrafanaJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobJenkins):
		jobCtl = NewJenkinsJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobSQL):
		jobCtl = NewSQLJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobBlueKing):
		jobCtl = NewBlueKingJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobApproval):
		jobCtl = NewApprovalJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobAIReleaseSpecialist):
		jobCtl = NewAIReleaseSpecialistJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobAI):
		jobCtl = NewAIJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobNotification):
		jobCtl = NewNotificationJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobSAEDeploy):
		jobCtl = NewSAEDeployJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobApisix):
		jobCtl = NewApisixJobCtl(job, workflowCtx, ack, logger)
	case string(config.JobDMS):
		jobCtl = NewDMSJobCtl(job, workflowCtx, ack, logger)
	default:
		jobCtl = NewFreestyleJobCtl(job, workflowCtx, ack, logger)
	}
	return jobCtl
}

func runJob(ctx context.Context, job *commonmodels.JobTask, workflowCtx *commonmodels.WorkflowTaskCtx, notifier *jobNotifier, logger *zap.SugaredLogger, ack func()) {
	setJobStartTimeContext(job, workflowCtx)

	// Keep the original execution timestamps when a completed job is skipped
	// during a workflow retry.
	if job.Status == config.StatusPassed || job.Status == config.StatusSkipped || job.Status == config.StatusUnstable {
		setJobFinalStatusContext(job, workflowCtx)
		return
	}

	jobCtl := initJobCtl(job, workflowCtx, logger, ack)
	defer func(jobInfo *JobCtl) {
		if err := recover(); err != nil {
			errMsg := fmt.Sprintf("job: %s panic: %v", job.Name, err)
			logger.Errorf(errMsg)
			debug.PrintStack()
			job.Status = config.StatusFailed
			job.Error = errMsg
			setJobFinalStatusContext(job, workflowCtx)
		}
		job.EndTime = time.Now().Unix()
		logger.Infof("finish job: %s,status: %s", job.Name, job.Status)
		setJobFinalStatusContext(job, workflowCtx)
		ack()
		notifier.jobFinished(job)
		if workflowCtx.IsDebug {
			logger.Infof("skip updating debug job info into db")
			return
		}
		logger.Infof("updating job info into db...")
		err := jobCtl.SaveInfo(ctx)
		if err != nil {
			logger.Errorf("update job info: %s into db error: %v", err)
		}
	}(&jobCtl)

	// Rendering is best-effort to keep the historical behavior: a failure keeps
	// the job running with unrendered variables instead of failing it.
	if err := renderJobGlobalVariables(job, workflowCtx.GlobalContextGetAll()); err != nil {
		logger.Errorf("render job global variables error: %v", err)
	}

	// remove all the unrendered variable, replacing then with empty string
	if err := removeUnrenderedVariables(job); err != nil {
		logger.Errorf("remove unrendered job variables error: %v", err)
		job.Status = config.StatusFailed
		job.Error = err.Error()
		return
	}

	// Check execute policy before running the job
	if !shouldExecuteJob(job) {
		logger.Infof("skipping job: %s due to execute policy", job.Name)
		job.Status = config.StatusSkipped
		job.StartTime = time.Now().Unix()
		job.EndTime = time.Now().Unix()
		ack()
		return
	}

	job.Status = config.StatusPrepare
	job.StartTime = time.Now().Unix()
	job.K8sJobName = getJobName(workflowCtx.WorkflowName, workflowCtx.TaskID)
	ack()

	notifier.jobStarted(job)

	logger.Infof("start job: %s,status: %s", job.Name, job.Status)

	jobCtl.Run(ctx)

	// if the job is in a failed state, do the error handling policy
	if (job.Status == config.StatusFailed || job.Status == config.StatusTimeout) && job.ErrorPolicy != nil {
		switch job.ErrorPolicy.Policy {
		case config.JobErrorPolicyStop:
			return
		case config.JobErrorPolicyIgnoreError:
			job.Status = config.StatusUnstable
		case config.JobErrorPolicyRetry:
			retryJob(ctx, workflowCtx.WorkflowName, workflowCtx.TaskID, job, jobCtl, ack, job.ErrorPolicy.MaximumRetry)
		case config.JobErrorPolicyManualCheck:
			waitForManualErrorHandling(ctx, workflowCtx, job, ack, logger)
		}
	}
}

func sendJobNotifications(workflowCtx *commonmodels.WorkflowTaskCtx, job *commonmodels.JobTask, status config.Status, logger *zap.SugaredLogger) {
	sendJobGroupNotifications(workflowCtx, []*commonmodels.JobTask{job}, status, logger)
}

func sendJobGroupNotifications(workflowCtx *commonmodels.WorkflowTaskCtx, jobs []*commonmodels.JobTask, status config.Status, logger *zap.SugaredLogger) {
	if workflowCtx == nil || len(jobs) == 0 {
		return
	}
	primary := jobs[0]
	if primary == nil || !instantmessage.HasTaskNotifyCtls(primary.NotifyCtls, status) {
		return
	}

	statusTextKeyOverride := ""
	if status == config.StatusPrepare {
		statusTextKeyOverride = "taskStatusExecutionStarted"
	} else if status == config.StatusWaitingApprove {
		statusTextKeyOverride = "taskStatusManualApproval"
	}

	if err := sendTaskNotifications(&instantmessage.TaskNotifyInput{
		WorkflowName:            workflowCtx.WorkflowName,
		TaskID:                  workflowCtx.TaskID,
		Job:                     primary,
		Jobs:                    jobs,
		NotifyCtls:              primary.NotifyCtls,
		Status:                  status,
		StatusTextKeyOverride:   statusTextKeyOverride,
		RecipientRuntimeContext: workflowCtx.GlobalContextGetAll(),
	}); err != nil {
		logger.Errorf("send task notification failed, job: %s, status: %s, error: %v", primary.Name, status, err)
	}
}

// jobNotifier groups the split JobTasks of one original workflow job (e.g. a
// build job with one JobTask per service) so that each original job produces a
// single start notification and a single aggregated final notification.
type jobNotifier struct {
	workflowCtx *commonmodels.WorkflowTaskCtx
	logger      *zap.SugaredLogger

	mu     sync.Mutex
	groups map[string]*jobNotifyGroup
}

type jobNotifyGroup struct {
	jobs      []*commonmodels.JobTask
	snapshots []*commonmodels.JobTask
	prepared  bool
	finished  int
	notified  bool
}

func newJobNotifier(jobs []*commonmodels.JobTask, workflowCtx *commonmodels.WorkflowTaskCtx, logger *zap.SugaredLogger) *jobNotifier {
	notifier := &jobNotifier{
		workflowCtx: workflowCtx,
		logger:      logger,
		groups:      map[string]*jobNotifyGroup{},
	}
	for _, job := range jobs {
		key := jobNotifyGroupKey(job)
		group, ok := notifier.groups[key]
		if !ok {
			group = &jobNotifyGroup{}
			notifier.groups[key] = group
		}
		group.jobs = append(group.jobs, job)
		group.snapshots = append(group.snapshots, snapshotJobTask(job))
	}
	return notifier
}

func snapshotJobTask(job *commonmodels.JobTask) *commonmodels.JobTask {
	if job == nil {
		return nil
	}
	copied := *job
	return &copied
}

func (g *jobNotifyGroup) updateSnapshot(job *commonmodels.JobTask) {
	for i, original := range g.jobs {
		if original == job {
			g.snapshots[i] = snapshotJobTask(job)
			return
		}
	}
}

func (g *jobNotifyGroup) jobSnapshots() []*commonmodels.JobTask {
	return append([]*commonmodels.JobTask(nil), g.snapshots...)
}

func jobNotifyGroupKey(job *commonmodels.JobTask) string {
	if job.OriginName != "" {
		return job.OriginName
	}
	return job.Name
}

func (n *jobNotifier) jobStarted(job *commonmodels.JobTask) {
	n.mu.Lock()
	group := n.groups[jobNotifyGroupKey(job)]
	if group == nil || group.prepared {
		n.mu.Unlock()
		return
	}
	group.prepared = true
	group.updateSnapshot(job)
	jobs := group.jobSnapshots()
	n.mu.Unlock()

	sendJobGroupNotifications(n.workflowCtx, jobs, config.StatusPrepare, n.logger)
}

func (n *jobNotifier) jobFinished(job *commonmodels.JobTask) {
	n.mu.Lock()
	group := n.groups[jobNotifyGroupKey(job)]
	if group == nil || group.notified {
		n.mu.Unlock()
		return
	}
	group.finished++
	group.updateSnapshot(job)
	if group.finished < len(group.jobs) {
		n.mu.Unlock()
		return
	}
	group.notified = true
	jobs := group.jobSnapshots()
	status := aggregateJobNotifyStatus(jobs)
	n.mu.Unlock()

	sendJobGroupNotifications(n.workflowCtx, jobs, status, n.logger)
}

// flush sends final notifications for groups whose remaining jobs will never
// run, e.g. when a stage aborts after a failed job.
func (n *jobNotifier) flush() {
	type notification struct {
		jobs   []*commonmodels.JobTask
		status config.Status
	}

	n.mu.Lock()
	pending := make([]notification, 0, len(n.groups))
	for _, group := range n.groups {
		if group.notified || group.finished == 0 {
			continue
		}
		group.notified = true
		jobs := group.jobSnapshots()
		pending = append(pending, notification{jobs: jobs, status: aggregateJobNotifyStatus(jobs)})
	}
	n.mu.Unlock()

	for _, item := range pending {
		sendJobGroupNotifications(n.workflowCtx, item.jobs, item.status, n.logger)
	}
}

func aggregateJobNotifyStatus(jobs []*commonmodels.JobTask) config.Status {
	statusPriority := map[config.Status]int{
		config.StatusCancelled: 7,
		config.StatusTimeout:   6,
		config.StatusFailed:    5,
		config.StatusPause:     4,
		config.StatusReject:    3,
		config.StatusPassed:    2,
		config.StatusUnstable:  1,
		config.StatusSkipped:   0,
	}

	aggregated := jobs[0].Status
	aggregatedPriority := -1
	for _, job := range jobs {
		priority, ok := statusPriority[job.Status]
		if !ok {
			continue
		}
		if priority > aggregatedPriority {
			aggregated = job.Status
			aggregatedPriority = priority
		}
	}
	return aggregated
}

func retryJob(ctx context.Context, workflowName string, taskID int64, job *commonmodels.JobTask, jobCtl JobCtl, ack func(), maxRetry int) {
	retryCount := 1

retryLoop:
	for retryCount <= maxRetry {
		select {
		case <-ctx.Done():
			job.Status = config.StatusCancelled
			job.Error = fmt.Sprintf("controller shutdown, marking job as cancelled.")
			return
		default:
			time.Sleep(10 * time.Second)
			job.RetryCount = retryCount
			job.Status = config.StatusPrepare
			job.StartTime = time.Now().Unix()
			job.K8sJobName = getJobName(workflowName, taskID)
			ack()

			jobCtl.Run(ctx)

			if job.Status == config.StatusPassed {
				break retryLoop
			}

			retryCount++
		}
	}
}

func waitForManualErrorHandling(ctx context.Context, workflowCtx *commonmodels.WorkflowTaskCtx, job *commonmodels.JobTask, ack func(), logger *zap.SugaredLogger) {
	originalStatus := job.Status
	job.Status = config.StatusManualApproval
	ack()
	sendJobNotifications(workflowCtx, job, config.StatusWaitingApprove, logger)

	for {
		time.Sleep(1 * time.Second)
		select {
		case <-ctx.Done():
			job.Status = config.StatusCancelled
			job.Error = fmt.Sprintf("controller shutdown, marking job as cancelled.")
			return
		default:
			decision, userID, username, err := workflowtool.GetJobErrorHandlingDecision(workflowCtx.WorkflowName, job.Name, workflowCtx.TaskID)
			if err != nil {
				continue
			}

			switch decision {
			case workflowtool.JobErrorDecisionIgnore:
				job.Status = config.StatusUnstable
				job.ErrorHandlerUserID = userID
				job.ErrorHandlerUserName = username
				ack()
				return
			case workflowtool.JobErrorDecisionReject:
				job.Status = originalStatus
				job.ErrorHandlerUserID = userID
				job.ErrorHandlerUserName = username
				ack()
				return
			default:
				continue
			}
		}
	}
}

func RunJobs(ctx context.Context, jobs []*commonmodels.JobTask, workflowCtx *commonmodels.WorkflowTaskCtx, concurrency int, logger *zap.SugaredLogger, ack func()) {
	notifier := newJobNotifier(jobs, workflowCtx, logger)
	defer notifier.flush()

	if concurrency == 1 {
		for _, job := range jobs {
			runJob(ctx, job, workflowCtx, notifier, logger, ack)
			if jobStatusFailed(job.Status) {
				return
			}
		}
		return
	}
	jobPool := NewPool(ctx, jobs, workflowCtx, notifier, concurrency, logger, ack)
	jobPool.Run()
}

func CleanWorkflowJobs(ctx context.Context, workflowTask *commonmodels.WorkflowTask, workflowCtx *commonmodels.WorkflowTaskCtx, logger *zap.SugaredLogger, ack func()) {
	for _, stage := range workflowTask.Stages {
		for _, job := range stage.Jobs {
			if workflowTask.Status == config.StatusPause && job.JobType == string(config.JobK8sBlueGreenRelease) && job.Status == "" {
				continue
			}

			jobCtl := initJobCtl(job, workflowCtx, logger, ack)
			jobCtl.Clean(ctx)
		}
	}
}

func CleanPendingBlueGreenReleaseJobs(ctx context.Context, workflowTask *commonmodels.WorkflowTask, workflowCtx *commonmodels.WorkflowTaskCtx, logger *zap.SugaredLogger, ack func()) {
	for _, stage := range workflowTask.Stages {
		for _, job := range stage.Jobs {
			if job.JobType != string(config.JobK8sBlueGreenRelease) || job.Status != "" {
				continue
			}

			jobCtl := initJobCtl(job, workflowCtx, logger, ack)
			jobCtl.Clean(ctx)
		}
	}
}

// Pool is a worker group that runs a number of tasks at a
// configured concurrency.
type Pool struct {
	Jobs        []*commonmodels.JobTask
	workflowCtx *commonmodels.WorkflowTaskCtx
	notifier    *jobNotifier
	concurrency int
	jobsChan    chan *commonmodels.JobTask
	logger      *zap.SugaredLogger
	ack         func()
	ctx         context.Context
	wg          sync.WaitGroup
}

// NewPool initializes a new pool with the given tasks and
// at the given concurrency.
func NewPool(ctx context.Context, jobs []*commonmodels.JobTask, workflowCtx *commonmodels.WorkflowTaskCtx, notifier *jobNotifier, concurrency int, logger *zap.SugaredLogger, ack func()) *Pool {
	return &Pool{
		Jobs:        jobs,
		concurrency: concurrency,
		workflowCtx: workflowCtx,
		notifier:    notifier,
		jobsChan:    make(chan *commonmodels.JobTask),
		logger:      logger,
		ack:         ack,
		ctx:         ctx,
	}
}

// Run runs all job within the pool and blocks until it's
// finished.
func (p *Pool) Run() {
	for i := 0; i < p.concurrency; i++ {
		go p.work()
	}

	p.wg.Add(len(p.Jobs))
	for _, task := range p.Jobs {
		p.jobsChan <- task
	}

	// all workers return
	close(p.jobsChan)

	p.wg.Wait()
}

// The work loop for any single goroutine.
func (p *Pool) work() {
	for job := range p.jobsChan {
		runJob(p.ctx, job, p.workflowCtx, p.notifier, p.logger, p.ack)
		p.wg.Done()
	}
}

func saveFile(src io.Reader, localFile string) error {
	out, err := os.Create(localFile)
	if err != nil {
		return err
	}

	defer out.Close()

	_, err = io.Copy(out, src)
	return err
}

func getJobName(workflowName string, taskID int64) string {
	// max lenth of workflowName was 32, so job name was unique in one task.
	base := strings.Replace(
		strings.ToLower(
			fmt.Sprintf(
				"%s-%d-",
				workflowName,
				taskID,
			),
		),
		"_", "-", -1,
	)
	return rand.GenerateName(base)
}

func jobStatusFailed(status config.Status) bool {
	if status == config.StatusCancelled || status == config.StatusFailed || status == config.StatusTimeout || status == config.StatusReject {
		return true
	}
	return false
}

func logError(job *commonmodels.JobTask, msg string, logger *zap.SugaredLogger) {
	logger.Error(msg)
	job.Status = config.StatusFailed
	job.Error = msg
}

func getMatchedRegistries(image string, registries []*commonmodels.RegistryNamespace) []*commonmodels.RegistryNamespace {
	resp := []*commonmodels.RegistryNamespace{}
	for _, registry := range registries {
		registryPrefix := registry.RegAddr
		if len(registry.Namespace) > 0 {
			registryPrefix = fmt.Sprintf("%s/%s", registry.RegAddr, registry.Namespace)
		}
		registryPrefix = strings.TrimPrefix(registryPrefix, "http://")
		registryPrefix = strings.TrimPrefix(registryPrefix, "https://")
		if strings.HasPrefix(image, registryPrefix) {
			resp = append(resp, registry)
		}
	}
	return resp
}

// evaluateExecuteRule evaluates a single execute rule against the global context
func evaluateExecuteRule(rule *commonmodels.JobExecuteRule) bool {
	ruleValue := rule.Value
	value := rule.Field

	log.Infof("value: %s", value)
	log.Infof("ruleValue: %s", ruleValue)

	switch rule.Verb {
	case string(config.ApplicationFilterActionEq):
		return value == ruleValue
	case string(config.ApplicationFilterActionNe):
		return value != ruleValue
	case string(config.ApplicationFilterActionBeginsWith):
		return strings.HasPrefix(value, ruleValue)
	case string(config.ApplicationFilterActionNotBeginsWith):
		return !strings.HasPrefix(value, ruleValue)
	case string(config.ApplicationFilterActionEndsWith):
		return strings.HasSuffix(value, ruleValue)
	case string(config.ApplicationFilterActionNotEndsWith):
		return !strings.HasSuffix(value, ruleValue)
	case string(config.ApplicationFilterActionContains):
		return strings.Contains(value, ruleValue)
	case string(config.ApplicationFilterActionNotContains):
		return !strings.Contains(value, ruleValue)
	default:
		return false
	}
}

// setJobStartTimeContext sets the global context variable for job start time
// Format: .job.<jobKey>.util.startTime
func setJobStartTimeContext(job *commonmodels.JobTask, workflowCtx *commonmodels.WorkflowTaskCtx) {
	startTimeStr := fmt.Sprintf("%d", job.StartTime)
	contextKey := fmt.Sprintf("{{.job.%s.util.startTime}}", job.Key)
	workflowCtx.GlobalContextSet(contextKey, startTimeStr)
}

// setJobStatusContext sets the global context variable for job status
// Format: .job.<jobKey>.status
func setJobFinalStatusContext(job *commonmodels.JobTask, workflowCtx *commonmodels.WorkflowTaskCtx) {
	statusStr := string(job.Status)
	contextKey := fmt.Sprintf("{{.job.%s.status}}", job.Key)
	workflowCtx.GlobalContextSet(contextKey, statusStr)
}

// shouldExecuteJob determines whether a job should be executed based on its execute policy
func shouldExecuteJob(job *commonmodels.JobTask) bool {
	if job.ExecutePolicy == nil || len(job.ExecutePolicy.Rules) == 0 {
		// No execute policy means the job should run
		return true
	}

	var rulesMatch bool

	matchRule := job.ExecutePolicy.MatchRule
	if matchRule == "" {
		matchRule = config.JobExecutePolicyMatchRuleAll
	}

	switch matchRule {
	case config.JobExecutePolicyMatchRuleAny:
		rulesMatch = false
		for _, rule := range job.ExecutePolicy.Rules {
			if evaluateExecuteRule(rule) {
				rulesMatch = true
				break
			}
		}
	case config.JobExecutePolicyMatchRuleAll:
		fallthrough
	default:
		rulesMatch = true
		for _, rule := range job.ExecutePolicy.Rules {
			if !evaluateExecuteRule(rule) {
				rulesMatch = false
				break
			}
		}
	}

	if job.ExecutePolicy.Type == config.JobExecutePolicyTypeSkip {
		return !rulesMatch
	} else if job.ExecutePolicy.Type == config.JobExecutePolicyTypeExecute {
		return rulesMatch
	}

	return true
}
