// scan.go —— thrift 文本扫描基元（注释剥除/标识符/括号配平/顶层切分）。
// 与 parse.go 同包；独立成文件仅为过 400 行/文件阈值。

package main

import (
	"fmt"
	"regexp"
	"strings"
)

func stripComments(src string) string {
	var b strings.Builder
	inStr, inLine, inBlock := false, false, false
	for i := 0; i < len(src); i++ {
		c := src[i]
		switch {
		case inLine:
			if c == '\n' {
				inLine = false
				b.WriteByte(c)
			}
		case inBlock:
			if c == '*' && i+1 < len(src) && src[i+1] == '/' {
				inBlock = false
				i++
			}
		case inStr:
			b.WriteByte(c)
			if c == '\\' && i+1 < len(src) {
				i++
				b.WriteByte(src[i])
				continue
			}
			if c == '"' {
				inStr = false
			}
		case c == '"':
			inStr = true
			b.WriteByte(c)
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			inLine = true
			i++
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			inBlock = true
			i++
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// parseFile 解析单文件（注释已剥除）里的 enum/struct/service/typedef。

var (
	identRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.]*`)
	annRe   = regexp.MustCompile(`api\.(get|post|put|delete|path|query|body)\s*=\s*"([^"]*)"`)
	fieldRe = regexp.MustCompile(`^(\d+)\s*:\s*(required|optional)?\s*(.+?)\s+([A-Za-z_][A-Za-z0-9_]*)(\s*\(.*\))?$`)
	enumRe  = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_]*)\s*=\s*(-?\d+)`)
)

// readIdent 从 off 起读一个标识符（跳过空白）；返回标识符与其后偏移。

func readIdent(src string, off int) (string, int) {
	for off < len(src) && (src[off] == ' ' || src[off] == '\t' || src[off] == '\n' || src[off] == '\r') {
		off++
	}
	m := identRe.FindString(src[off:])
	if m == "" {
		// 跳过一个非标识符字符，保证前进。
		if off < len(src) {
			return "", off + 1
		}
		return "", off
	}
	return m, off + len(m)
}

// readNamedBlock 读 `Name { ... }`（空白分隔；块配平尊重字符串）。

func readNamedBlock(src string, off int) (name, body string, next int, err error) {
	name, off = readIdent(src, off)
	if name == "" {
		return "", "", off, fmt.Errorf("缺声明名")
	}
	for off < len(src) && src[off] != '{' {
		off++
	}
	if off >= len(src) {
		return "", "", off, fmt.Errorf("%s 缺块体", name)
	}
	end := matchBrace(src, off)
	if end < 0 {
		return "", "", off, fmt.Errorf("%s 块不配平", name)
	}
	return name, src[off+1 : end], end + 1, nil
}

// matchBrace 从 '{' 处配平到对应 '}'；返回 '}' 下标（-1 = 不配平）。
// 字符串内括号不计数（注解串含 () 但不含 {}；防御性仍跳过字符串）。

func matchBrace(src string, open int) int {
	depth, inStr := 0, false
	for i := open; i < len(src); i++ {
		c := src[i]
		if inStr {
			if c == '\\' {
				i++
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// matchParen 与 matchBrace 同理，配平小括号；返回 ')' 下标。

func matchParen(src string, open int) int {
	depth, inStr := 0, false
	for i := open; i < len(src); i++ {
		c := src[i]
		if inStr {
			if c == '\\' {
				i++
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

// parseEnumBody 解析 enum 块（NAME = n 逗号分隔）。

func splitTop(s string, seps ...byte) []string {
	isSep := func(c byte) bool {
		for _, x := range seps {
			if c == x {
				return true
			}
		}
		return false
	}
	var out []string
	depth, inStr := 0, false
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			if c == '\\' {
				i++
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '<', '(', '{':
			depth++
		case '>', ')', '}':
			depth--
		default:
			if depth == 0 && isSep(c) {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, s[start:])
	return out
}

// parseService 解析 service 块：`RetType Name(params) (api.x="path")`。
