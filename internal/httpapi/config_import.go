package httpapi

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"time"

	"agentflow/internal/domain"
	"agentflow/internal/engine"
	"agentflow/internal/gitwork"
	"agentflow/internal/repo"
	"github.com/gin-gonic/gin"
)

const configMaxBytes = 128 << 20

func (h *catalogHandlers) importConfig(c *gin.Context) {
	single := c.Query("scope") == "workflow"
	p, uid, ok := h.configAccess(c, single)
	if !ok {
		return
	}
	var b configBundle
	dec := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, configMaxBytes))
	dec.DisallowUnknownFields()
	if dec.Decode(&b) != nil || dec.Decode(new(any)) != io.EOF || b.Format != configFormat || b.ProjectID == "" ||
		single != (b.WorkflowID != "") || single && (b.Settings != nil || len(b.Repositories)+len(b.Jobs) > 0) || !single && b.Settings == nil {
		c.JSON(400, gin.H{"error": "请选择对应范围的 LoopForge JSON 配置包（最大 128 MiB）"})
		return
	}
	// Validate connector settings without network requests inside the transaction.
	for i, v := range b.Knowledge {
		factory, ok := h.knowledgeSvc.Registry().Factory(v.Type)
		if uid == 0 || !ok || strings.TrimSpace(v.Name) == "" {
			c.JSON(400, gin.H{"error": "请登录并检查知识库连接器名称和类型"})
			return
		}
		v.Config.Headers = nil
		cleanConfigValues(v.Config.Extra)
		endpoint, cfg, _, err := factory.ValidateAndNormalize(cleanConfigURL(v.Endpoint), v.Config, domain.KnowledgeConnectorSecret{}, true)
		if err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
		b.Knowledge[i] = domain.KnowledgeConnector{ID: v.ID, OwnerUserID: uid, Name: v.Name, Type: v.Type, Endpoint: endpoint, Config: cfg}
	}
	var root string
	err := h.repo.WithProjectConfigImport(p, func(tx *repo.Store, target domain.Project) error {
		var err error
		root, err = importBundle(tx, target, uid, b)
		return err
	})
	if err != nil {
		log.Printf("[config] import rolled back project=%q actor=%d error=%T", p.ID, uid, err)
		c.JSON(400, gin.H{"error": err.Error()})
		return
	}
	log.Printf("[config] imported project=%q workflow=%q actor=%d workflows=%d agents=%d", p.ID, root, uid, len(b.Workflows), len(b.Agents))
	c.JSON(200, gin.H{"workflowId": root, "workflows": len(b.Workflows), "agents": len(b.Agents), "scheduleJobs": len(b.Jobs), "knowledgeConnectors": len(b.Knowledge)})
}

type configIDs map[string]map[string]string

// IDs are unique within a resource type. Allocate before following nested LOOP references.
func (ids configIDs) allocate(kind, id, name string) (string, error) {
	if strings.TrimSpace(id) == "" || strings.TrimSpace(name) == "" || ids[kind][id] != "" {
		return "", fmt.Errorf("%s 标识重复或缺少标识、名称：%q", kind, id)
	}
	if ids[kind] == nil {
		ids[kind] = map[string]string{}
	}
	next := kind + "-" + randomID()
	ids[kind][id] = next
	return next, nil
}
func (ids configIDs) ref(kind, id string) string {
	if next := ids[kind][id]; next != "" {
		return next
	}
	return id
}

func bundleFiles(refs []domain.SkillFileRef, data map[string][]byte, max int64) ([]repo.SkillFileInput, error) {
	if len(refs) != len(data) || len(refs) > domain.SkillMaxFileCount {
		return nil, fmt.Errorf("附件清单不匹配或文件过多")
	}
	files := make([]repo.SkillFileInput, 0, len(data))
	var total int64
	for _, r := range refs {
		raw, ok := data[r.Path]
		total += int64(len(raw))
		if !ok || int64(len(raw)) != r.Size || r.Size > max || total > domain.SkillTotalMaxBytes || strings.Contains(r.Path, "\\") || domain.ValidateRelativeFilePath(r.Path) != nil ||
			r.SHA256 != "" && fmt.Sprintf("%x", sha256.Sum256(raw)) != r.SHA256 {
			return nil, fmt.Errorf("附件缺失、损坏或路径无效：%q", r.Path)
		}
		delete(data, r.Path)
		files = append(files, repo.SkillFileInput{Path: r.Path, Content: raw, Mode: r.Mode})
	}
	return files, nil
}

