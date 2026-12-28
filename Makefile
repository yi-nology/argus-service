# Argus 构建与运行（学习期本机/内网；集群部署走 buildkit+ArgoCD）
BINARY  := argus
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
# 版本元数据注入（v3.147.0）：main.version（报告头/AgentCard）与 oekit core/version.Version
# （/version 端点）同值；BuildCommit/BuildBranch/BuildTime 只进 core/version。
GIT_COMMIT := $(shell git rev-parse --short HEAD 2>/dev/null || echo unknown)
GIT_BRANCH := $(shell git rev-parse --abbrev-ref HEAD 2>/dev/null || echo unknown)
BUILD_TIME := $(shell date -u '+%Y-%m-%dT%H:%M:%SZ')
OEKIT_VER  := github.com/oekit/core/version
LDFLAGS    := -s -w -X main.version=$(VERSION) -X $(OEKIT_VER).Version=$(VERSION) -X $(OEKIT_VER).BuildCommit=$(GIT_COMMIT) -X $(OEKIT_VER).BuildBranch=$(GIT_BRANCH) -X $(OEKIT_VER).BuildTime=$(BUILD_TIME)
GOFILES := $(shell find . -name "*.go")

.PHONY: help build run test race vet lint fmt arch arch-baseline cover cover-baseline docs docs-check crossbuild modcheck verify e2e it eval eval-real eval-baseline eval-baseline-real eval-intel eval-candidates quality-report chaos chaos-container check docker compose-up compose-down k8s-apply deploy-latest clean openapi-gen

help:
	@echo "make build   - 编译二进制（静态，可跨平台）"
	@echo "make run     - 本地运行（自动加载 lacus/.env 与 ./.env）"
	@echo "make test    - 全量测试（-race，与 CI test job 同参）"
	@echo "make race    - race 取证式门禁（kernel raceprobe：失败形态机器判定+楔死串行复核+取证落盘）"
	@echo "make lint    - 静态门禁三合一：vet + staticcheck + gofmt（与 CI lint job 同参）"
	@echo "make arch    - 可执行架构守卫：分层白名单/组合根单向性/包文档完整性"
	@echo "make e2e     - E2E 双打桩场景集（不联网，mock LLM）"
	@echo "make it      - 真实 LLM 集成测试（ARGUS_IT=1，走 lacus/.env 的 OPENAI_*）"
	@echo "make eval    - golden PR 评测集·打桩回归（编排语义固化，不联网）"
	@echo "make eval-real - golden PR 评测·真实模型 A/B（ARGUS_EVAL=1，verdict 命中率）"
	@echo "make eval-baseline - 基准集评测跑批·打桩（P2-02 #25，指标报告样例）"
	@echo "make eval-intel - Review Intelligence V15 benchmark（#350：≥2 Harness 可复现对比报告）"
	@echo "make eval-baseline-real - 基准集评测跑批·真实模型（ARGUS_EVAL=1，Precision/Recall/稳定性）"
	@echo "make eval-candidates - 误报/回归候选清单（Phase 4，人工合入金标准）"
	@echo "make quality-report - 批次质量环比报告（Phase 4，同口径纪律）"
	@echo "make quality-gate - 同口径质量门禁（最新两批 F1/误报率/Unlabeled 阈值判定）"
	@echo "make chaos   - 混沌测试矩阵·五族故障实弹回归（P2-01 #24，报告落盘）"
	@echo "make chaos-container - 容器级混沌·真 pg/MySQL 故障注入（#24 批 C，需 docker）"
	@echo "make check   - govulncheck 漏洞扫描"
	@echo "make crossbuild - 三平台交叉编译门禁（linux/amd64、linux/arm64、darwin/arm64）"
	@echo "make modcheck - 模块面门禁：replace 允许清单 + 禁 go.work + go mod verify"
	@echo "make docs-check - 生成物一致性校验（不写文件）"
	@echo "make docker  - 构建镜像 argus:$(VERSION)"
	@echo "make compose-up / compose-down - docker-compose 部署（deploy/docker-compose）"
	@echo "make k8s-apply - kustomize 部署到当前集群（deploy/k8s）"
	@echo "make deploy-latest - 备份+升级 43 最新镜像（TAG=sha-xxxxxxx；见 deploy/k8s43/README.md）"
	@echo "make clean   - 清理本地产物"

build:
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY) .

run: build
	./bin/$(BINARY)

# 与 CI test-sqlite/test-mysql job 同参：-race 抓数据竞争，-timeout 防挂死拖垮流水线。
# 命令口径单源在此；CI 只调 make 目标，不各自拼参数。
# timeout=600s（自 300s 上调）：storage 用例在真方言（MySQL/PG）下每用例独立建库+
# 全量迁移 ≈0.8s，177 用例 × -race 开销贴着 300s 悬崖（历史上 flaky 红绿摇摆，
# 用例增长后必爆）。守卫语义是「防挂死」不是「跑得慢就杀」——挂死 10 分钟烧穿
# 仍会红，慢而健康的套件不该被误杀。
test:
	go test ./... -count=1 -race -timeout=600s

