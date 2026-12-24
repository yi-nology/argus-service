// task_search_escape_test.go —— #297 回归：LIKE 转义符改用可移植的 '!'，
// 避免 MySQL 把 '\' 当字符串转义引号导致 1064 语法错误。

package storage

import (
	"context"
	"testing"
)

func TestLikeEscapeUsesPortableBang(t *testing.T) {
	cases := map[string]string{
		"a!b":    "a!!b",
		"100%":   "100!%",
		"a_b":    "a!_b",
		"plain":  "plain",
		"a%b_c!": "a!%b!_c!!",
	}
	for in, want := range cases {
		if got := likeEscape(in); got != want {
			t.Errorf("likeEscape(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTaskListSearchEscapeExecutesAndMatchesLiterals(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	seed := func(head string) *Task {
		t.Helper()
		task := &Task{
			ID: NewTaskID(), Kind: "code_review", Platform: "gitea", Owner: "acme", Repo: "app",
			Number: "1", HeadSHA: head, Status: StatusDone,
		}
		if err := s.db.WithContext(ctx).Create(task).Error; err != nil {
			t.Fatal(err)
		}
		return task
	}
	tBang := seed("head!bang")
	seed("head%pct")
	seed("head_under")
	seed("headXplain")

	got, err := s.ListTasksFiltered(ctx, TaskListFilter{Q: "!"})
	if err != nil {
		t.Fatalf("ListTasksFiltered(Q=!): %v", err)
	}
	if len(got) != 1 || got[0].ID != tBang.ID {
		t.Fatalf("Q=! 命中 = %+v, want only head!bang", got)
	}
	got, err = s.ListTasksFiltered(ctx, TaskListFilter{Q: "%"})
	if err != nil || len(got) != 1 || got[0].HeadSHA != "head%pct" {
		t.Fatalf("Q=%% 命中 = %+v err=%v, want only head%%pct", got, err)
	}
	got, err = s.ListTasksFiltered(ctx, TaskListFilter{Q: "_"})
	if err != nil || len(got) != 1 || got[0].HeadSHA != "head_under" {
		t.Fatalf("Q=_ 命中 = %+v err=%v, want only head_under", got, err)
	}

	// scopedWhere 前缀分支同样走 LIKE ESCAPE '!'（MySQL 下此前直接 1064）。
	pats := []RepoPattern{{Platform: "gitea", Owner: "acme", Repo: "app", Prefix: true}}
	got, err = s.ListTasksScopedFiltered(ctx, TaskListFilter{Q: "!"}, pats)
	if err != nil || len(got) != 1 || got[0].ID != tBang.ID {
		t.Fatalf("ListTasksScopedFiltered(Q=!) = %+v err=%v, want only head!bang", got, err)
	}

	// 授权前缀中的 %/_ 也必须按字面匹配，不能当通配符。
	seedRepo := func(repo string) *Task {
		t.Helper()
		task := &Task{
			ID: NewTaskID(), Kind: "code_review", Platform: "gitea", Owner: "acme", Repo: repo,
			Number: "2", HeadSHA: "sha-" + repo, Status: StatusDone,
		}
		if err := s.db.WithContext(ctx).Create(task).Error; err != nil {
			t.Fatal(err)
		}
		return task
	}
	want := seedRepo("app_v2")
	seedRepo("appXv2")
	scopedPats := []RepoPattern{{Platform: "gitea", Owner: "acme", Repo: "app_", Prefix: true}}
	got, err = s.ListTasksScoped(ctx, "", 50, scopedPats)
	if err != nil {
		t.Fatalf("ListTasksScoped: %v", err)
	}
	var matched int
	for _, tk := range got {
		if tk.Repo == "appXv2" {
			t.Fatalf("前缀中的 _ 被当通配符：命中 appXv2: %+v", got)
		}
		if tk.ID == want.ID {
			matched++
		}
	}
	if matched != 1 {
		t.Fatalf("前缀 app_ 应命中 app_v2，got matched=%d rows=%+v", matched, got)
	}
}
