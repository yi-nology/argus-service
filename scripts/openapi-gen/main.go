// main.go —— OpenAPI 3.0 产物生成器入口（D7）：idl/*.thrift + 手挂路由
// → docs/api/openapi.yaml。
//
// 为什么自己写：hz v0.9.8（CI 钉版）只有 new/update/model/client 四个子命令，
// 无 OpenAPI 输出（实测 --help）——走「标准库 thrift 子集解析」路线，零新依赖。
// 入口：make openapi-gen（CI 漂移门禁 scripts/check-openapi-drift.sh 同源）。
//
// 输出组成：① IDL 48 条路由 ② registerCustom 手挂路由（/healthz /readyz
// /version /metrics /mcp）③ G5 learnings 手挂路由 ④ 统一响应信封 + Bearer
// 鉴权说明。文件拆分（custom.go/learnings.go/parse.go/render.go/schema.go/scan.go）
// 为过 400 行/文件阈值，同包纯移动。

package main

import (
	"flag"
	"fmt"
	"os"
)

var publicPaths = map[string]bool{
	"/auth/login":         true,
	"/auth/accept-invite": true,
	"/webhook/:platform":  true,
}

// opNotes 端点级契约补充（序列化行为与信封豁免）。

var opNotes = map[string]string{
	"EventsService_Events":   "SSE 事件流（text/event-stream）；响应 struct 仅是路由锚点，非 JSON 信封",
	"WebhookService_Receive": "平台 webhook 载荷（签名校验，非 Bearer）；请求体为平台原始 JSON，不经 IDL struct 绑定",
}

func main() {
	idlDir := flag.String("idl", "idl", "thrift IDL 目录")
	out := flag.String("out", "docs/api/openapi.yaml", "输出 YAML 路径")
	flag.Parse()

	spec, err := ParseDir(*idlDir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "解析 IDL 失败:", err)
		os.Exit(1)
	}
	yaml := RenderDoc(spec)
	if err := os.WriteFile(*out, []byte(yaml), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "写输出失败:", err)
		os.Exit(1)
	}
	fmt.Printf("openapi: %s（IDL 方法 %d + 手挂路由）\n", *out, len(spec.Methods))
}

// RenderDoc 整份 OpenAPI 文档（导出供测试消费）。
