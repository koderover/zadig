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

package job

import (
	"context"
	"fmt"
	"io"
	"io/ioutil"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/koderover/zadig/v2/pkg/cli/zadig-agent/config"
	"github.com/koderover/zadig/v2/pkg/cli/zadig-agent/helper/log"
	"github.com/koderover/zadig/v2/pkg/cli/zadig-agent/internal/agent/reporter"
	"github.com/koderover/zadig/v2/pkg/cli/zadig-agent/internal/agent/step"
	"github.com/koderover/zadig/v2/pkg/cli/zadig-agent/internal/common"
	"github.com/koderover/zadig/v2/pkg/cli/zadig-agent/internal/common/types"
	"github.com/koderover/zadig/v2/pkg/cli/zadig-agent/internal/network"
	jobctl "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/service/workflowcontroller/jobcontroller"
	"github.com/koderover/zadig/v2/pkg/types/job"
)

func NewJobExecutor(ctx context.Context, job *types.ZadigJobTask, client *network.ZadigClient, reporterCancel context.CancelFunc) *JobExecutor {
	result := types.NetJobExecuteResult(&types.JobInfo{ProjectName: job.ProjectName, WorkflowName: job.WorkflowName, JobID: job.ID, JobName: job.JobName})
	result.SetStatus(common.StatusPrepare)

	cancel := new(bool)
	return &JobExecutor{
		Ctx:            ctx,
		Job:            job,
		Client:         client,
		Reporter:       reporter.NewJobReporter(result, client, cancel),
		JobResult:      result,
		Cancel:         cancel,
		FinishedChan:   make(chan struct{}, 1),
		ReporterCancel: reporterCancel,
	}
}

type JobExecutor struct {
	Ctx              context.Context
	Wg               *sync.WaitGroup
	Cmd              *common.Command
	Job              *types.ZadigJobTask
	JobCtx           *jobctl.JobContext
	Client           *network.ZadigClient
	Logger           *log.JobLogger
	Writer           *io.Writer
	Reporter         *reporter.JobReporter
	DockerHost       string
	JobResult        *types.JobExecuteResult
	OutputsJsonBytes []byte
	Cancel           *bool
	FinishedChan     chan struct{}
	ReporterCancel   context.CancelFunc
	Dirs             *types.AgentWorkDirs
}

// BeforeExecute init execute context and command
func (e *JobExecutor) BeforeExecute() error {
	err := e.initJobContext()
	if err != nil {
		log.Errorf("failed to init job context, error: %v", err)
		return err
	}

	err = e.InitWorkDirectory()
	if err != nil {
		log.Errorf("failed to init work directory, error: %v", err)
		return err
	}

	// Download files if any are specified
	err = e.downloadJobFiles()
	if err != nil {
		log.Errorf("failed to download job files, error: %v", err)
		return err
	}

	return nil
}

func (e *JobExecutor) initJobContext() error {
	if e.Job.ProjectName == "" {
		return fmt.Errorf("project name is empty")
	}
	if e.Job.WorkflowName == "" {
		return fmt.Errorf("workflow name is empty")
	}
	if e.Job.TaskID == 0 {
		return fmt.Errorf("workflow task id is empty")
	}
	if e.Job.JobName == "" {
		return fmt.Errorf("job name is empty")
	}

	if e.Job.JobCtx == "" {
		return fmt.Errorf("job context is empty")
	}

	jobCtx := new(jobctl.JobContext)
	if err := jobCtx.Decode(e.Job.JobCtx); err != nil {
		return fmt.Errorf("decode job context error: %v", err)
	}

	if jobCtx == nil {
		return fmt.Errorf("job context is nil")
	}
	e.JobCtx = jobCtx

	return nil
}

