package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/repo"
	"agentflow/internal/runtime"
)

func TestConfigTransferAndOwnProfile(t *testing.T) {
	t.Setenv("AGENTFLOW_AUTH_REQUIRED", "true")
	t.Setenv("AGENTFLOW_SCHEDULER_ENABLED", "false")
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := repo.OpenTest()
	must(err)
	t.Cleanup(s.Close)
	owner, err := s.CreateLocalAccount("import-owner", "old-password", false)
	must(err)
	other, err := s.CreateLocalAccount("other-owner", "other-pass", false)
	must(err)
	for _, id := range []string{"src", "dst", "other"} {
		uid := owner.ID
		if id == "other" {
			uid = other.ID
		}
		must(s.PutProject(domain.Project{ID: id, Key: strings.ToUpper(id), Name: id, OwnerID: uid}))
	}
	h := New(s, engine.New(s, runtime.NewManager(t.TempDir())), nil, "", "")
	var cookie *http.Cookie
	call := func(method, path string, body []byte, status int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost/api/"+path, bytes.NewReader(body))
		req.Header.Set("Origin", "http://localhost")
		req.Header.Set("Content-Type", "application/json")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != status {
			t.Fatalf("%s %s got %d want %d: %s", method, path, rec.Code, status, rec.Body.String())
		}
		return rec
	}
	login := func(password string, status int) *httptest.ResponseRecorder {
		return call("POST", "auth/password", []byte(`{"login":"import-owner","password":"`+password+`"}`), status)
	}
	call("GET", "auth/profile", nil, 401)
	cookie = login("old-password", 200).Result().Cookies()[0]
	call("PUT", "auth/profile", []byte(`{"id":9,"chineseName":"他人"}`), 400)
	call("PUT", "auth/profile", []byte(`{"chineseName":"测试","currentPassword":"invalid","newPassword":"new-password"}`), 400)
	call("PUT", "auth/profile", []byte(`{"chineseName":"张三","currentPassword":"old-password","newPassword":"new-password"}`), 200)
	if got := call("GET", "auth/current", nil, 200); !strings.Contains(got.Body.String(), "张三") {
		t.Fatal("session still shows old name")
	}
	cookie = nil
	login("old-password", 401)
	cookie = login("new-password", 200).Result().Cookies()[0]
	call("GET", "projects/other/config/export", nil, 403)
	call("POST", "projects/other/config/import", nil, 403)
	call("GET", "projects/other/config/export?workflowId=main", nil, 403)
	must(s.PutSandbox(domain.SandboxProfile{ID: "sb", Name: "Native", Driver: "native", ProjectID: "src", Environment: map[string]string{"API_KEY": "secret-value", "LANG": "zh"}}))
	must(s.PutRule(domain.RuleDefinition{ID: "rule", ProjectID: "src", Name: "Global", Global: true, WorkflowIDs: []string{"child"}}))
	must(s.PutSkillSnapshot(domain.SkillDefinition{ID: "sk", ProjectID: "src", Name: "Skill"}, []repo.SkillFileInput{{Path: "run.sh", Content: []byte("echo ok"), Mode: 0755}}, true))
	must(s.PutMCPServer(domain.MCPServerDefinition{ID: "mcp", Name: "MCP", ProjectID: "src", Scope: "project", Transport: "http", URL: "https://example.org/mcp?token=secret-value", Headers: map[string]string{"X-Custom": "secret-value"}}))
	must(s.PutKnowledgeConnector(domain.KnowledgeConnector{ID: "kb", Name: "Docs", OwnerUserID: owner.ID, Type: "weknora", Endpoint: "https://8.8.8.8", SecretEnc: "secret-value", Enabled: true}))
	must(s.PutAgent(domain.AgentDefinition{ID: "role", ProjectID: "src", Name: "Role", Rules: []string{"rule"}, Skills: []string{"sk"}, MCPServers: []string{"mcp"}, KnowledgeBase: true}))
	must(s.PutAgent(domain.AgentDefinition{ID: "extra", ProjectID: "src", Name: "Extra"}))
	must(s.PutAgent(domain.AgentDefinition{ID: "foreign", ProjectID: "other", Name: "secret-value"}))
	must(s.PutWorkflow(domain.WorkflowDefinition{ID: "child", ProjectID: "src", Name: "Child", SandboxProfileID: "sb", Nodes: []domain.WorkflowNode{{ID: "n", Type: "agent", AgentID: "role", KnowledgeRefs: []domain.KnowledgeRef{{ConnectorID: "kb", Mode: "all"}}}}}))
	must(s.PutWorkflow(domain.WorkflowDefinition{ID: "main", ProjectID: "src", Name: "Main", SandboxProfileID: "sb", Nodes: []domain.WorkflowNode{{ID: "sub", Type: "sop", SOPWorkflowID: "child"}}}))
	must(s.PutRepository(domain.Repository{ID: "git", Name: "Git", ProjectID: "src", CloneURL: "https://example.org/a.git", LocalPath: "secret-value", PreferredSandboxID: "sb"}))
	must(s.PutScheduleJob(domain.ScheduleJob{ID: "timer", Name: "Timer", ProjectID: "src", WorkflowID: "main", Enabled: true, LastAssistantMessage: "secret-value", IntervalSec: 60}))
	p, _ := s.Project("src")
	p.WorkflowID = "main"
	p.DefaultRepositoryID = "git"
	must(s.PutProject(p))
	const export = "projects/src/config/export"
	const dest = "projects/dst/config/import"
	one := call("GET", export+"?workflowId=main", nil, 200).Body.Bytes()
	var single configBundle
	must(json.Unmarshal(one, &single))
	if len(single.Workflows) != 2 || len(single.Agents) != 1 || len(single.Jobs) != 0 || len(single.Repositories) != 0 {
		t.Fatalf("wrong dependency set %s", one)
	}
	data := call("GET", export, nil, 200).Body.Bytes()
	if bytes.Contains(data, []byte("secret-value")) {
		t.Fatal("secret or private data exposed")
	}
	call("POST", dest+"?scope=workflow", data, 400)
	call("POST", dest, append(bytes.Clone(data), '!'), 400)
	var broken configBundle
	must(json.Unmarshal(data, &broken))
	broken.Jobs[0].Cron = "invalid"
	raw, err := json.Marshal(broken)
	must(err)
	call("POST", dest, raw, 400)
	for _, v := range s.Agents() {
		if v.ProjectID == "dst" {
			t.Fatal("partial import")
		}
	}
	call("POST", dest, data, 200)
	dst, _ := s.Project("dst")
	main, ok := s.Workflow(dst.WorkflowID)
	if !ok || main.Edges == nil || main.ProjectID != "dst" || main.Status != "draft" || main.ID == "main" || dst.OwnerID != owner.ID {
		t.Fatalf("bad target %+v", dst)
	}
	child, ok := s.Workflow(main.Nodes[0].SOPWorkflowID)
	if !ok || child.ProjectID != "dst" {
		t.Fatal("child not copied")
	}
	role, ok := s.Agent(child.Nodes[0].AgentID)
	if !ok || role.ProjectID != "dst" || role.MCPServers[0] == "mcp" {
		t.Fatal("role not remapped")
	}
	if content, ok := s.SkillFileContent(role.Skills[0], "run.sh"); !ok || string(content) != "echo ok" {
		t.Fatal("missing skill content")
	}
	if r, ok := s.Rule(role.Rules[0]); !ok || r.WorkflowIDs[0] != child.ID {
		t.Fatal("global rule not remapped")
	}
	if kb, ok := s.GetKnowledgeConnector(owner.ID, child.Nodes[0].KnowledgeRefs[0].ConnectorID); !ok || kb.Enabled || kb.SecretEnc != "" {
		t.Fatal("connector not imported safely")
	}
	if r, ok := s.Repository(dst.DefaultRepositoryID); !ok || r.ProjectID != "dst" || r.PreferredSandboxID != main.SandboxProfileID || r.LocalPath != "" {
		t.Fatal("repository not remapped")
	}
	found := false
	for _, j := range s.ScheduleJobs() {
		if j.ProjectID == "dst" {
			found = true
			if j.Enabled || j.WorkflowID != main.ID || j.LastAssistantMessage != "" {
				t.Fatal("bad imported schedule")
			}
		}
	}
	if !found {
		t.Fatal("missing schedule")
	}
	call("POST", dest+"?scope=workflow", one, 200)
	after, _ := s.Project("dst")
	if after.WorkflowID != main.ID {
		t.Fatal("overwrote workflow default")
	}
}