func importBundle(s *repo.Store, p domain.Project, uid int64, b configBundle) (string, error) {
	ids := configIDs{}
	for _, w := range b.Workflows {
		if _, err := ids.allocate("sop", w.ID, w.Name); err != nil {
			return "", err
		}
	}
	root := ids["sop"][b.WorkflowID]
	if b.WorkflowID != "" && root == "" {
		return "", fmt.Errorf("配置包缺少主 LOOP")
	}
	for _, v := range b.Sandboxes {
		id, err := ids.allocate("sandbox", v.ID, v.Name)
		if err != nil {
			return "", err
		}
		v.ID, v.ProjectID, v.Shared, v.DockerfileID = id, p.ID, false, ""
		cleanConfigValues(v.Environment)
		if err := s.PutSandbox(v); err != nil {
			return "", err
		}
	}
	for _, v := range b.Knowledge {
		id, err := ids.allocate("kb", v.ID, v.Name)
		if err != nil {
			return "", err
		}
		v.ID, v.Enabled, v.OwnerUserID, v.SecretEnc = id, false, uid, ""
		if err := s.PutKnowledgeConnector(v); err != nil {
			return "", err
		}
	}
	for _, v := range b.Rules {
		id, err := ids.allocate("rule", v.ID, v.Name)
		if err != nil {
			return "", err
		}
		v.ID, v.ProjectID, v.Shared = id, p.ID, false
		for i, old := range v.WorkflowIDs {
			next := ids["sop"][old]
			if next == "" {
				return "", fmt.Errorf("规则 %q 引用了包外 LOOP", v.Name)
			}
			v.WorkflowIDs[i] = next
		}
		if err := s.PutRule(v); err != nil {
			return "", err
		}
	}
	for _, v := range b.Skills {
		id, err := ids.allocate("skill", v.ID, v.Name)
		if err != nil {
			return "", err
		}
		files, err := bundleFiles(v.FileRefs, b.SkillFiles[v.ID], domain.SkillFileMaxBytes)
		if err != nil {
			return "", err
		}
		v.ID, v.ProjectID, v.Shared, v.FileRefs, v.Source = id, p.ID, false, nil, nil
		if err := domain.ValidateManagedFiles(v.Files); err != nil {
			return "", err
		}
		if len(files) == 0 {
			err = s.CreateSkill(v)
		} else {
			err = s.PutSkillSnapshot(v, files, true)
		}
		if err != nil {
			return "", err
		}
	}
	for _, v := range b.MCPServers {
		id, err := ids.allocate("mcp", v.ID, v.Name)
		if err != nil {
			return "", err
		}
		refs := make([]domain.SkillFileRef, len(v.FileRefs))
		for i, r := range v.FileRefs {
			refs[i] = domain.SkillFileRef(r)
		}
		files, err := bundleFiles(refs, b.MCPFiles[v.ID], domain.MCPFileMaxBytes)
		if err != nil {
			return "", err
		}
		v.ID, v.ProjectID, v.Scope, v.OwnerUserID, v.MarketID = id, p.ID, "project", 0, ""
		v.FileRefs, v.URL = nil, cleanConfigURL(v.URL)
		v = domain.PublicMCPServer(v)
		domain.RestoreMaskedMCPSecrets(&v, domain.MCPServerDefinition{})
		if err := s.PutMCPServer(v); err != nil {
			return "", err
		}
		if len(files) > 0 {
			if err := s.PutMCPFiles(id, files); err != nil {
				return "", err
			}
		}
	}
	for _, v := range b.Agents {
		id, err := ids.allocate("agent", v.ID, v.Name)
		if err != nil {
			return "", err
		}
		v.ID, v.ProjectID, v.Shared, v.ExecutionRunnerID, v.Version = id, p.ID, false, "", 1
		for i, old := range v.Rules {
			v.Rules[i] = ids.ref("rule", old)
			r, ok := s.Rule(v.Rules[i])
			if !ok || !domain.CatalogVisible(r.ProjectID, r.Shared, p.ID) {
				return "", fmt.Errorf("无法引用规则 %q", old)
			}
		}
		for i, old := range v.Skills {
			v.Skills[i] = ids.ref("skill", old)
			skill, ok := s.Skill(v.Skills[i])
			if !ok || !domain.CatalogVisible(skill.ProjectID, skill.Shared, p.ID) {
				return "", fmt.Errorf("无法引用技能 %q", old)
			}
		}
		for i, old := range v.MCPServers {
			v.MCPServers[i] = ids.ref("mcp", old)
			m, ok := s.MCPServer(v.MCPServers[i])
			if !ok || m.Scope == "personal" || m.OwnerUserID != 0 || !domain.AssetVisible(m.ProjectID, p.ID) {
				return "", fmt.Errorf("无法引用 MCP %q", old)
			}
		}
		if err := validateCatalogAgentExecutor(&v); err != nil {
			return "", err
		}
		if err := domain.ValidateVerificationGates(v.Verification); err != nil {
			return "", err
		}
		if err := s.PutAgent(v); err != nil {
			return "", err
		}
	}
	for _, w := range b.Workflows {
		portableWorkflow(&w)
		w.ID, w.ProjectID, w.Status, w.Version, w.Revision, w.PublishedRevision = ids.ref("sop", w.ID), p.ID, "draft", 1, 0, 0
		w.SandboxProfileID = ids.ref("sandbox", w.SandboxProfileID)
		if !w.AutoSelectSandbox {
			sb, ok := s.Sandbox(w.SandboxProfileID)
			if !ok || !domain.CatalogVisible(sb.ProjectID, sb.Shared, p.ID) {
				return "", fmt.Errorf("无法引用沙箱 %q", w.SandboxProfileID)
			}
		}
		for i := range w.Nodes {
			n := &w.Nodes[i]
			n.AgentID = ids.ref("agent", n.AgentID)
			if old := n.SOPWorkflowID; old != "" {
				if ids["sop"][old] == "" {
					child, ok := s.Workflow(old)
					if !ok || !child.Generic && !domain.CatalogVisible(child.ProjectID, child.Shared, p.ID) {
						return "", fmt.Errorf("无法引用子流程 %q", old)
					}
				}
				n.SOPWorkflowID = ids.ref("sop", old)
			}
			for j, ref := range n.KnowledgeRefs {
				n.KnowledgeRefs[j].ConnectorID = ids.ref("kb", ref.ConnectorID)
			}
		}
		if err := s.ValidateWorkflowAgentScopes(w); err != nil {
			return "", err
		}
		if err := engine.ValidateWorkflowRoutingWithStore(s, w); err != nil {
			return "", err
		}
		if err := s.PutWorkflow(w); err != nil {
			return "", err
		}
	}
	if b.Settings != nil {
		return "", importProjectSettings(s, p, uid, b, ids)
	}
	return root, nil
}

