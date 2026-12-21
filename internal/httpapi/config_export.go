package httpapi

import (
	"fmt"
	"log"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"agentflow/internal/domain"
	"agentflow/internal/repo"
	"github.com/gin-gonic/gin"
)

const configFormat = "loopforge/config-v1"

type configBundle struct {
	Format     string                      `json:"format"`
	ProjectID  string                      `json:"projectId"`
	WorkflowID string                      `json:"workflowId,omitempty"`
	Settings   *domain.Project             `json:"settings,omitempty"`
	Workflows  []domain.WorkflowDefinition `json:"workflows"`
	Agents     []domain.AgentDefinition    `json:"agents"`
	Sandboxes  []domain.SandboxProfile     `json:"sandboxes"`
	domain.AgentAssetBundle
	Knowledge    []domain.KnowledgeConnector `json:"knowledgeConnectors,omitempty"`
	Repositories []domain.Repository         `json:"repositories,omitempty"`
	Jobs         []domain.ScheduleJob        `json:"scheduleJobs,omitempty"`
}

func (h *catalogHandlers) configAccess(c *gin.Context, single bool) (domain.Project, int64, bool) {
	p, ok := h.repo.Project(c.Param("id"))
	if !ok || p.ArchivedAt != nil {
		c.JSON(404, gin.H{"error": "项目不存在或已归档"})
		return p, 0, false
	}
	user, signed := h.requestUser(c.Request, true)
	var uid int64
	if signed {
		uid = user.ID
	}
	if authRequired() && (!signed || uid <= 0) {
		c.JSON(401, gin.H{"error": "请先登录"})
		return p, 0, false
	}
	if single {
		if !h.requireProjectWriter(c, p.ID) {
			return p, 0, false
		}
	} else if authRequired() && uid != p.OwnerID && !h.isPlatformAdmin(c.Request) {
		c.JSON(403, gin.H{"error": "仅项目 Owner 或平台管理员可导入导出项目配置"})
		return p, 0, false
	}
	return p, uid, true
}

