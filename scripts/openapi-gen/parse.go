// parse.go —— thrift 子集解析器（scripts/openapi-gen 的输入面）。
// 覆盖面（argus 实际 IDL 语法，不追求 thrift 全集）：enum/struct/service 方法
// （api.get/post/put/delete + path/query/body 注解，签名可跨行）；
// include/namespace/typedef 跳过。扫描基元在 scan.go。

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

type Spec struct {
	Enums   []EnumDef
	Structs []StructDef
	Methods []MethodDef // 跨 service 块展平，声明序（确定性输出的前提）
}

// EnumDef enum 声明。

type EnumDef struct {
	Name   string
	Values []EnumValue
}

// EnumValue enum 取值（NAME = n）。

type EnumValue struct {
	Name   string
	Number int
}

// StructDef struct 声明。

type StructDef struct {
	Name   string
	Fields []FieldDef
}

// FieldDef struct 字段或方法参数（两者语法同源）。

type FieldDef struct {
	Required bool
	Type     string
	Name     string
	Path     string // api.path="x"
	Query    string // api.query="x"
	Body     bool   // api.body（本仓 IDL 未用，识别备用）
}

// MethodDef service 方法 + HTTP 注解。

type MethodDef struct {
	Service    string
	Name       string
	ResultType string
	Params     []FieldDef
	HTTPMethod string // get / post / put / delete
	Path       string
}

// ParseDir 解析目录下全部 *.thrift（文件名排序 = 确定性输入序）。

func ParseDir(dir string) (*Spec, error) {
	paths, err := filepath.Glob(filepath.Join(dir, "*.thrift"))
	if err != nil {
		return nil, err
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("目录 %s 无 .thrift 文件", dir)
	}
	sort.Strings(paths)
	spec := &Spec{}
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		if err := spec.parseFile(string(b)); err != nil {
			return nil, fmt.Errorf("%s: %w", filepath.Base(p), err)
		}
	}
	return spec, nil
}

// stripComments 去注释（// 行注释与 /* */ 块注释），保留字符串字面量原文
// ——api.get="/tasks" 这类注解串不能被误伤。

func (s *Spec) parseFile(src string) error {
	src = stripComments(src)
	i := 0
	for i < len(src) {
		ident, next := readIdent(src, i)
		if ident == "" {
			i = next
			continue
		}
		switch ident {
		case "enum":
			name, body, ni, err := readNamedBlock(src, next)
			if err != nil {
				return err
			}
			s.Enums = append(s.Enums, EnumDef{Name: name, Values: parseEnumBody(body)})
			i = ni
		case "struct":
			name, body, ni, err := readNamedBlock(src, next)
			if err != nil {
				return err
			}
			s.Structs = append(s.Structs, StructDef{Name: name, Fields: parseFields(body)})
			i = ni
		case "service":
			name, body, ni, err := readNamedBlock(src, next)
			if err != nil {
				return err
			}
			if err := s.parseService(name, body); err != nil {
				return err
			}
			i = ni
		case "typedef":
			// 别名不展开（OpenAPI 侧按基础类型退化）：跳过整条声明到分隔符。
			for next < len(src) && src[next] != ',' && src[next] != ';' && src[next] != '\n' {
				next++
			}
			i = next
		default:
			i = next
		}
	}
	return nil
}

func parseEnumBody(body string) []EnumValue {
	var out []EnumValue
	for _, chunk := range splitTop(body, ',') {
		m := enumRe.FindStringSubmatch(strings.TrimSpace(chunk))
		if m == nil {
			continue
		}
		n, _ := strconv.Atoi(m[2])
		out = append(out, EnumValue{Name: m[1], Number: n})
	}
	return out
}

// parseFields 解析字段/参数块（逗号/分号分隔；类型可含 map<k, v> 尖括号）。

func parseFields(body string) []FieldDef {
	var out []FieldDef
	for _, chunk := range splitTop(body, ',', ';') {
		t := strings.TrimSpace(chunk)
		if t == "" {
			continue
		}
		m := fieldRe.FindStringSubmatch(t)
		if m == nil {
			continue // 残缺条目跳过（生成器容错面）
		}
		f := FieldDef{Required: m[2] == "required", Type: strings.TrimSpace(m[3]), Name: m[4]}
		if ann := m[5]; ann != "" {
			for _, am := range annRe.FindAllStringSubmatch(ann, -1) {
				switch am[1] {
				case "path":
					f.Path = am[2]
				case "query":
					f.Query = am[2]
				case "body":
					f.Body = true
				}
			}
		}
		out = append(out, f)
	}
	return out
}

// splitTop 顶层分隔符切分（尖括号/圆括号/花括号/字符串内不切）。

func (s *Spec) parseService(svcName, body string) error {
	i := 0
	for i < len(body) {
		ret, ni := readIdent(body, i)
		if ret == "" {
			break
		}
		// 返回类型可为容器：list<X>——尖括号段并入类型名。
		if ni < len(body) && body[ni] == '<' {
			if gt := strings.IndexByte(body[ni:], '>'); gt > 0 {
				ret += body[ni : ni+gt+1]
				ni += gt + 1
			}
		}
		name, nj := readIdent(body, ni)
		if name == "" {
			break
		}
		k := nj
		for k < len(body) && (body[k] == ' ' || body[k] == '\t' || body[k] == '\n') {
			k++
		}
		if k >= len(body) || body[k] != '(' {
			return fmt.Errorf("%s.%s 参数表缺失", svcName, name)
		}
		paramsEnd := matchParen(body, k)
		if paramsEnd < 0 {
			return fmt.Errorf("%s.%s 参数表不配平", svcName, name)
		}
		params := parseFields(body[k+1 : paramsEnd])
		i = paramsEnd + 1
		// 注解组：(api.get="...")；可跨行（跳过空白后仍须是 '('）。
		for i < len(body) && (body[i] == ' ' || body[i] == '\t' || body[i] == '\n' || body[i] == '\r') {
			i++
		}
		if i >= len(body) || body[i] != '(' {
			return fmt.Errorf("%s.%s 缺 api 注解", svcName, name)
		}
		annEnd := matchParen(body, i)
		if annEnd < 0 {
			return fmt.Errorf("%s.%s api 注解不配平", svcName, name)
		}
		ann := annRe.FindStringSubmatch(body[i+1 : annEnd])
		if ann == nil {
			return fmt.Errorf("%s.%s api 注解无 HTTP 绑定", svcName, name)
		}
		s.Methods = append(s.Methods, MethodDef{
			Service: svcName, Name: name, ResultType: ret,
			Params: params, HTTPMethod: ann[1], Path: ann[2],
		})
		i = annEnd + 1
	}
	return nil
}
