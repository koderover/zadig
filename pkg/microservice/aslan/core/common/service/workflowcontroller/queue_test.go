package workflowcontroller

import (
	"testing"

	"github.com/koderover/zadig/v2/pkg/microservice/aslan/config"
	commonmodels "github.com/koderover/zadig/v2/pkg/microservice/aslan/core/common/repository/models"
)

func TestDispatchSlotsWithDynamicConcurrency(t *testing.T) {
	tasks := []*commonmodels.WorkflowQueue{
		{WorkflowName: "wf-a", TaskID: 1, Status: config.StatusRunning},
		{WorkflowName: "wf-b", TaskID: 2, Status: config.StatusRunning},
		{WorkflowName: "wf-c", TaskID: 3, Status: config.StatusQueued},
		{WorkflowName: "wf-d", TaskID: 4, Status: config.StatusWaitingApprove},
		{WorkflowName: "wf-e", TaskID: 5, Status: config.StatusWaiting},
		{WorkflowName: "wf-f", TaskID: 6, Status: config.StatusWaiting},
	}

	waiting, globalUsed, _ := queueScheduleState(tasks)
	if len(waiting) != 2 {
		t.Fatalf("len(waiting) = %d; want 2", len(waiting))
	}
	if globalUsed != 3 {
		t.Fatalf("globalUsed = %d; want 3", globalUsed)
	}

	// Concurrency decreased below currently active count: no new slots, never negative.
	if got := dispatchSlots(1, globalUsed); got != 0 {
		t.Fatalf("dispatchSlots(1, %d) = %d; want 0", globalUsed, got)
	}

	// Concurrency equal to active count: no new slots.
	if got := dispatchSlots(3, globalUsed); got != 0 {
		t.Fatalf("dispatchSlots(3, %d) = %d; want 0", globalUsed, got)
	}

	// Concurrency increased while tasks are running: extra slots immediately available.
	if got := dispatchSlots(5, globalUsed); got != 2 {
		t.Fatalf("dispatchSlots(5, %d) = %d; want 2", globalUsed, got)
	}

	// Large increase still capped at per-round batch size.
	if got := dispatchSlots(50, globalUsed); got != workflowTaskSenderBatchSize {
		t.Fatalf("dispatchSlots(50, %d) = %d; want %d", globalUsed, got, workflowTaskSenderBatchSize)
	}
}

func TestShouldDequeueSkippedWorkflow(t *testing.T) {
	task := &commonmodels.WorkflowTask{Status: config.StatusSkipped}
	if shouldDequeueWorkflow(task) {
		t.Fatal("skipped workflow must remain queued until the final update")
	}
	task.EndTime = 1
	if !shouldDequeueWorkflow(task) {
		t.Fatal("completed skipped workflow must leave the queue")
	}
	task.Status = config.StatusRunning
	if shouldDequeueWorkflow(task) {
		t.Fatal("running workflow must remain queued")
	}
}
