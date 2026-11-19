package httpapi

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"agentflow/internal/domain"
)

func TestLocalSandboxRunUsesResponsibleUsersExecutionTarget(t *testing.T) {
	f := cvBNewHTTPFixture(t)
	f.e.ConfigureExecution("control-plane", "server", time.Minute, false)
	workflow := domain.WorkflowDefinition{ID: "local-sop", Name: "Local SOP", ProjectID: "platform", SandboxProfileID: "local",
		Nodes: []domain.WorkflowNode{{ID: "review", Name: "Review", Type: "approval"}},
	}
	if err := f.s.PutWorkflow(workflow); err != nil {
		t.Fatal(err)
	}
	start := func(mode, runnerID string) string {
		t.Helper()
		response := cvBRequest(t, f, http.MethodPost, "/api/runs", map[string]string{
			"workflowId": workflow.ID, "projectId": "platform", "input": "Run locally",
		}, true)
		var created domain.Run
		if response.Code != http.StatusCreated || json.Unmarshal(response.Body.Bytes(), &created) != nil {
			t.Fatalf("start local SOP: HTTP %d %s", response.Code, response.Body.String())
		}
		run, ok := f.s.RunState(created.ID)
		if !ok || run.WorkflowSnapshot.SandboxSnapshot == nil || run.WorkflowSnapshot.SandboxSnapshot.Profile.Driver != "local" ||
			run.ExecutionContext.ResponsibleUserID != f.user.ID || run.ExecutionContext.ExecutionMode != mode ||
			run.ExecutionContext.ExecutionRunnerID != runnerID {
			t.Fatalf("unexpected sandbox or execution target: %+v", run)
		}
		return run.ID
	}
	first := start(domain.ExecutionModeCloud, "")
	runner := domain.Runner{ID: "personal-runner", OwnerUserID: f.user.ID, Status: domain.RunnerStatusOnline}
	if err := f.s.PutRunner(runner); err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetDefaultRunner(f.user.ID, runner.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	start(domain.ExecutionModeRunner, runner.ID)
	if run, _ := f.s.RunState(first); run.ExecutionContext.ExecutionMode != domain.ExecutionModeCloud {
		t.Fatalf("changing the default moved a previous run: %+v", run.ExecutionContext)
	}
}

func TestRunReadAnalyticsAndActionBranches(t *testing.T) {
	f := cvBNewHTTPFixture(t)
	now := time.Now().UTC()
	run := domain.Run{
		ID: "cvb-run-more", WorkflowID: "wf", Status: "succeeded", Input: strings.Repeat("i", 700),
		ExecutionContext: domain.TelemetryContext{ProjectID: "platform", ResponsibleUserID: f.user.ID},
		WorkflowSnapshot: domain.WorkflowDefinition{ID: "wf", Name: "Workflow", CollaborationMode: "pipeline",
			Nodes: []domain.WorkflowNode{{ID: "n", Name: "Node", Type: "script"}}},
		Nodes:     map[string]*domain.NodeRun{"n": {NodeID: "n", Status: "succeeded", Output: "done"}},
		Events:    []domain.RunEvent{{NodeID: "n", Type: "done", Message: "finished", Timestamp: now}},
		Logs:      []domain.LogRecord{{Sequence: 1, Timestamp: now, Stream: "stdout", Body: "hello", Context: domain.TelemetryContext{NodeID: "n"}}},
		Telemetry: []domain.TelemetryEvent{{Sequence: 1, Timestamp: now, Name: "activity", Context: domain.TelemetryContext{NodeID: "n"}}},
		Artifacts: []domain.Artifact{{ID: "a", Name: "report", MediaType: "text/markdown", Content: "# report", SHA256: "abc"}},
		CreatedAt: now, UpdatedAt: now,
	}
	if err := f.s.PutRun(run); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method, path string
		body         any
		want         int
	}{
		{http.MethodGet, "/api/analytics?from=bad", nil, 400},
		{http.MethodGet, "/api/analytics?to=bad", nil, 400},
		{http.MethodGet, "/api/analytics?origin=bad", nil, 400},
		{http.MethodGet, "/api/analytics?origin=all&requirementsOnly=1", nil, 200},
		{http.MethodGet, "/api/workflow-metrics?projectId=platform", nil, 200},
		{http.MethodGet, "/api/runs?responsible=me&projectId=platform", nil, 200},
		{http.MethodGet, "/api/runs/cvb-run-more", nil, 200},
		{http.MethodGet, "/api/runs/missing", nil, 404},
		{http.MethodGet, "/api/runs/missing/telemetry", nil, 404},
		{http.MethodGet, "/api/runs/cvb-run-more/telemetry?expanded=true&after=0&limit=1", nil, 200},
		{http.MethodGet, "/api/runs/missing/logs", nil, 404},
		{http.MethodGet, "/api/runs/cvb-run-more/logs?nodeId=n&before=99&limit=1", nil, 200},
		{http.MethodGet, "/api/runs/cvb-run-more/logs.txt?nodeId=n", nil, 200},
		{http.MethodGet, "/api/runs/missing/logs.txt", nil, 404},
		{http.MethodGet, "/api/runs/cvb-run-more/artifacts/a", nil, 200},
		{http.MethodGet, "/api/runs/cvb-run-more/artifacts/missing", nil, 404},
		{http.MethodPost, "/api/runs/missing/approve", map[string]any{"nodeId": "n"}, 400},
		{http.MethodPost, "/api/runs/missing/reject", map[string]any{"nodeId": "n"}, 400},
		{http.MethodPost, "/api/runs/missing/decline-retry", map[string]any{"nodeId": "n"}, 400},
		{http.MethodPost, "/api/runs/missing/cancel", nil, 400},
		{http.MethodPost, "/api/runs/missing/pause", nil, 400},
		{http.MethodPost, "/api/runs/missing/refresh-sop", nil, 400},
		{http.MethodPost, "/api/runs/missing/pass", map[string]any{"nodeId": "n"}, 400},
	} {
		rec := cvBRequest(t, f, tc.method, tc.path, tc.body, true)
		if rec.Code != tc.want {
			t.Errorf("%s %s = %d want %d: %s", tc.method, tc.path, rec.Code, tc.want, rec.Body.String())
		}
	}
}
