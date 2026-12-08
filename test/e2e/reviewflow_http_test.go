// reviewflow_http_test.go —— V13-a Review Workflow HTTP 全链：创建 Bot →
// 工作流草稿 → 发布 → 绑定 → 列表/详情/版本/导出 → 删除，验证 IDL 路由/权限壳。
package e2e

import (
	"encoding/json"
	"net/http"
	"testing"
)

type reviewFlowHTTPEnvelope struct {
	Code int `json:"code"`
	Data struct {
		Workflow struct {
			ID             string `json:"id"`
			Slug           string `json:"slug"`
			Status         string `json:"status"`
			CurrentVersion int    `json:"current_version"`
			Dirty          bool   `json:"dirty"`
		} `json:"workflow"`
		Version struct {
			Version int `json:"version"`
		} `json:"version"`
		ConfigJSON string `json:"config_json"`
		TaskID     string `json:"task_id"`
		DryRun     bool   `json:"dry_run"`
		Total      int64  `json:"total"`
		Workflows  []struct {
			Slug string `json:"slug"`
		} `json:"workflows"`
		Versions []struct {
			Version int `json:"version"`
		} `json:"versions"`
		Bindings []struct {
			WorkflowID string `json:"workflow_id"`
			Platform   string `json:"platform"`
			Owner      string `json:"owner"`
			Repo       string `json:"repo"`
		} `json:"bindings"`
	} `json:"data"`
}

func reviewFlowDo(t *testing.T, s *stack, method, path, body string) (int, reviewFlowHTTPEnvelope) {
	t.Helper()
	status, raw := authzDo(t, s, method, path, "e2e-token", body)
	var env reviewFlowHTTPEnvelope
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &env)
	}
	return status, env
}