func (h *catalogHandlers) exportConfig(c *gin.Context) {
	root := c.Query("workflowId")
	p, uid, ok := h.configAccess(c, root != "")
	if !ok {
		return
	}
	b, err := buildConfig(h.repo, p, root, uid)
	if err != nil {
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	log.Printf("[config] export project=%q workflow=%q actor=%d workflows=%d agents=%d", p.ID, root, uid, len(b.Workflows), len(b.Agents))
	c.Header("Cache-Control", "no-store")
	c.Header("Content-Disposition", `attachment; filename="loopforge.json"`)
	c.JSON(200, b)
}

var sensitiveConfigKey = regexp.MustCompile(`(?i)key|secret|password|passwd|token|authorization|auth_|credential|cookie|signature|private|bearer`)

func cleanConfigValues(values map[string]string) {
	for k := range values {
		if sensitiveConfigKey.MatchString(k) {
			delete(values, k)
		}
	}
}
func cleanConfigURL(raw string) string {
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	u.User, u.RawQuery, u.Fragment, u.ForceQuery = nil, "", "", false
	return u.String()
}

// Retain scheduling inputs only. Execution history, sessions and identity never travel.
func portableJob(j domain.ScheduleJob) domain.ScheduleJob {
	return domain.ScheduleJob{ID: j.ID, Name: j.Name, Language: j.Language, Source: j.Source, TAPDWorkspaceID: j.TAPDWorkspaceID, TAPDIterationID: j.TAPDIterationID,
		WorkflowID: j.WorkflowID, UseIssueWorkflow: j.UseIssueWorkflow, SkipDispatch: j.SkipDispatch, IssueStatuses: j.IssueStatuses, MaxDispatch: j.MaxDispatch,
		IntervalSec: j.IntervalSec, Cron: j.Cron, AssistantPrompt: j.AssistantPrompt, References: j.References, AssistantModel: j.AssistantModel,
		TimeoutMinutes: j.TimeoutMinutes, SessionMode: j.SessionMode, SessionKeep: j.SessionKeep}
}

func portableWorkflow(w *domain.WorkflowDefinition) {
	if w.Nodes == nil {
		w.Nodes = []domain.WorkflowNode{}
	}
	if w.Edges == nil {
		w.Edges = []domain.WorkflowEdge{}
	}
	w.Notifications, w.ProjectCredentialIDs, w.SandboxSnapshot, w.ExecutorDefaults, w.RoutingRoleFingerprints = nil, nil, nil, nil, nil
	w.GroupSOPHandoff, w.GroupCompletion, w.GroupMembers, w.SOPCheckpoint, w.GroupHistory, w.GroupPlan = nil, nil, nil, nil, nil, nil
	w.Owner, w.Sharing, w.Shared, w.Generic = "", nil, false, false
	for i := range w.Nodes {
		n := &w.Nodes[i]
		n.ExecutionRunnerID, n.Notifications, n.NotificationMentions, n.RequestedBy = "", nil, nil, ""
		if n.Approvers != nil && len(n.Approvers.UserIDs) > 0 {
			n.Approvers.UserIDs = nil
			if len(n.Approvers.Roles) == 0 {
				n.Approvers.Roles = []string{domain.ApproverRoleOwner}
			}
		}
	}
}

func buildConfig(s *repo.Store, p domain.Project, root string, uid int64) (configBundle, error) {
	b := configBundle{Format: configFormat, ProjectID: p.ID, WorkflowID: root}
	all := root == ""
	if all {
		b.Settings = &domain.Project{WorkflowID: p.WorkflowID, DefaultRepositoryID: p.DefaultRepositoryID, SOPPlaybooks: p.SOPPlaybooks, SOPBindings: p.SOPBindings, RunEval: p.RunEval, TAPDWorkspaceID: p.TAPDWorkspaceID, TAPDIterationID: p.TAPDIterationID}
		if v := p.EvolutionBudget; v != nil {
			b.Settings.EvolutionBudget = &domain.EvoBudgetConfig{DailyTokenLimit: v.DailyTokenLimit, MonthlyTokenLimit: v.MonthlyTokenLimit}
		}
		if v := p.SOPDetection; v != nil {
			b.Settings.SOPDetection = &domain.SOPDetectionConfig{Model: v.Model}
		}
		for _, book := range b.Settings.SOPPlaybooks {
			clearAssignees(book.Bindings)
		}
		clearAssignees(b.Settings.SOPBindings)
		for _, r := range s.Repositories() {
			if r.ProjectID == p.ID {
				r = domain.PublicRepository(r)
				r.LocalPath = ""
				r.CloneURL, _, _ = strings.Cut(r.CloneURL, "?")
				r.WebURL, _, _ = strings.Cut(r.WebURL, "?")
				r.PipelineURLPattern = cleanConfigURL(r.PipelineURLPattern)
				b.Repositories = append(b.Repositories, r)
			}
		}
		for _, j := range s.ScheduleJobs() {
			if j.ProjectID == p.ID {
				// Subscriptions store no prompt. Export their pinned version as a standalone task.
				if j.SharedTaskID != "" {
					v, err := s.SharedScheduleVersion(j.SharedTaskID, j.SharedTaskVersion)
					if err != nil {
						return b, fmt.Errorf("定时任务 %q 的共享版本不可用", j.Name)
					}
					j.AssistantPrompt, _, err = v.Render(j.ParameterValues)
					if err != nil {
						return b, err
					}
					j.References = v.References
				}
				b.Jobs = append(b.Jobs, portableJob(j))
			}
		}
	}
	workflows := map[string]domain.WorkflowDefinition{}
	for _, w := range s.Workflows() {
		if !w.Generic && w.ProjectID == p.ID {
			workflows[w.ID] = w
		}
	}
	if !all && workflows[root].ID == "" {
		return b, fmt.Errorf("本项目中找不到该 LOOP")
	}
	agents, sandboxes, connectors := map[string]bool{}, map[string]bool{}, map[string]bool{}
	seen := map[string]bool{}
	var visit func(string)
	visit = func(id string) {
		w, found := workflows[id]
		if !found || seen[id] {
			return
		}
		seen[id] = true
		portableWorkflow(&w)
		b.Workflows = append(b.Workflows, w)
		sandboxes[w.SandboxProfileID] = true
		for _, n := range w.Nodes {
			agents[n.AgentID] = true
			for _, ref := range n.KnowledgeRefs {
				connectors[ref.ConnectorID] = true
			}
			visit(n.SOPWorkflowID)
		}
	}
	if all {
		for id := range workflows {
			visit(id)
		}
	} else {
		visit(root)
	}
	rules, skills, servers := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for _, a := range s.Agents() {
		if a.ProjectID != p.ID || !all && !agents[a.ID] {
			continue
		}
		a.ExecutionRunnerID = ""
		for _, id := range a.Rules {
			rules[id] = true
		}
		for _, id := range a.Skills {
			skills[id] = true
		}
		for _, id := range a.MCPServers {
			servers[id] = true
		}
		b.Agents = append(b.Agents, a)
	}
	for _, r := range s.Rules() {
		if r.ProjectID != p.ID {
			continue
		}
		r.WorkflowIDs = slices.DeleteFunc(r.WorkflowIDs, func(id string) bool { return !seen[id] })
		if all || rules[r.ID] || r.Global && len(r.WorkflowIDs) > 0 {
			b.Rules = append(b.Rules, r)
		}
	}
	for _, v := range s.Sandboxes() {
		if v.ProjectID == p.ID && (all || sandboxes[v.ID]) {
			cleanConfigValues(v.Environment)
			b.Sandboxes = append(b.Sandboxes, v)
		}
	}
	b.SkillFiles, b.MCPFiles = map[string]map[string][]byte{}, map[string]map[string][]byte{}
	for _, v := range s.Skills() {
		if v.ProjectID == p.ID && (all || skills[v.ID]) {
			b.Skills = append(b.Skills, v)
			if len(v.FileRefs) > 0 {
				b.SkillFiles[v.ID] = s.SkillFileContents(v.ID)
			}
		}
	}
	for _, v := range s.MCPServers() {
		if v.ProjectID == p.ID && v.OwnerUserID == 0 && v.Scope != "personal" && (all || servers[v.ID]) {
			v = domain.PublicMCPServer(v)
			domain.RestoreMaskedMCPSecrets(&v, domain.MCPServerDefinition{})
			v.URL = cleanConfigURL(v.URL)
			b.MCPServers = append(b.MCPServers, v)
			if len(v.FileRefs) > 0 {
				b.MCPFiles[v.ID] = s.MCPFileContents(v.ID)
			}
		}
	}
	if uid > 0 {
		for _, v := range s.ListKnowledgeConnectors(uid) {
			if connectors[v.ID] {
				v.Config.Headers = nil
				cleanConfigValues(v.Config.Extra)
				b.Knowledge = append(b.Knowledge, domain.KnowledgeConnector{ID: v.ID, Name: v.Name, Type: v.Type, Endpoint: cleanConfigURL(v.Endpoint), Config: v.Config})
			}
		}
	}
	return b, nil
}
func clearAssignees(bindings []domain.IssueSOPBinding) {
	for i := range bindings {
		bindings[i].AssigneeUserID = 0
	}
}
