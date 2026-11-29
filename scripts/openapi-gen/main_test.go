// main_test.go —— 开放契约生成器单测（D7）：样例 thrift → OpenAPI YAML 正确性。
package main

import (
	"strings"
	"testing"
)

// sampleThrift 覆盖解析面关键形态：enum、struct（required/optional/容器）、
// service 方法（path/query 注解、多行签名、GET struct 展平、POST body）。
const sampleThrift = `
namespace go argus
include "other.thrift"

enum Color {
    RED = 0,
    BLUE = 1, // 注释干扰
}

struct Item {
    1: required string name,
    2: optional i32 count,
    3: optional list<string> tags,
}

struct ListReq {
    1: optional string status (api.query="status"),
    2: optional i32 limit (api.query="limit"),
}

struct CreateResp {
    1: required string id,
}

service SampleService {
    CreateResp Create(1: Item request) (api.post="/items")
    Item Get(1: string itemId (api.path="itemId")) (api.get="/items/:itemId")
    Item List(1: ListReq request) (api.get="/items")
    Item Rename(
        1: string itemId (api.path="itemId"),
        2: Item request)
        (api.put="/items/:itemId")
}
`

func TestParseSampleThrift(t *testing.T) {
	spec := &Spec{}
	if err := spec.parseFile(sampleThrift); err != nil {
		t.Fatal(err)
	}
	if len(spec.Enums) != 1 || spec.Enums[0].Name != "Color" || len(spec.Enums[0].Values) != 2 {
		t.Fatalf("enum 解析不符: %+v", spec.Enums)
	}
	if spec.Enums[0].Values[1] != (EnumValue{Name: "BLUE", Number: 1}) {
		t.Fatalf("enum 取值不符: %+v", spec.Enums[0].Values)
	}
	if len(spec.Structs) != 3 {
		t.Fatalf("struct 数=%d 想要 3: %+v", len(spec.Structs), spec.Structs)
	}
	item := spec.Structs[0]
	if item.Name != "Item" || len(item.Fields) != 3 || item.Fields[2].Type != "list<string>" {
		t.Fatalf("Item 字段不符: %+v", item)
	}
	if len(spec.Methods) != 4 {
		t.Fatalf("方法数=%d 想要 4: %+v", len(spec.Methods), spec.Methods)
	}
	m := spec.Methods[0]
	if m.HTTPMethod != "post" || m.Path != "/items" || m.ResultType != "CreateResp" {
		t.Fatalf("Create 解析不符: %+v", m)
	}
	if len(m.Params) != 1 || m.Params[0].Type != "Item" {
		t.Fatalf("Create 参数应为 body struct: %+v", m.Params)
	}
	get := spec.Methods[1]
	if get.Params[0].Path != "itemId" {
		t.Fatalf("Get path 注解不符: %+v", get.Params)
	}
}

// TestRenderSampleYAML 样例 thrift 产出正确 yaml：路径/方法/参数/请求体/信封。
func TestRenderSampleYAML(t *testing.T) {
	spec := &Spec{}
	if err := spec.parseFile(sampleThrift); err != nil {
		t.Fatal(err)
	}
	yaml := RenderDoc(spec)

	for _, want := range []string{
		"openapi: 3.0.3",
		`/items:`,
		`/items/{itemId}:`,
		"post:", "get:", "put:",
		`$ref: "#/components/schemas/Item"`,
		`$ref: "#/components/schemas/CreateResp"`,
		`$ref: "#/components/schemas/Envelope"`,
		"in: path",
		"name: status",
		"name: limit",
		"bearerAuth:",
		`/learnings/{key}/review:`, // 手挂 G5 路由恒在产物里
	} {
		if !strings.Contains(yaml, want) {
			t.Fatalf("YAML 缺少 %q\n%s", want, yaml)
		}
	}
	// operationId 形态：Service_Method（跨 service 名唯一性兜底）。
	if !strings.Contains(yaml, "operationId: \"SampleService_Create\"") {
		t.Fatalf("operationId 形态不符:\n%s", yaml)
	}
}