# race 门禁取证式看门狗（kernel v0.49.0 红利收编 cmd/raceprobe）：跑 -race 且对
# 失败做机器形态分类（data-race / test-hang / startup-wedge / …），启动期楔死形态
# 再做串行复核（反事实实验：同树 -p 1 重跑受害包），取证落盘（原始输出+结论块）。
# 三段预算咬合：timeout 传 go test → cmd/go 兜底闹钟 = timeout+1m → watchdog 必须
# 更晚（否则拿不到楔死指纹、判定退化 unknown，工具自己拒）。与 test 的分工：test
# 是 CI 同参原口径（300s），race 是取证增强形态（10m 预算 + 判定 + 复核）——门禁红
# 时用它复盘归因（代码面 vs 环境面），不猜。
race:
	go run github.com/yi-nology/goagent-kernel/cmd/raceprobe \
	  -packages ./... \
	  -timeout 10m \
	  -watchdog 30m \
	  -out $(or $(TMPDIR),/tmp)/argus-race \
	  -recheck true

e2e:
	go test ./test/e2e/ -count=1 -v

# 可执行架构守卫：architecture-policy.yaml + kernel archcheck（声明面=可执行面）
# + 包文档完整性与部署形态清单一致性（archcheck 不覆盖的那两项）。
# 依赖方向变更先改 policy；新增部署形态把路径加进 test/arch。
arch:
	go run . archcheck
	go test ./test/arch/ -count=1

# 版本一致性门禁（#65）：Chart/README/CHANGELOG/releases 五处同源（tag 构建加
# git tag 对账）。发布只改一处版本源：scripts/sync-version.sh <vX.Y.Z>。
version-check:
	./scripts/check-version-consistency.sh

# 阈值/例外基线只允许收缩：拆分动作完成后跑本目标。
arch-baseline:
	go run . archcheck --write-baseline

# 覆盖率棘轮：全局地板 + 单包不下降 + 新包 70%（baseline 只升不降）。
# 命令入口层 internal/cli（原 cmd/ 收编）不计入棘轮：与组合根同口径——
# 入口适配层的行为由 make verify 的门禁自检与单二进制冒烟覆盖，不拉低领域包口径。
COVER_PKGS := $(shell go list ./internal/... | grep -v '/internal/cli')
cover:
	go test $(COVER_PKGS) -count=1 -coverprofile=coverage.out
	go run . covergate

cover-baseline:
	go test $(COVER_PKGS) -count=1 -coverprofile=coverage.out
	go run . covergate -write

# 文档面：llms.txt + ARCHITECTURE.md 分层表由 policy 生成（CI docsync 断言一致）。
docs:
	go run . docgen

# 只校验不写盘：CI docs-sync 用本目标，生成物漂移即红。
docs-check:
	go run . docgen -check

# 交叉编译门禁：发布面三平台全覆盖（CGO 关闭；纯 Go 依赖）。
# 任一平台因构建标签/平台 API 失败即红，不静默跳过。
crossbuild:
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build ./...
	CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build ./...
	CGO_ENABLED=0 GOOS=darwin GOARCH=arm64 go build ./...

# 模块面门禁：上游依赖零 replace（#352 清零，允许清单为空），
# 任何新增 replace、仓内 go.work 或 go mod verify 失败即红。判据走
# `go mod edit -json` 的 AST（internal/cli/modcheck），前导空格与 replace(...) 块形态
# 同样被看见——文本 grep 的等价写法绕过面在此关闭。
modcheck:
	go run . modcheck

# 本地单一入口：与 CI 各门禁同参。
verify: vet lint test arch cover eval crossbuild modcheck docs-check

# IDL 再生成（v6.3.0）：改 idl/*.thrift 后必跑，生成物收编进提交；
# CI idl-drift job 用同命令 + git diff 断言同步（防生成物手改失真）。
idl-gen:
	hz update --idl idl/argus.thrift --module github.com/yi-nology/argus
	@command -v goimports >/dev/null 2>&1 || GOFLAGS= go install golang.org/x/tools/cmd/goimports@latest
	goimports -w biz/handler/argus/ # hz 每次 update 机械重写 handler import（stub 视角，可能悬空），goimports 收敛为函数体真实依赖

# OpenAPI 产物（D7）：idl/*.thrift + 手挂路由 → docs/api/openapi.yaml。
# hz v0.9.8 无 OpenAPI 输出（实测只有 new/update/model/client），故走
# scripts/openapi-gen（标准库 thrift 子集解析，零新依赖）。
# CI 漂移门禁：scripts/check-openapi-drift.sh（重生成 + git diff --exit-code）。
openapi-gen:
	go run ./scripts/openapi-gen -idl idl -out docs/api/openapi.yaml

it:
	ARGUS_IT=1 go test ./test/e2e/ -run TestIntegration -count=1 -v

# golden PR 评测集（v3.10.0，G1a）：打桩回归固化编排语义；真实模式做模型 A/B
eval:
	go test ./test/e2e/ -run TestGoldenReviewEval -count=1 -v

eval-real:
	ARGUS_EVAL=1 go test ./test/e2e/ -run TestGoldenReviewEval -count=1 -v -timeout 150m

