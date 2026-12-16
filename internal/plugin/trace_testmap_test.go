package plugin

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// TestIsTestPathMultilang 多语言/栈测试文件识别表（issue #220 + 扩展语言）。
func TestIsTestPathMultilang(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		// Go / 原口径
		{"auth/login_test.go", true},
		{"test/foo.go", true},
		{"tests/foo.go", true},
		{"src/test/util.go", true},
		// JS / TS
		{"web/src/__tests__/login.test.tsx", true},
		{"web/src/export/csv.spec.ts", true},
		{"web/src/export/csv.spec.mjs", true},
		{"web/src/export/csv.test.jsx", true},
		{"web/src/export/csv.spec.vue", true},
		{"web/cypress/e2e/login.cy.ts", true},
		{"web/app.test.js", true},
		// Python
		{"app/test_upload.py", true},
		{"app/db_test.py", true},
		{"tests/conftest.py", true},
		// Shell
		{"scripts/deploy.bats", true},
		{"scripts/deploy_test.sh", true},
		{"scripts/test_deploy.sh", true},
		{"scripts/deploy_test.bash", true},
		// JVM / .NET / Swift / PHP
		{"src/test/java/com/acme/UserServiceTest.java", true},
		{"UserServiceIT.java", true},
		{"OrderServiceTest.kt", true},
		{"TestUserService.java", true},
		{"Testable.java", false},
		{"InvoiceServiceTests.cs", true},
		{"LoginViewTests.swift", true},
		{"OrderSpec.scala", true},
		{"LoginTests.m", true},
		{"OrderTests.vb", true},
		{"tests/PaymentTest.php", true},
		{"src/UserTest.cc", true},
		{"test/CalcSpec.hs", true},
		{"AppTests.fs", true},
		{"math_test.clj", true},
		{"foo_test.cljs", true},
		{"test/Token.t.sol", true},
		{"src/Main.hs", false},
		// Ruby / Rust / C-C++ / Elixir / Dart / Lua / R
		{"app/models/billing_spec.rb", true},
		{"app/models/billing_test.rb", true},
		{"app/models/test_billing.rb", true},
		{"src/parser_test.rs", true},
		{"tests/parser.rs", true},
		{"src/user_test.cc", true},
		{"src/test_parser.cpp", true},
		{"lib/user_test.exs", true},
		{"lib/user_test.ex", true},
		{"lib/login_test.dart", true},
		{"spec/parser_spec.lua", true},
		{"spec/test_parser.lua", true},
		{"tests/testthat/test-parser.R", true},
		{"test-parser.R", true},
		// YAML / Helm / BDD / Robot
		{"chart/tests/deployment_test.yaml", true},
		{"chart/tests/values.yaml", true},
		{"deployment_test.yml", true},
		{"features/login.feature", true},
		{"suites/login.robot", true},
		// 非测试文件/目录误判防护
		{"auth/login.go", false},
		{"web/src/export/csv.ts", false},
		{"web/src/export/csv.spec.md", false},
		{"web/package.json", false},
		{"docs/testing.md", false},
		{"contest/foo.go", false},
		{"testdata/foo.go", false},
		{"docs/spec/api.yaml", false},
		{"chart/templates/deployment.yaml", false},
		{"Latest.java", false},
		{"Contest.java", false},
		{"src/main/java/com/acme/UserService.java", false},
	}
	for _, c := range cases {
		if got := isTestPath(c.path); got != c.want {
			t.Errorf("isTestPath(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

// TestTestStemMultilang 多语言测试名 stem 提取 + 支撑文件不猜归属。
func TestTestStemMultilang(t *testing.T) {
	cases := []struct {
		path string
		want string
	}{
		{"auth/login_test.go", "login"},
		{"web/src/__tests__/login.test.tsx", "login"},
		{"web/src/export/csv.spec.ts", "csv"},
		{"web/src/export/csv.spec.mjs", "csv"},
		{"web/src/export/csv.test.jsx", "csv"},
		{"web/cypress/e2e/login.cy.ts", "login"},
		{"app/test_upload.py", "upload"},
		{"app/db_test.py", "db"},
		{"tests/conftest.py", ""},
		{"__tests__/helpers.ts", ""},
		{"tests/test_helpers.py", ""},
		{"tests/utils.py", ""},
		{"tests/__init__.py", ""},
		{"tests/testdata/fixture.json", ""},
		{"scripts/deploy.bats", "deploy"},
		{"tests/test-deploy.bats", "deploy"},
		{"scripts/deploy_test.sh", "deploy"},
		{"scripts/test_deploy.sh", "deploy"},
		{"src/test/java/com/acme/UserServiceTest.java", "UserService"},
		{"UserServiceTests.java", "UserService"},
		{"UserServiceIT.java", "UserService"},
		{"OrderServiceTest.kt", "OrderService"},
		{"TestUserService.java", "UserService"},
		{"src/UserTest.cc", "User"},
		{"InvoiceServiceTests.cs", "InvoiceService"},
		{"LoginViewTests.swift", "LoginView"},
		{"OrderSpec.scala", "Order"},
		{"LoginTests.m", "Login"},
		{"OrderTests.vb", "Order"},
		{"tests/PaymentTest.php", "Payment"},
		{"test/CalcSpec.hs", "Calc"},
		{"AppTests.fs", "App"},
		{"math_test.clj", "math"},
		{"foo_test.cljs", "foo"},
		{"test/Token.t.sol", "Token"},
		{"spec/models/billing_spec.rb", "billing"},
		{"app/models/test_billing.rb", "billing"},
		{"src/parser_test.rs", "parser"},
		{"tests/parser.rs", "parser"},
		{"src/user_test.cc", "user"},
		{"src/test_parser.cpp", "parser"},
		{"lib/user_test.exs", "user"},
		{"lib/login_test.dart", "login"},
		{"spec/parser_spec.lua", "parser"},
		{"spec/test_parser.lua", "parser"},
		{"tests/testthat/test-parser.R", "parser"},
		{"chart/tests/deployment_test.yaml", "deployment"},
		{"features/login.feature", "login"},
		{"suites/login.robot", "login"},
		{"tests/integration/csv.py", "csv"},
		{"__tests__/cart.js", "cart"},
	}
	for _, c := range cases {
		if got := testStem(c.path); got != c.want {
			t.Errorf("testStem(%q) = %q, want %q", c.path, got, c.want)
		}
	}
}

// TestContainsIdentWordFold 词边界匹配：user 不命中 superuser/user_service/username；
// - / . / 空白 / 斜杠 / CJK 邻接算边界；大小写不敏感。
func TestContainsIdentWordFold(t *testing.T) {
	cases := []struct {
		s, word string
		want    bool
	}{
		{"auth/superuser.go", "user", false},
		{"auth/user_service.go", "user", false},
		{"auth/username.go", "user", false},
		{"auth/user.go", "user", true},
		{"auth/user-api.ts", "user", true},
		{"web/user/util.go", "user", true},
		{"user 会话超时", "User", true},
		{"（login 相关）", "login", true},
		{"login相关", "login", true},
		{"auth/user_service.go", "user_service", true},
		{"anything", "", false},
		{"", "user", false},
	}
	for _, c := range cases {
		if got := containsIdentWordFold(c.s, c.word); got != c.want {
			t.Errorf("containsIdentWordFold(%q, %q) = %v, want %v", c.s, c.word, got, c.want)
		}
	}
}

// TestMatchesStemFilesCrossStyle 跨命名风格基名相等（snake/kebab/camel）+ 防误配。
func TestMatchesStemFilesCrossStyle(t *testing.T) {
	cases := []struct {
		files []string
		stem  string
		want  bool
	}{
		{[]string{"auth/superuser.go"}, "user", false},
		{[]string{"auth/user_service.go"}, "user", false},
		{[]string{"ui/userService.ts"}, "user", false},
		{[]string{"auth/user.go"}, "user", true},
		{[]string{"src/ui/UserCard.tsx"}, "UserCard", true},
		{[]string{"src/ui/user-card.ts"}, "UserCard", true},
		{[]string{"db/userService.go"}, "user_service", true},
		{[]string{"db/user_service.go"}, "UserService", true},
		{[]string{"web/user/util.go"}, "user", true},
		{[]string{"auth/login-service.ts"}, "login-service", true},
		// 扩展名本身不得作为 stem 命中（stem "go" 不应命中所有 .go 文件）
		{[]string{"auth/login.go"}, "go", false},
		{[]string{"web/app.ts"}, "ts", false},
	}
	for _, c := range cases {
		if got := matchesStemFiles(c.files, c.stem); got != c.want {
			t.Errorf("matchesStemFiles(%v, %q) = %v, want %v", c.files, c.stem, got, c.want)
		}
	}
}

// TestBuildTraceChainMultilang 各语言夹具：识别测试面并按名字段 inferred，不匹配仍 none + 断链。
func TestBuildTraceChainMultilang(t *testing.T) {
	cases := []struct {
		name     string
		acText   string
		evidence string
		changed  []string
		wantTest string
	}{
		{"go", "登录必须校验口令强度（login 相关）", "auth/login.go:12", []string{"auth/login.go", "auth/login_test.go"}, "auth/login_test.go"},
		{"js-ts", "登录表单需防重复提交（login）", "web/src/login.tsx:3", []string{"web/src/login.tsx", "web/src/__tests__/login.test.tsx"}, "web/src/__tests__/login.test.tsx"},
		{"python", "上传需限制文件大小", "app/upload.py:3", []string{"app/upload.py", "app/test_upload.py", "tests/conftest.py"}, "app/test_upload.py"},
		{"shell", "deploy 脚本必须幂等", "scripts/deploy.sh:1", []string{"scripts/deploy.sh", "tests/deploy.bats"}, "tests/deploy.bats"},
		{"java", "订单服务创建订单校验库存", "src/main/java/com/acme/OrderService.java:8", []string{"src/main/java/com/acme/OrderService.java", "src/test/java/com/acme/OrderServiceTest.java"}, "src/test/java/com/acme/OrderServiceTest.java"},
		{"kotlin", "OrderService 订单状态机", "src/main/kotlin/OrderService.kt:2", []string{"src/main/kotlin/OrderService.kt", "src/test/kotlin/OrderServiceTest.kt"}, "src/test/kotlin/OrderServiceTest.kt"},
		{"csharp", "InvoiceService 开票", "src/InvoiceService.cs:4", []string{"src/InvoiceService.cs", "tests/InvoiceServiceTests.cs"}, "tests/InvoiceServiceTests.cs"},
		{"ruby", "billing 计算账单", "app/models/billing.rb:5", []string{"app/models/billing.rb", "spec/models/billing_spec.rb"}, "spec/models/billing_spec.rb"},
		{"php", "Payment 支付回调", "src/Payment.php:7", []string{"src/Payment.php", "tests/PaymentTest.php"}, "tests/PaymentTest.php"},
		{"rust", "parser 解析表达式", "src/parser.rs:9", []string{"src/parser.rs", "tests/parser.rs"}, "tests/parser.rs"},
		{"cpp", "user_service 查询用户", "src/user_service.cc:3", []string{"src/user_service.cc", "tests/user_service_test.cc"}, "tests/user_service_test.cc"},
		{"swift", "LoginView 展示错误", "ios/LoginView.swift:6", []string{"ios/LoginView.swift", "ios/LoginViewTests.swift"}, "ios/LoginViewTests.swift"},
		{"scala", "Order 聚合根", "src/main/scala/Order.scala:2", []string{"src/main/scala/Order.scala", "src/test/scala/OrderSpec.scala"}, "src/test/scala/OrderSpec.scala"},
		{"elixir", "user 注册流程", "lib/user.ex:2", []string{"lib/user.ex", "test/user_test.exs"}, "test/user_test.exs"},
		{"dart", "login 页面校验", "lib/login.dart:3", []string{"lib/login.dart", "test/login_test.dart"}, "test/login_test.dart"},
		{"lua", "parser 词法分析", "src/parser.lua:4", []string{"src/parser.lua", "spec/parser_spec.lua"}, "spec/parser_spec.lua"},
		{"r", "parser 数据清洗", "R/parser.R:2", []string{"R/parser.R", "tests/testthat/test-parser.R"}, "tests/testthat/test-parser.R"},
		{"helm-yaml", "deployment 副本数", "chart/templates/deployment.yaml:1", []string{"chart/templates/deployment.yaml", "chart/tests/deployment_test.yaml"}, "chart/tests/deployment_test.yaml"},
		{"bdd", "login 行为契约", "src/login.js:1", []string{"src/login.js", "features/login.feature"}, "features/login.feature"},
		{"cypress", "login 端到端流程", "src/login.ts:1", []string{"src/login.ts", "web/cypress/e2e/login.cy.ts"}, "web/cypress/e2e/login.cy.ts"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			spec := &RequirementSpec{ACs: []AcceptanceCriterion{{ID: "AC-1", Text: c.acText}}}
			report := &ComplianceReport{Checks: []ACCheck{{ID: "AC-1", Status: ACImplemented, Evidence: c.evidence}}}
			tc := BuildTraceChain(spec, report, c.changed)
			if tc.TestsAbsent {
				t.Fatalf("应识别测试面: %+v", tc)
			}
			tr := tc.Traces[0]
			if tr.TestStatus != TestStatusInferred || len(tr.Tests) != 1 || tr.Tests[0] != c.wantTest {
				t.Fatalf("配对错: got %+v want %s", tr, c.wantTest)
			}
		})
	}
}

// TestBuildTraceChainCrossNaming 跨风格命名配对 + 未匹配 AC 仍 none/no_test_mapping。
func TestBuildTraceChainCrossNaming(t *testing.T) {
	spec := &RequirementSpec{ACs: []AcceptanceCriterion{
		{ID: "AC-1", Text: "用户卡片组件"},
		{ID: "AC-2", Text: "用户服务模块"},
		{ID: "AC-3", Text: "完全无关的导出功能"},
	}}
	report := &ComplianceReport{Checks: []ACCheck{
		{ID: "AC-1", Status: ACImplemented, Evidence: "web/src/user-card.ts:1"},
		{ID: "AC-2", Status: ACImplemented, Evidence: "db/userService.go:2"},
	}}
	changed := []string{
		"web/src/user-card.ts", "web/src/UserCard.test.tsx",
		"db/userService.go", "db/user_service_test.go",
		"web/package.json",
	}
	tc := BuildTraceChain(spec, report, changed)
	if tr := tc.Traces[0]; tr.TestStatus != TestStatusInferred || len(tr.Tests) != 1 || tr.Tests[0] != "web/src/UserCard.test.tsx" {
		t.Fatalf("UserCard 跨命名配对错: %+v", tr)
	}
	if tr := tc.Traces[1]; tr.TestStatus != TestStatusInferred || len(tr.Tests) != 1 || tr.Tests[0] != "db/user_service_test.go" {
		t.Fatalf("user_service 跨命名配对错: %+v", tr)
	}
	if tr := tc.Traces[2]; tr.TestStatus != TestStatusNone || len(tr.Tests) != 0 {
		t.Fatalf("无匹配 AC 应 none: %+v", tr)
	}
	if !slices.Contains(tc.Broken, "AC-3:no_test_mapping") {
		t.Fatalf("有测试面时未匹配应记断链: %v", tc.Broken)
	}
}

// TestBuildTraceChainNoSubstringFalsePositive stem user 不得误配 superuser/user_service/userService。
func TestBuildTraceChainNoSubstringFalsePositive(t *testing.T) {
	spec := &RequirementSpec{ACs: []AcceptanceCriterion{
		{ID: "AC-1", Text: "superuser 提权需二次确认"},
		{ID: "AC-2", Text: "user 会话超时自动登出"},
		{ID: "AC-3", Text: "user_service 表加索引"},
		{ID: "AC-4", Text: "userService 组件渲染"},
	}}
	report := &ComplianceReport{Checks: []ACCheck{
		{ID: "AC-1", Status: ACImplemented, Evidence: "auth/superuser.go:4"},
		{ID: "AC-2", Status: ACImplemented, Evidence: "auth/user.go:6"},
		{ID: "AC-3", Status: ACImplemented, Evidence: "db/user_service.go:2"},
		{ID: "AC-4", Status: ACImplemented, Evidence: "ui/userService.ts:1"},
	}}
	changed := []string{"auth/superuser.go", "db/user_service.go", "ui/userService.ts", "auth/user.go", "auth/user_test.go"}
	tc := BuildTraceChain(spec, report, changed)
	if tr := tc.Traces[1]; tr.TestStatus != TestStatusInferred || len(tr.Tests) != 1 || tr.Tests[0] != "auth/user_test.go" {
		t.Fatalf("user.go 应正常 inferred user_test.go: %+v", tr)
	}
	for _, i := range []int{0, 2, 3} {
		tr := tc.Traces[i]
		if tr.TestStatus != TestStatusNone || len(tr.Tests) != 0 {
			t.Fatalf("AC-%d 不得被 stem user 假 inferred: %+v", i+1, tr)
		}
	}
	for _, id := range []string{"AC-1", "AC-3", "AC-4"} {
		if !slices.Contains(tc.Broken, id+":no_test_mapping") {
			t.Fatalf("误配排除后应如实断链 %s: %v", id, tc.Broken)
		}
	}
}

// TestBuildTraceChainNoTestSurface 整仓零测试面：TestsAbsent + n/a，不逐条 no_test_mapping；
// code_missing 保留；JSON roundtrip 不丢字段。
func TestBuildTraceChainNoTestSurface(t *testing.T) {
	spec := &RequirementSpec{IssueRefs: []string{"#220"}, ACs: []AcceptanceCriterion{
		{ID: "AC-1", Text: "首页展示构建时间"},
		{ID: "AC-2", Text: "构建失败需告警"},
	}}
	report := &ComplianceReport{Checks: []ACCheck{
		{ID: "AC-1", Status: ACImplemented, Evidence: "src/main.js:3"},
		{ID: "AC-2", Status: ACMissing},
	}}
	// docs/spec/api.yaml 不在测试目录/命名约定内，不应被误判为测试面。
	changed := []string{"src/main.js", "src/util.js", "docs/spec/api.yaml", "README.md"}
	tc := BuildTraceChain(spec, report, changed)
	if !tc.TestsAbsent {
		t.Fatal("零测试面应置 TestsAbsent")
	}
	for _, tr := range tc.Traces {
		if tr.TestStatus != TestStatusNA || len(tr.Tests) != 0 {
			t.Fatalf("零测试面应逐条 n/a 且无测试: %+v", tr)
		}
	}
	for _, b := range tc.Broken {
		if strings.HasSuffix(b, ":no_test_mapping") {
			t.Fatalf("零测试面不应逐条 no_test_mapping: %v", tc.Broken)
		}
	}
	if len(tc.Broken) != 1 || tc.Broken[0] != "AC-2:code_missing" {
		t.Fatalf("code_missing 断链应保留: %v", tc.Broken)
	}
	raw, err := json.Marshal(tc)
	if err != nil {
		t.Fatal(err)
	}
	got := TraceChainOf(map[string]string{ArtifactTraceChain: string(raw)})
	if got == nil || !got.TestsAbsent || len(got.Traces) != 2 {
		t.Fatalf("roundtrip 丢字段: %s", raw)
	}
}

// TestBuildTraceChainOnlySupportTests 仅支撑文件/夹具也算有测试面（不误判零测试面），
// 但不产出 stem（不猜归属）。
func TestBuildTraceChainOnlySupportTests(t *testing.T) {
	spec := &RequirementSpec{ACs: []AcceptanceCriterion{{ID: "AC-1", Text: "utils 辅助函数"}}}
	changed := []string{"src/utils.go", "tests/conftest.py", "tests/utils.py"}
	tc := BuildTraceChain(spec, nil, changed)
	if tc.TestsAbsent {
		t.Fatal("存在测试支撑文件应视为有测试面")
	}
	if tr := tc.Traces[0]; tr.TestStatus != TestStatusNone || len(tr.Tests) != 0 {
		t.Fatalf("支撑文件不应产出配对: %+v", tr)
	}
}
