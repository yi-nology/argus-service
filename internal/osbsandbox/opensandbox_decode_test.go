package osbsandbox

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

// TestOSBDecodeJSONRejectsOversized 应答超过 osbMaxResponseBytes 必须明确报错，
// 不得把截断的半截 JSON 当完整应答解析。
func TestOSBDecodeJSONRejectsOversized(t *testing.T) {
	body := `{"id":"` + strings.Repeat("x", osbMaxResponseBytes) + `"}`
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(body))}
	var out osbSandboxRef
	err := osbDecodeJSON(resp, &out)
	if err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("err = %v, want 超限报错", err)
	}
}

func TestOSBDecodeJSONNormal(t *testing.T) {
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(`{"id":"sb-1"}`))}
	var out osbSandboxRef
	if err := osbDecodeJSON(resp, &out); err != nil || out.ID != "sb-1" {
		t.Fatalf("out=%+v err=%v", out, err)
	}
}