func (e *JobExecutor) InitWorkDirectory() error {
	workDir := config.GetActiveWorkDirectory()
	e.Dirs = &types.AgentWorkDirs{
		WorkDir: workDir,
	}

	if e.Job != nil && e.Job.ProjectName != "" && e.Job.WorkflowName != "" && e.Job.JobName != "" {
		// init default work directory
		e.Dirs.Workspace = filepath.Join(workDir, fmt.Sprintf("/%s/%s/%s/%s", e.Job.ProjectName, e.Job.WorkflowName, fmt.Sprintf("%d", e.Job.TaskID), e.Job.JobName))
	}

	// ------------------------------------------------- init cache dir -------------------------------------------------
	cacheDir, err := config.GetCacheDir(workDir)
	if err != nil {
		return fmt.Errorf("failed to generate cache directory, error: %v", err)
	}
	e.Dirs.CacheDir = cacheDir

	// ------------------------------------------------- init workspace -------------------------------------------------
	if _, err := os.Stat(e.Dirs.Workspace); os.IsNotExist(err) {
		err := os.MkdirAll(e.Dirs.Workspace, os.ModePerm)
		if err != nil {
			return fmt.Errorf("failed to create workspace, error: %v", err)
		}
	}

	// check the job whether job use cache and init workspace by cache
	if e.JobCtx.Cache != nil && e.JobCtx.Cache.CacheEnable {
		cacheDest, copyContents := resolveCachePath(e.JobCtx.Cache, e.Dirs.Workspace)
		if !copyContents {
			cacheDest = filepath.Dir(cacheDest)
		}
		if err := os.MkdirAll(cacheDest, os.ModePerm); err != nil {
			return fmt.Errorf("failed to create cache restore directory %s, error: %v", cacheDest, err)
		}
		ReadCache(*e.Job, cacheDest, e.Dirs.CacheDir, copyContents, log.GetSimpleLogger())
	}

	// ------------------------------------------- init agent job log tmp dir -------------------------------------------
	// init job log job
	logDir, err := config.GetJobLogFilePath(workDir, *e.Job)
	if err != nil {
		return fmt.Errorf("failed to generate job log directory, error: %v", err)
	}
	if err := os.MkdirAll(logDir, os.ModePerm); err != nil {
		return fmt.Errorf("failed to create job log tmp directory, error: %v", err)
	}
	filePath := filepath.Join(logDir, fmt.Sprintf("%s.log", e.Job.JobName))
	// remove old log file if exists
	if _, err := os.Stat(filePath); err == nil {
		if err := os.Remove(filePath); err != nil {
			return fmt.Errorf("failed to remove log file: %v", err)
		}
	}
	// create new file
	file, err := os.Create(filePath)
	if err != nil {
		return fmt.Errorf("failed to create log file: %v", err)
	}
	defer func() {
		err := file.Close()
		if err != nil {
			log.Errorf("failed to close log file: %v", err)
		}
	}()
	e.Logger = log.NewJobLogger(filePath)
	e.Dirs.JobLogPath = filePath
	e.Reporter.Logger = e.Logger

	// --------------------------------------------- init job script tmp dir ---------------------------------------------
	jobScriptTmpDir, err := config.GetJobScriptTmpDir(workDir, *e.Job)
	if err != nil {
		return fmt.Errorf("failed to generate job script tmp directory, error: %v", err)
	}
	if _, err := os.Stat(jobScriptTmpDir); err == nil {
		if err := os.RemoveAll(jobScriptTmpDir); err != nil {
			return fmt.Errorf("failed to delete job script dir, error: %v", err)
		}
	}
	if err := os.MkdirAll(jobScriptTmpDir, os.ModePerm); err != nil {
		return fmt.Errorf("failed to create job script tmp directory, error: %v", err)
	}
	e.Dirs.JobScriptDir = jobScriptTmpDir

	// -------------------------------------------- init job output tmp dir ---------------------------------------------
	outputDir, err := config.GetJobOutputsTmpDir(workDir, *e.Job)
	if err != nil {
		return fmt.Errorf("failed to generate job outputs tmp directory, error: %v", err)
	}
	if _, err := os.Stat(outputDir); err == nil {
		if err := os.RemoveAll(outputDir); err != nil {
			return fmt.Errorf("failed to delete job output dir, error: %v", err)
		}
	}
	if err := os.MkdirAll(outputDir, os.ModePerm); err != nil {
		return fmt.Errorf("failed to create job output tmp directory, error: %v", err)
	}
	e.Dirs.JobOutputsDir = outputDir

	return nil
}

