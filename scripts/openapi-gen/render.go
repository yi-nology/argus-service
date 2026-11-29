// render.go —— OpenAPI 3.0 YAML 渲染骨架（emitter/路径参数/操作块）。
// 输出纪律：确定性（输入序 = 输出序）——check-openapi-drift.sh 用 git diff
// 判漂移，生成物必须逐字节稳定。手写 YAML 而非引 YAML 库：任务约束
// 「标准库 + 不引新依赖」。类型映射与 schema 块在 schema.go。

package main

import (
	"strconv"
	"strings"
)

type emitter struct {
	lines  []string
	indent int
}

func q(s string) string { return strconv.Quote(s) }

// typeSchema 把 thrift 类型渲染到当前缩进的 YAML 标量/块。
// 返回值 inlined=true 表示已以块形态写完（调用方不得再写同级内容）。

func pathOpenAPI(p string) (out string, wildcards []string) {
	segs := strings.Split(p, "/")
	for i, s := range segs {
		if strings.HasPrefix(s, ":") {
			segs[i] = "{" + s[1:] + "}"
		} else if strings.HasPrefix(s, "*") {
			segs[i] = "{" + s[1:] + "}"
			wildcards = append(wildcards, s[1:])
		}
	}
	return strings.Join(segs, "/"), wildcards
}

// pathParams 从路径占位符取参数名（保持出现序）。

func pathParams(p string) []string {
	var out []string
	for _, s := range strings.Split(p, "/") {
		if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
			out = append(out, s[1:len(s)-1])
		}
	}
	return out
}

// renderParameters 路径/查询参数块（param 已是 parameters 列表项前缀）。

func renderParameters(e *emitter, m MethodDef, spec *Spec, wildcards []string) {
	// 路径参数（OpenAPI 要求全部声明且 required）。
	declared := map[string]FieldDef{}
	for _, f := range m.Params {
		if f.Path != "" {
			declared[f.Path] = f
		}
	}
	seen := map[string]bool{}
	for _, name := range pathParams(m.Path) {
		if seen[name] {
			continue
		}
		seen[name] = true
		e.line("- name: %s", name)
		e.push()
		e.line("in: path")
		e.line("required: true")
		e.line("schema:")
		e.push()
		if f, ok := declared[name]; ok {
			e.typeSchema(f.Type)
		} else {
			e.line("type: string")
		}
		e.pop()
		for _, w := range wildcards {
			if w == name {
				e.line("description: %s", q("通配段（IDL *"+name+"：owner 深层组/全 repo 匹配）"))
			}
		}
		e.pop()
	}
	// 查询参数：显式 api.query + GET 结构体参数展平。
	for _, f := range m.Params {
		if f.Query != "" {
			renderQueryParam(e, f.Query, f.Type, f.Required)
			continue
		}
		if f.Path != "" || f.Body {
			continue
		}
		if m.HTTPMethod != "get" {
			continue // 非 GET 的无注解参数归 requestBody（见 renderOperation）
		}
		// GET + 具名 struct：字段展平为查询参数（hz 表单/查询绑定语义）。
		if st := findStruct(spec, f.Type); st != nil {
			for _, sf := range st.Fields {
				name := sf.Query
				if name == "" {
					name = sf.Name
				}
				renderQueryParam(e, name, sf.Type, sf.Required)
			}
		} else {
			renderQueryParam(e, f.Name, f.Type, f.Required)
		}
	}
}

// renderQueryParam 单个查询参数列表项。

func renderQueryParam(e *emitter, name, typ string, required bool) {
	e.line("- name: %s", name)
	e.push()
	e.line("in: query")
	e.line("required: %v", required)
	e.line("schema:")
	e.push()
	e.typeSchema(typ)
	e.pop()
	e.pop()
}

// findStruct 按基名找 struct 定义。

func findStruct(spec *Spec, t string) *StructDef {
	base := baseTypeName(t)
	for i := range spec.Structs {
		if spec.Structs[i].Name == base {
			return &spec.Structs[i]
		}
	}
	return nil
}

// renderOperation 单个 HTTP 操作（summary/参数/请求体/响应）。

func renderOperation(e *emitter, m MethodDef, spec *Spec, public bool, note string) {
	_, wild := pathOpenAPI(m.Path)
	e.line("%s:", m.HTTPMethod)
	e.push()
	e.line("summary: %s", q(m.Service+"."+m.Name))
	e.line("operationId: %s", q(m.Service+"_"+m.Name))
	if note != "" {
		e.line("description: %s", q(note))
	}
	if public {
		e.line("security: []")
	}
	// 参数。
	params := pathParams(m.Path)
	hasQuery := false
	for _, f := range m.Params {
		if f.Query != "" {
			hasQuery = true
		}
		if f.Path == "" && !f.Body && f.Query == "" && m.HTTPMethod == "get" {
			hasQuery = true // GET struct 展平
		}
	}
	if len(params) > 0 || hasQuery {
		e.line("parameters:")
		e.push()
		renderParameters(e, m, spec, wild)
		e.pop()
	}
	// 请求体：无注解 struct 参数 = JSON body；POST/PUT 无 body 参数 = 原始体
	//（webhook 平台载荷 / repo-settings 原始 JSON 透传）。DELETE 无 body 不写。
	var body *FieldDef
	for i := range m.Params {
		f := &m.Params[i]
		if f.Body || (f.Path == "" && f.Query == "" && m.HTTPMethod != "get") {
			body = f
			break
		}
	}
	if body != nil || m.HTTPMethod == "post" || m.HTTPMethod == "put" {
		e.line("requestBody:")
		e.push()
		if body != nil && findStruct(spec, body.Type) != nil {
			e.line("required: true")
			e.line("content:")
			e.push()
			e.line("application/json:")
			e.push()
			e.line("schema:")
			e.push()
			e.line("$ref: %s", q("#/components/schemas/"+baseTypeName(body.Type)))
			e.pop()
			e.pop()
			e.pop()
		} else {
			e.line("description: %s", q("原始 JSON 请求体（不经 IDL struct 绑定，见端点说明）"))
			e.line("content:")
			e.push()
			e.line("application/json:")
			e.push()
			e.line("schema:")
			e.push()
			e.line("type: object")
			e.pop()
			e.pop()
			e.pop()
		}
		e.pop()
	}
	// 响应。
	e.line("responses:")
	e.push()
	e.line("'200':")
	e.push()
	e.line("description: %s", q("成功（信封 code=0）"))
	e.line("content:")
	e.push()
	e.line("application/json:")
	e.push()
	name, known := schemaNameOf(spec, m.ResultType)
	if known {
		renderEnvelopeData(e, name)
	} else {
		renderEnvelopeData(e, "")
	}
	e.pop()
	e.pop()
	e.pop()
	e.pop()
	e.line("default:")
	e.push()
	renderError(e)
	e.pop()
	e.pop()
}
