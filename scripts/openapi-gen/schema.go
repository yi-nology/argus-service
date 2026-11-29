// schema.go —— thrift 类型 → OpenAPI schema 映射 + components.schemas 渲染
//（Envelope 信封/struct/enum）。与 render.go 同包；独立成文件仅为过
// 400 行/文件阈值。

package main

import (
	"fmt"
	"strings"
)

func (e *emitter) line(format string, args ...any) {
	e.lines = append(e.lines, strings.Repeat("  ", e.indent)+fmt.Sprintf(format, args...))
}

func (e *emitter) push() { e.indent++ }

func (e *emitter) pop() { e.indent-- }

func (e *emitter) String() string { return strings.Join(e.lines, "\n") + "\n" }

// q YAML 双引号安全引号（JSON 转义是 YAML 双引号子集）。

func (e *emitter) typeSchema(t string) {
	switch {
	case t == "string" || t == "binary":
		if t == "binary" {
			e.line("type: string")
			e.line("format: byte")
			return
		}
		e.line("type: string")
	case t == "bool":
		e.line("type: boolean")
	case t == "byte" || t == "i8" || t == "i16" || t == "i32":
		e.line("type: integer")
		e.line("format: int32")
	case t == "i64":
		e.line("type: integer")
		e.line("format: int64")
	case t == "double":
		e.line("type: number")
		e.line("format: double")
	case strings.HasPrefix(t, "list<") && strings.HasSuffix(t, ">"):
		e.line("type: array")
		e.line("items:")
		e.push()
		e.typeSchema(strings.TrimSpace(t[5 : len(t)-1]))
		e.pop()
	case strings.HasPrefix(t, "set<") && strings.HasSuffix(t, ">"):
		e.line("type: array")
		e.line("uniqueItems: true")
		e.line("items:")
		e.push()
		e.typeSchema(strings.TrimSpace(t[4 : len(t)-1]))
		e.pop()
	case strings.HasPrefix(t, "map<") && strings.HasSuffix(t, ">"):
		e.line("type: object")
		e.line("additionalProperties:")
		e.push()
		inner := strings.TrimSpace(t[4 : len(t)-1])
		if i := strings.IndexByte(inner, ','); i > 0 {
			e.typeSchema(strings.TrimSpace(inner[i+1:]))
		} else {
			e.line("type: string")
		}
		e.pop()
	default:
		// 具名类型（struct/enum/typedef 别名，可带 namespace 前缀）。
		e.line("$ref: %s", q("#/components/schemas/"+baseTypeName(t)))
	}
}

// baseTypeName 去 namespace 前缀：task.CreateTaskRequest → CreateTaskRequest。

func baseTypeName(t string) string {
	if i := strings.LastIndexByte(t, '.'); i >= 0 {
		return t[i+1:]
	}
	return t
}

// schemaNameOf 具名类型的组件名（未知类型退化为自由对象）。

func schemaNameOf(spec *Spec, t string) (name string, known bool) {
	base := baseTypeName(t)
	for _, s := range spec.Structs {
		if s.Name == base {
			return base, true
		}
	}
	for _, e := range spec.Enums {
		if e.Name == base {
			return base, true
		}
	}
	return base, false
}

// renderSchemas 组件 schema：Envelope + struct + enum（声明序）。

func renderSchemas(e *emitter, spec *Spec) {
	e.line("schemas:")
	e.push()
	renderEnvelope(e)
	for _, st := range spec.Structs {
		e.line("%s:", st.Name)
		e.push()
		e.line("type: object")
		if len(st.Fields) > 0 {
			var req []string
			for _, f := range st.Fields {
				if f.Required {
					req = append(req, f.Name)
				}
			}
			if len(req) > 0 {
				e.line("required: [%s]", strings.Join(req, ", "))
			}
			e.line("properties:")
			e.push()
			for _, f := range st.Fields {
				e.line("%s:", f.Name)
				e.push()
				e.typeSchema(f.Type)
				e.pop()
			}
			e.pop()
		}
		e.pop()
	}
	for _, en := range spec.Enums {
		e.line("%s:", en.Name)
		e.push()
		// 序列化为整数（idl-gen 未开 --json_enumstr）；取值名单进 description。
		e.line("type: integer")
		e.line("format: int32")
		parts := make([]string, 0, len(en.Values))
		for _, v := range en.Values {
			parts = append(parts, fmt.Sprintf("%s=%d", v.Name, v.Number))
		}
		e.line("description: %s", q("enum: "+strings.Join(parts, ", ")))
		e.pop()
	}
	// schemas 块保持打开：调用方续写 renderLearningsSchemas 后统一 pop。
}

// renderEnvelope 统一响应信封（oekit/middleware.Response：code/data/message/trace_id）。

func renderEnvelope(e *emitter) {
	e.line("Envelope:")
	e.push()
	e.line("type: object")
	e.line("description: %s", q("统一响应信封 {code, data, message, trace_id}（oekit/middleware.ResponseMiddleware 自动包装；code=0 成功，非 0 失败时 data 为 null）"))
	e.line("required: [code, message, trace_id]")
	e.line("properties:")
	e.push()
	e.line("code:")
	e.push()
	e.line("type: integer")
	e.line("description: %s", q("业务状态码：0=成功，非 0=失败"))
	e.pop()
	e.line("data:")
	e.push()
	e.line("nullable: true")
	e.line("description: %s", q("业务数据，失败时为 null；形态随端点，见各响应 allOf 的 data 覆写"))
	e.pop()
	e.line("message:")
	e.push()
	e.line("type: string")
	e.pop()
	e.line("trace_id:")
	e.push()
	e.line("type: string")
	e.line("description: %s", q("链路追踪 ID，贯穿请求日志"))
	e.pop()
	e.pop()
	e.pop()
}

// renderEnvelopeData 响应 200 的信封 + data 覆写（allOf）。

func renderEnvelopeData(e *emitter, dataSchema string) {
	e.line("schema:")
	e.push()
	e.line("allOf:")
	e.push()
	e.line("- $ref: %s", q("#/components/schemas/Envelope"))
	e.line("- type: object")
	e.push()
	e.line("properties:")
	e.push()
	e.line("data:")
	e.push()
	if dataSchema == "" {
		e.line("nullable: true")
	} else {
		e.line("$ref: %s", q("#/components/schemas/"+dataSchema))
	}
	e.pop()
	e.pop()
	e.pop()
	e.pop()
	e.pop()
}

// renderError 响应 default 的错误信封（data 恒 null）。

func renderError(e *emitter) {
	e.line("description: %s", q("失败（信封 code≠0，data=null）"))
	e.line("content:")
	e.push()
	e.line("application/json:")
	e.push()
	e.line("schema:")
	e.push()
	e.line("$ref: %s", q("#/components/schemas/Envelope"))
	e.pop()
	e.pop()
	e.pop()
}

// pathOpenAPI hz 路径 → OpenAPI 路径；返回通配段名（*repo 之类，供 description）。