func (e *JobExecutor) Execute() {
	if e.Job == nil {
		e.JobResult.SetError(fmt.Errorf("job is nil"))
		return
	}
	var err error

	start := time.Now()
	e.JobResult.SetStartTime(start.Unix())
	e.JobResult.SetStatus(common.StatusRunning)

	defer func() {
		e.ReporterCancel()

		if outputs, err := e.getJobOutputVars(); err != nil {
			e.Logger.Errorf("failed to collect job result, error: %w", err)
			e.JobResult.SetError(fmt.Errorf("failed to collect job result, error: %s", err))
		} else {
			err = e.JobResult.SetOutputs(outputs)
			if err != nil {
				e.Logger.Errorf("failed to set job outputs, error: %w", err)
				e.JobResult.SetError(fmt.Errorf("failed to set job outputs, error: %s", err))
			}
		}

		e.Logger.Printf("====================== Job Executor End. Duration: %.2f seconds ======================\n", time.Since(start).Seconds())
		e.Logger.Sync()
	}()
	e.Logger.Printf("====================== Job Executor Start ======================\n")
	if e.CheckZadigCancel() {
		err = fmt.Errorf("user cancel job %s", e.Job.JobName)
		e.Logger.Errorf(err.Error())
		e.JobResult.SetError(err)
		return
	}

	err = e.run()
	if err != nil {
		e.Logger.Errorf(fmt.Sprintf("failed to execute job, error: %v", err))
		e.JobResult.SetError(err)
		return
	}
}

func (e *JobExecutor) run() error {
	hasFailed := false
	var respErr error

	for _, stepInfo := range e.JobCtx.Steps {
		if e.CheckZadigCancel() {
			return fmt.Errorf("user cancel job %s", e.Job.JobName)
		}
		if hasFailed && !stepInfo.Onfailure {
			continue
		}
		if err := step.RunStep(e.Ctx, e.JobCtx, stepInfo, e.Dirs, e.getUserEnvs(), e.JobCtx.SecretEnvs, e.Logger); err != nil {
			hasFailed = true
			respErr = err
		}
	}
	return respErr
}

func (e *JobExecutor) getUserEnvs() []string {
	envs := os.Environ()
	envs = append(envs,
		"CI=true",
		"ZADIG=true",
		fmt.Sprintf("HOME=%s", config.Home()),
		fmt.Sprintf("WORKSPACE=%s", e.Dirs.Workspace),
	)

	//e.JobCtx.Paths = strings.Replace(e.JobCtx.Paths, "$HOME", config.Home(), -1)
	//envs = append(envs, fmt.Sprintf("PATH=%s", e.JobCtx.Paths))
	envs = append(envs, fmt.Sprintf("DOCKER_HOST=%s", e.DockerHost))
	envs = append(envs, e.JobCtx.Envs...)
	envs = append(envs, e.JobCtx.SecretEnvs...)
	// share output var between steps.
	outputs, err := e.getJobOutputVars()
	if err != nil {
		log.Errorf("get job output vars error: %v", err)
	}
	for _, output := range outputs {
		envs = append(envs, fmt.Sprintf("%s=%s", output.Name, output.Value))
	}

	return envs
}