func importProjectSettings(s *repo.Store, p domain.Project, uid int64, b configBundle, ids configIDs) error {
	for _, r := range b.Repositories {
		id, err := ids.allocate("repository", r.ID, r.Name)
		if err != nil {
			return err
		}
		r.ID, r.ProjectID, r.LocalPath = id, p.ID, ""
		if domain.URLHasCredentials(r.CloneURL) || domain.URLHasCredentials(r.WebURL) {
			return fmt.Errorf("仓库地址不能包含凭据")
		}
		if r.CloneURL != "" {
			if err := gitwork.ValidateRemoteURL(r.CloneURL, false); err != nil {
				return err
			}
		}
		if r.WorkBranchNaming != nil {
			n, err := repo.NormalizeRepositoryWorkBranchNaming(*r.WorkBranchNaming)
			if err != nil {
				return err
			}
			r.WorkBranchNaming = &n
		}
		r.PreferredSandboxID = ids.ref("sandbox", r.PreferredSandboxID)
		if r.PreferredSandboxID != "" {
			v, ok := s.Sandbox(r.PreferredSandboxID)
			if !ok || !domain.CatalogVisible(v.ProjectID, v.Shared, p.ID) {
				return fmt.Errorf("仓库沙箱不可用")
			}
		}
		if err := s.PutRepository(r); err != nil {
			return err
		}
	}
	resolver := newScheduleReferenceResolver(s)
	for _, raw := range b.Jobs {
		j := portableJob(raw)
		id, err := ids.allocate("job", j.ID, j.Name)
		if err != nil {
			return err
		}
		j.ID, j.ProjectID, j.OwnerUserID = id, p.ID, p.OwnerID
		if j.SkipDispatch {
			if strings.TrimSpace(j.AssistantPrompt) == "" {
				return fmt.Errorf("AI 定时任务 %q 缺少提示词", j.Name)
			}
			if j.TimeoutMinutes, err = domain.NormalizeScheduleTimeoutMinutes(j.TimeoutMinutes); err != nil {
				return err
			}
			j.RunAsUserID = uid
		}
		if j.Cron != "" {
			if _, err := parseAssistantCron(j.Cron); err != nil {
				return err
			}
		}
		if j.Source, err = domain.NormalizeScheduleSource(j.Source); err != nil {
			return err
		}
		j.WorkflowID = ids.ref("sop", j.WorkflowID)
		if j.WorkflowID != "" {
			if _, err := normalizeSOPBindings(s, p.ID, []domain.IssueSOPBinding{{WorkflowID: j.WorkflowID}}); err != nil {
				return err
			}
		}
		for i, r := range j.References {
			j.References[i] = domain.AssistantReference{Type: r.Type, ID: ids.ref(r.Type, r.ID)}
		}
		j.References = resolver.resolveJobReferences(p.ID, j.References)
		if err := s.PutScheduleJob(j); err != nil {
			return err
		}
	}
	// Preserve the target's identity, members and existing defaults.
	cfg := b.Settings
	if v := cfg.EvolutionBudget; v != nil && p.EvolutionBudget == nil {
		if v.DailyTokenLimit < 0 || v.MonthlyTokenLimit < 0 || v.MonthlyTokenLimit > 0 && v.MonthlyTokenLimit < v.DailyTokenLimit {
			return fmt.Errorf("RSI Token 预算无效")
		}
		v.UpdatedBy, v.UpdatedAt = uid, time.Now().UTC()
		if err := s.PutEvolutionBudget(p.ID, *v); err != nil {
			return err
		}
	}
	if v := cfg.SOPDetection; v != nil && p.SOPDetection == nil {
		if err := s.PutSOPDetection(p.ID, domain.SOPDetectionConfig{Model: v.Model, ConfiguredBy: uid}); err != nil {
			return err
		}
	}
	if p.DefaultRepositoryID == "" {
		p.DefaultRepositoryID = ids["repository"][cfg.DefaultRepositoryID]
	}
	if p.RunEval.IsZero() {
		p.RunEval = cfg.RunEval
	}
	if p.TAPDWorkspaceID == "" {
		p.TAPDWorkspaceID, p.TAPDIterationID = cfg.TAPDWorkspaceID, cfg.TAPDIterationID
	}
	remap := func(bindings []domain.IssueSOPBinding) ([]domain.IssueSOPBinding, error) {
		clearAssignees(bindings)
		for i, v := range bindings {
			bindings[i].WorkflowID = ids.ref("sop", v.WorkflowID)
		}
		return normalizeSOPBindings(s, p.ID, bindings)
	}
	// New projects start with the built-in delivery template. Keep a custom
	// default and append incoming playbooks without reusing their identifiers.
	keepDefault := len(p.SOPPlaybooks)+len(p.SOPBindings) > 0 || p.WorkflowID != "" && p.WorkflowID != repo.GenericBackendDeliveryWorkflowID
	books := domain.NormalizeSOPPlaybooks(cfg.SOPPlaybooks)
	if keepDefault {
		if len(books)+len(cfg.SOPBindings) > 0 {
			p.SOPPlaybooks = p.Playbooks()
			books = cfg.Playbooks()
		}
	} else {
		if cfg.WorkflowID != "" {
			p.WorkflowID = ids.ref("sop", cfg.WorkflowID)
			if _, err := normalizeSOPBindings(s, p.ID, []domain.IssueSOPBinding{{WorkflowID: p.WorkflowID}}); err != nil {
				return err
			}
		}
		var err error
		if p.SOPBindings, err = remap(cfg.SOPBindings); err != nil {
			return err
		}
	}
	for _, book := range books {
		if keepDefault {
			book.Default = false
			book.ID = "pb-" + randomID()
		}
		var err error
		if book.Bindings, err = remap(book.Bindings); err != nil {
			return err
		}
		p.SOPPlaybooks = append(p.SOPPlaybooks, book)
	}
	return s.PutProject(p)
}