func TestScenarioReviewWorkflowRegistry(t *testing.T) {
	s := newStack(t, stackOpts{})
	botCfg := `{
		"schema_version":"argus.bot/v1",
		"slug":"wf-e2e-bot",
		"name":"WF E2E Bot",
		"role":"general",
		"harness":"correctness",
		"execution_mode":"native",
		"gate_mode":"advisory",
		"instructions":"检查正确性。",
		"triggers":{"paths":["**/*.go"]}
	}`
	status, botEnv := reviewBotDo(t, s, http.MethodPost, "/bots", botCfg)
	if status != 200 {
		t.Fatalf("create bot status=%d", status)
	}
	botID := botEnv.Data.Bot.ID
	if status, _ := reviewBotDo(t, s, http.MethodPost, "/bots/"+botID+"/publish", ""); status != 200 {
		t.Fatalf("publish bot status=%d", status)
	}

	wfCfg := `{
		"schema_version":"argus.workflow/v1",
		"slug":"wf-e2e",
		"name":"WF E2E",
		"steps":[
			{"id":"base","bot":"wf-e2e-bot"},
			{"id":"cross","bot":"wf-e2e-bot","mode":"cross_review","needs":["base"],"input_from":["base"]}
		]
	}`
	status, env := reviewFlowDo(t, s, http.MethodPost, "/workflows", wfCfg)
	if status != 200 || env.Data.Workflow.ID == "" || env.Data.Workflow.Status != "draft" {
		t.Fatalf("create workflow status=%d env=%+v", status, env)
	}
	wfID := env.Data.Workflow.ID

	// 草稿不可绑定，也不可试跑
	if status, _ := reviewFlowDo(t, s, http.MethodPost,
		"/workflows/"+wfID+"/bind?platform=github&owner=acme&repo=wf", ""); status != 409 {
		t.Fatalf("bind draft status=%d", status)
	}
	if status, _ := reviewFlowDo(t, s, http.MethodPost,
		"/workflows/"+wfID+"/dry-run?platform=gitea&owner=acme&repo=svc&number=1", ""); status != 409 {
		t.Fatalf("dry-run draft status=%d", status)
	}
	if status, env := reviewFlowDo(t, s, http.MethodPost, "/workflows/"+wfID+"/publish", ""); status != 200 ||
		env.Data.Workflow.CurrentVersion != 1 {
		t.Fatalf("publish status=%d env=%+v", status, env)
	}
	// V13-b dry-run：未绑定仓库也可试跑，返回零副作用任务
	if status, env := reviewFlowDo(t, s, http.MethodPost,
		"/workflows/"+wfID+"/dry-run?platform=gitea&owner=acme&repo=svc&number=1", ""); status != 200 ||
		env.Data.TaskID == "" || !env.Data.DryRun {
		t.Fatalf("dry-run status=%d env=%+v", status, env)
	}
	if status, _ := reviewFlowDo(t, s, http.MethodPost,
		"/workflows/"+wfID+"/dry-run?platform=gitea&owner=acme&repo=svc", ""); status != 400 {
		t.Fatalf("dry-run empty number status=%d", status)
	}
	if status, env := reviewFlowDo(t, s, http.MethodPost,
		"/workflows/"+wfID+"/bind?platform=github&owner=acme&repo=wf&priority=5", ""); status != 200 ||
		len(env.Data.Bindings) != 0 { // bind 响应只回 binding，不回列表
		t.Fatalf("bind status=%d env=%+v", status, env)
	}
	if status, env := reviewFlowDo(t, s, http.MethodGet, "/workflows/"+wfID+"/bindings", ""); status != 200 ||
		len(env.Data.Bindings) != 1 || env.Data.Bindings[0].Repo != "wf" {
		t.Fatalf("bindings status=%d env=%+v", status, env)
	}
	if status, env := reviewFlowDo(t, s, http.MethodGet, "/workflows?status=published", ""); status != 200 ||
		env.Data.Total != 1 || len(env.Data.Workflows) != 1 {
		t.Fatalf("list status=%d env=%+v", status, env)
	}
	if status, env := reviewFlowDo(t, s, http.MethodGet, "/workflows/"+wfID+"/versions", ""); status != 200 ||
		env.Data.Total != 1 || len(env.Data.Versions) != 1 {
		t.Fatalf("versions status=%d env=%+v", status, env)
	}
	if status, env := reviewFlowDo(t, s, http.MethodGet, "/workflows/"+wfID+"/export", ""); status != 200 ||
		env.Data.ConfigJSON == "" {
		t.Fatalf("export status=%d env=%+v", status, env)
	}
	if status, env := reviewFlowDo(t, s, http.MethodGet, "/workflow-templates", ""); status != 200 ||
		len(env.Data.Workflows) != 0 { // 模板在 templates 字段，此处只验证 200
		t.Fatalf("templates status=%d env=%+v", status, env)
	}

	// 与 Bot 绑定互斥：同仓已绑 workflow，再绑 Bot 应被 Bot 侧拒绝（V12 不感知 workflow，
	// 这里只验证 workflow 侧：同仓再绑第二个 workflow 被拒）。
	wf2Cfg := `{
		"schema_version":"argus.workflow/v1","slug":"wf-e2e-2","name":"WF E2E 2",
		"steps":[{"id":"base","bot":"wf-e2e-bot"}]
	}`
	status, env = reviewFlowDo(t, s, http.MethodPost, "/workflows", wf2Cfg)
	if status != 200 {
		t.Fatalf("create wf2 status=%d", status)
	}
	wf2 := env.Data.Workflow.ID
	if status, _ := reviewFlowDo(t, s, http.MethodPost, "/workflows/"+wf2+"/publish", ""); status != 200 {
		t.Fatalf("publish wf2 status=%d", status)
	}
	if status, _ := reviewFlowDo(t, s, http.MethodPost,
		"/workflows/"+wf2+"/bind?platform=github&owner=acme&repo=wf", ""); status != 409 {
		t.Fatalf("second workflow bind status=%d", status)
	}

	if status, _ := reviewFlowDo(t, s, http.MethodDelete, "/workflows/"+wfID, ""); status != 200 {
		t.Fatalf("delete status=%d", status)
	}
	if status, _ := reviewFlowDo(t, s, http.MethodGet, "/workflows/"+wfID, ""); status != 404 {
		t.Fatalf("deleted get status=%d", status)
	}
}