func (e *JobExecutor) AfterExecute() error {
	log.Infof("start project %s workflow %s job %s AfterExecute stage", e.Job.ProjectName, e.Job.WorkflowName, e.Job.JobName)
	defer e.cleanup()

	// -------------------------------------------------- save job cache ------------------------------------------------
	if e.shouldWriteCache() {
		src, copyContents := resolveCachePath(e.JobCtx.Cache, e.Dirs.Workspace)

		if copyContents {
			if _, err := os.Stat(src); os.IsNotExist(err) {
				log.Errorf("user custom cache path %s does not exist in workspace %s", e.JobCtx.Cache.CacheUserDir, e.Dirs.Workspace)
				return fmt.Errorf("user custom cache path %s does not exist in workspace %s", e.JobCtx.Cache.CacheUserDir, e.Dirs.Workspace)
			}
		}

		var cachePath string
		if copyContents {
			cachePath = filepath.Join(e.Dirs.CacheDir, e.Job.ProjectName, e.Job.WorkflowName, e.Job.JobName)
		} else {
			cachePath = filepath.Join(e.Dirs.CacheDir, e.Job.ProjectName, e.Job.WorkflowName)
		}
		WriteCache(*e.Job, src, cachePath, copyContents, log.GetSimpleLogger())
	}

	// ------------------------------------------------ report all job log ----------------------------------------------
	for {
		logStr, EOFErr, err := e.Reporter.GetJobLog()
		if err == nil {
			resp, err := e.Reporter.ReportWithData(
				&types.JobExecuteResult{
					JobInfo: e.JobResult.JobInfo,
					Status:  e.JobResult.Status,
					Log:     logStr,
					Error:   e.JobResult.Error,
				})
			if err != nil {
				log.Errorf("report workflow %s job %s log error: %v", e.Job.WorkflowName, e.Job.JobName, err)
				return nil
			}

			if resp != nil && (resp.JobStatus == common.StatusCancelled.String() || resp.JobStatus == common.StatusTimeout.String()) {
				*e.Cancel = true
				return nil
			}

			if EOFErr {
				log.Infof("report workflow %s job %s log finished", e.Job.WorkflowName, e.Job.JobName)
				break
			}
		} else {
			log.Errorf("failed to get job log, error: %s", err)
			break
		}
	}

	return nil
}

func (e *JobExecutor) shouldWriteCache() bool {
	return e.JobCtx != nil && e.JobCtx.Cache != nil && e.JobCtx.Cache.CacheEnable && !e.CheckZadigCancel()
}

// resolveCachePath returns the configured cache directory and whether only its contents
// should be copied. Empty cache_dir_type is kept compatible with older jobs that
// persisted cache_user_dir without persisting the type.
func resolveCachePath(cacheConfig *jobctl.JobCacheConfig, workspace string) (string, bool) {
	if cacheConfig == nil || cacheConfig.CacheUserDir == "" || cacheConfig.CacheDirType == common.CacheDirWorkspaceType {
		return workspace, false
	}

	cacheSource := strings.ReplaceAll(cacheConfig.CacheUserDir, "$WORKSPACE", workspace)
	cacheSource = strings.ReplaceAll(cacheSource, "${WORKSPACE}", workspace)
	if !filepath.IsAbs(cacheSource) {
		cacheSource = filepath.Join(workspace, cacheSource)
	}

	return cacheSource, true
}

func (e *JobExecutor) cleanup() {
	if e.Logger != nil {
		e.Logger.Close()
	}

	if config.GetEnableDebug() {
		return
	}

	if err := e.deleteTempFileAndDir(); err != nil {
		log.Errorf("failed to delete temp file and dir, error: %s", err)
	}
}

func (e *JobExecutor) CleanupTempFileAndDir() {
	e.cleanup()
}

func (e *JobExecutor) getJobOutputVars() ([]*job.JobOutput, error) {
	outputs := []*job.JobOutput{}
	for _, outputName := range e.JobCtx.Outputs {
		fileContents, err := ioutil.ReadFile(filepath.Join(e.Dirs.JobOutputsDir, outputName))
		if os.IsNotExist(err) {
			continue
		} else if err != nil {
			return outputs, err
		}

		value := strings.Trim(string(fileContents), "\r\n")
		outputs = append(outputs, &job.JobOutput{Name: outputName, Value: value})
	}
	return outputs, nil
}