# 基准集评测跑批（P2-02，#25）：装载 eval/baseline 打桩跑批出指标报告样例
# （artifact 面 eval/results/baseline-sample.md，与真实跑批 baseline-latest.*
# 分名防覆盖）；指标口径单源见 docs/ops/eval-baseline.md（不联网，CI 常跑）。
eval-baseline:
	go test ./test/evalq/ -run TestEvalPipelineStub -count=1 -v

# Review Intelligence V15 benchmark（#350）：固定数据集（eval/intel + eval/golden）
# 对比 ≥2 Harness 的质量/成本/时延，产出可复现 JSON/Markdown 报告；打桩跑批
# 校验 fixture（eval/intel/example-report.*）并写 eval/results/intel-stub.*。
eval-intel:
	go test ./test/reviewintel/ -count=1 -v

# 基准集评测跑批·真实模型（P2-02，#25）：单发审查 Reviewer 装配真实模型
# （ARGUS_EVAL=1 + lacus/.env 的 OPENAI_*，形态照 eval-real）；裁决稳定性轮数
# 由 ARGUS_EVAL_STABILITY 控制（缺省 3），报告覆盖写 eval/results/baseline-latest.*。
eval-baseline-real:
	ARGUS_EVAL=1 go test ./test/evalq/ -run TestEvalBaselineRealModel -count=1 -v -timeout 150m

# 质量运营（Phase 4）：候选清单（机器产候选、人工合入金标准红线）+ 批次
# 环比报告（同口径纪律，跨口径切换线禁直比）——纯数据面不联网。
eval-candidates:
	go test ./test/quality/ -run TestEvalCandidates -count=1 -v

quality-report:
	go test ./test/quality/ -run TestQualityReport -count=1 -v

# 同口径质量门禁（v8.5.0，roadmap §8）：最新两批环比，F1 跌 >0.05 /
# 干净样例误报率涨 >0.05 / Unlabeled 增 >10 → 失败；跨口径切换线跳过。
quality-gate:
	go test ./test/quality/ -run TestQualityGate -count=1 -v

# 混沌测试矩阵（P2-01，#24）：五族故障 × 注入点逐格实弹回归，
# 报告落 test/chaos/results/（chaos-latest.{json,md}，CI artifact 面）。
chaos:
	go test ./test/chaos/ -run TestChaosMatrix -count=1 -v

# 容器级混沌（#24 批 C）：testcontainers 起真 pg/MySQL 跑五探针（行锁
# fencing / SKIP LOCKED 双抢 / 唯一索引撞键 / 预留超卖 / 停机有界失败+恢复）
# + runner 预算闸停机分支。独立入口不进 make test 默认面（需 docker；
# ARGUS_CHAOS_DIALECT=postgres|mysql 可单方言调试）。报告落
# test/chaos/results/chaos-container-latest.*（与矩阵报告分名）。
chaos-container:
	ARGUS_CHAOS_CONTAINER=1 go test ./test/chaos/ ./internal/runner/ \
		-run 'TestContainerChaos|TestBudgetGateContainerDown' -count=1 -v -timeout 20m

vet:
	go vet ./...

# staticcheck 钉版本：CI 与本地缺失时安装同一版本，避免 @latest 漂移把
# "新检查器报新问题"冒充代码回归；升级版本是显式动作（改这个变量 + 过一次全量）。
# 2026.2.2：go toolchain 1.27.2 起 export data v5，2026.2.1 内嵌 x/tools 只认到 v4
# （"export data version 5 is greater than maximum supported version 4"）。
STATICCHECK_VERSION ?= 2026.2.2

# 静态门禁三合一（与 CI lint job 同参）：vet + staticcheck + gofmt。
# 命令口径单源在此——本地 make lint 过 = CI lint 过，不再各自拼参数。
lint: vet
	@command -v staticcheck >/dev/null 2>&1 || GOFLAGS= go install honnef.co/go/tools/cmd/staticcheck@$(STATICCHECK_VERSION)
	staticcheck $$(go list ./... | grep -v '/biz/model/')
	@unformatted=$$(gofmt -l internal cmd test 2>/dev/null); \
		if [ -n "$$unformatted" ]; then echo "gofmt 未格式化:"; echo "$$unformatted"; exit 1; fi

fmt:
	gofmt -l -w $(shell find internal cmd test -name "*.go" 2>/dev/null)

check:
	@command -v govulncheck >/dev/null 2>&1 || go install golang.org/x/vuln/cmd/govulncheck@latest
	govulncheck ./...

docker:
	# go mod 模式（v3.1）：依赖经 module proxy / SSH 直拉（见 Dockerfile），不再 vendor
	DOCKER_BUILDKIT=1 docker build --ssh default -t argus:$(VERSION) .

compose-up:
	docker compose -f deploy/docker-compose/compose.yaml -p argus up -d --build

compose-down:
	docker compose -f deploy/docker-compose/compose.yaml -p argus down

k8s-apply:
	kubectl apply -k deploy/k8s

deploy-latest:
	./deploy/k8s43/deploy-latest.sh $(TAG)

clean:
	rm -rf bin argus.db argus.db-shm argus.db-wal
