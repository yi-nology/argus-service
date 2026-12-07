// reviewbot_http_test.go —— V12-a ReviewBot 注册面 HTTP 全链（创建 → 发布 →
// 回滚 → 导出 → 导入 → 克隆 → 删除），验证 IDL 路由/绑定/权限壳。
package e2e

import (
	"encoding/json"
	"net/http"
	"testing"
)

type reviewBotHTTPEnvelope struct {
	Code int `json:"code"`
	Data struct {
		Bot struct {
			ID             string `json:"id"`
			Slug           string `json:"slug"`
			Status         string `json:"status"`
			CurrentVersion int    `json:"current_version"`
			Dirty          bool   `json:"dirty"`
		} `json:"bot"`
		Version struct {
			Version int `json:"version"`
		} `json:"version"`
		ConfigJSON string           `json:"config_json"`
		Total      int64            `json:"total"`
		Templates  []map[string]any `json:"templates"`
		TaskID     string           `json:"task_id"`
		DryRun     bool             `json:"dry_run"`
		Bindings   []struct {
			BotID    string `json:"bot_id"`
			Platform string `json:"platform"`
			Owner    string `json:"owner"`
			Repo     string `json:"repo"`
			Priority int    `json:"priority"`
		} `json:"bindings"`
	} `json:"data"`
}

func reviewBotDo(t *testing.T, s *stack, method, path, body string) (int, reviewBotHTTPEnvelope) {
	t.Helper()
	status, raw := authzDo(t, s, method, path, "e2e-token", body)
	var env reviewBotHTTPEnvelope
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &env)
	}
	return status, env
}

func TestScenarioReviewBotRegistry(t *testing.T) {
	s := newStack(t, stackOpts{})
	cfg := `{
		"schema_version":"argus.bot/v1",
		"slug":"e2e-bot",
		"name":"E2E Bot",
		"role":"general",
		"harness":"correctness",
		"execution_mode":"native",
		"gate_mode":"advisory",
		"instructions":"检查正确性。",
		"triggers":{"paths":["**/*.go"]}
	}`

	status, env := reviewBotDo(t, s, http.MethodPost, "/bots", cfg)
	if status != http.StatusOK || env.Data.Bot.ID == "" {
		t.Fatalf("create: status=%d env=%+v", status, env)
	}
	botID := env.Data.Bot.ID
	if env.Data.Bot.Status != "draft" || env.Data.Bot.CurrentVersion != 0 {
		t.Fatalf("created bot: %+v", env.Data.Bot)
	}

	if status, _ := reviewBotDo(t, s, http.MethodGet, "/bots/"+botID, ""); status != http.StatusOK {
		t.Fatalf("get: %d", status)
	}
	status, env = reviewBotDo(t, s, http.MethodPost, "/bots/"+botID+"/publish", "")
	if status != http.StatusOK || env.Data.Version.Version != 1 || env.Data.Bot.CurrentVersion != 1 || env.Data.Bot.Dirty {
		t.Fatalf("publish: status=%d env=%+v", status, env)
	}
	// V12-b 绑定面：发布后可绑定，列表可读
	status, _ = reviewBotDo(t, s, http.MethodPost,
		"/bots/"+botID+"/bind?platform=github&owner=acme&repo=svc&priority=2", "")
	if status != http.StatusOK {
		t.Fatalf("bind: status=%d", status)
	}
	status, env = reviewBotDo(t, s, http.MethodGet, "/bots/"+botID+"/bindings", "")
	if status != http.StatusOK || len(env.Data.Bindings) != 1 || env.Data.Bindings[0].Repo != "svc" {
		t.Fatalf("bindings: status=%d env=%+v", status, env)
	}
	// V12-c dry-run：建零副作用任务，返回 task_id
	status, env = reviewBotDo(t, s, http.MethodPost,
		"/bots/"+botID+"/dry-run?platform=gitea&owner=acme&repo=svc&number=1", "")
	if status != http.StatusOK || env.Data.TaskID == "" || !env.Data.DryRun {
		t.Fatalf("dry-run: status=%d env=%+v", status, env)
	}
	status, env = reviewBotDo(t, s, http.MethodGet, "/bots?status=published&limit=10", "")
	if status != http.StatusOK || env.Data.Total != 1 {
		t.Fatalf("list: status=%d total=%d", status, env.Data.Total)
	}
	status, env = reviewBotDo(t, s, http.MethodPost, "/bots/"+botID+"/rollback?version=1", "")
	if status != http.StatusOK || env.Data.Version.Version != 2 {
		t.Fatalf("rollback: status=%d env=%+v", status, env)
	}
	status, env = reviewBotDo(t, s, http.MethodGet, "/bots/"+botID+"/export", "")
	if status != http.StatusOK || env.Data.ConfigJSON == "" {
		t.Fatalf("export: status=%d env=%+v", status, env)
	}
	exported := env.Data.ConfigJSON

	status, env = reviewBotDo(t, s, http.MethodPost, "/bots/import?slug=e2e-imported", exported)
	if status != http.StatusOK || env.Data.Bot.Slug != "e2e-imported" {
		t.Fatalf("import: status=%d env=%+v", status, env)
	}
	status, env = reviewBotDo(t, s, http.MethodPost, "/bots/"+botID+"/clone?slug=e2e-cloned", "")
	if status != http.StatusOK || env.Data.Bot.Slug != "e2e-cloned" {
		t.Fatalf("clone: status=%d env=%+v", status, env)
	}
	status, env = reviewBotDo(t, s, http.MethodGet, "/bot-templates", "")
	if status != http.StatusOK || len(env.Data.Templates) != 12 {
		t.Fatalf("templates: status=%d n=%d", status, len(env.Data.Templates))
	}
	status, env = reviewBotDo(t, s, http.MethodGet, "/bots/"+botID+"/versions?limit=10", "")
	if status != http.StatusOK || env.Data.Total != 2 {
		t.Fatalf("versions: status=%d total=%d", status, env.Data.Total)
	}
	if status, _ := reviewBotDo(t, s, http.MethodDelete,
		"/bots/"+botID+"/bind?platform=github&owner=acme&repo=svc", ""); status != http.StatusOK {
		t.Fatalf("unbind: %d", status)
	}
	if status, _ := reviewBotDo(t, s, http.MethodDelete, "/bots/"+botID, ""); status != http.StatusOK {
		t.Fatalf("delete: %d", status)
	}
	if status, _ := reviewBotDo(t, s, http.MethodGet, "/bots/"+botID, ""); status != http.StatusNotFound {
		t.Fatalf("get after delete: %d", status)
	}
}