func (e *JobExecutor) deleteTempFileAndDir() error {
	if e.Dirs == nil {
		return nil
	}

	// --------------------------------------------- delete job workspace ---------------------------------------------
	if e.Dirs.Workspace != "" {
		if err := os.RemoveAll(e.Dirs.Workspace); err != nil {
			log.Errorf("failed to delete job workspace, error: %s", err)
			return err
		}
	}

	// --------------------------------------------- delete job log file ---------------------------------------------
	if e.Dirs.JobLogPath != "" {
		if err := os.RemoveAll(filepath.Dir(e.Dirs.JobLogPath)); err != nil {
			log.Errorf("failed to delete job log file, error: %s", err)
			return err
		}
	}

	// --------------------------------------------- delete job script dir ---------------------------------------------
	if e.Dirs.JobScriptDir != "" {
		if err := os.RemoveAll(e.Dirs.JobScriptDir); err != nil {
			log.Errorf("failed to delete user script file, error: %s", err)
			return err
		}
	}

	// --------------------------------------------- delete job output dir ---------------------------------------------
	if e.Dirs.JobOutputsDir != "" {
		if err := os.RemoveAll(filepath.Dir(filepath.Dir(e.Dirs.JobOutputsDir))); err != nil {
			log.Errorf("failed to delete job output dir, error: %s", err)
			return err
		}
	}

	return nil
}

func (e *JobExecutor) StopJob() error {
	return nil
}

func (e *JobExecutor) CheckZadigCancel() bool {
	if *e.Cancel {
		return true
	}
	return false
}

// downloadJobFiles downloads all files specified in JobCtx.Files to the workspace
func (e *JobExecutor) downloadJobFiles() error {
	if len(e.JobCtx.Files) == 0 {
		return nil // No files to download
	}

	log.Infof("Starting to download %d file(s) for job %s", len(e.JobCtx.Files), e.Job.JobName)

	// Download each file using the directory info from fileInfo
	for _, fileInfo := range e.JobCtx.Files {
		if err := e.downloadSingleFile(fileInfo); err != nil {
			return fmt.Errorf("failed to download file %s (ID: %s): %v", fileInfo.FileName, fileInfo.FileID, err)
		}
	}

	e.Logger.Infof("Successfully downloaded all %d file(s) for job %s", len(e.JobCtx.Files), e.Job.JobName)
	return nil
}

// downloadSingleFile downloads a single file and updates the environment variable
func (e *JobExecutor) downloadSingleFile(fileInfo *jobctl.JobFileInfo) error {
	// Compute filename as the last segment of the provided path, and targetDir as the path without that segment.
	// Validate and normalize similarly to controller logic, preventing workspace escapes for relative inputs.
	mp := strings.TrimSpace(fileInfo.FilePath)
	if mp == "" {
		return fmt.Errorf("file env %s has empty path", fileInfo.EnvKey)
	}

	cleanMP := filepath.Clean(mp)
	fileName := filepath.Base(cleanMP)
	dirComponent := filepath.Dir(cleanMP)

	// Handle degenerate cases where Base returns "." or root
	if fileName == "." || fileName == string(os.PathSeparator) || fileName == "" {
		// Fallback to provided names
		if fileInfo.FileName != "" {
			fileName = fileInfo.FileName
		} else {
			fileName = fileInfo.EnvKey
		}
		// In this case, treat the entire cleanMP as the directory component
		dirComponent = cleanMP
	}

	var targetDir string
	if filepath.IsAbs(cleanMP) {
		targetDir = filepath.Clean(dirComponent)
	} else {
		targetDir = filepath.Clean(filepath.Join(e.Dirs.Workspace, dirComponent))
		// Ensure the cleaned path is still within the workspace
		ws := filepath.Clean(e.Dirs.Workspace)
		wsPrefix := ws
		if !strings.HasSuffix(wsPrefix, string(os.PathSeparator)) {
			wsPrefix = wsPrefix + string(os.PathSeparator)
		}
		if targetDir != ws && !strings.HasPrefix(targetDir, wsPrefix) {
			return fmt.Errorf("relative path for %s escapes workspace: %s", fileInfo.EnvKey, targetDir)
		}
	}

	targetPath := filepath.Join(targetDir, fileName)

	log.Infof("Downloading file %s (ID: %s) to %s", fileInfo.FileName, fileInfo.FileID, targetPath)

	if err := e.Client.DownloadFile(fileInfo.FileID, fileName, targetDir); err != nil {
		return fmt.Errorf("failed to download file %s: %v", fileInfo.FileName, err)
	}

	e.Logger.Infof("Successfully downloaded %s and set environment variable %s=%s", fileInfo.FileName, fileInfo.EnvKey, targetPath)
	return nil
}
