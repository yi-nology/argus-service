package archanalysis

// parse.go —— receipt / findings.json 的结构解析、规则过滤、增量匹配与确定性排序。

import (
	"path/filepath"
	"sort"
	"strings"
)

type diag struct {
	Code           string         `json:"code"`
	Severity       string         `json:"severity"`
	Message        string         `json:"message"`
	Subject        map[string]any `json:"subject"`
	EvidenceDigest struct {
		Files []string `json:"files"`
	} `json:"evidenceDigest"`
	Evidence struct {
		Files []string `json:"files"`
	} `json:"evidence"`
}

type receipt struct {
	Status  string `json:"status"`
	Verdict string `json:"verdict"`
	Files   int    `json:"files"`
	Counts  struct {
		Error   int `json:"error"`
		Warning int `json:"warning"`
		Info    int `json:"info"`
	} `json:"counts"`
	RuleCounts []struct {
		Code     string `json:"code"`
		Severity string `json:"severity"`
		Count    int    `json:"count"`
	} `json:"ruleCounts"`
}

func normalizeSet(paths []string) map[string]bool {
	if len(paths) == 0 {
		return nil
	}
	set := make(map[string]bool, len(paths))
	for _, p := range paths {
		p = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(p)), "./")
		if p != "" {
			set[p] = true
		}
	}
	if len(set) == 0 {
		return nil
	}
	return set
}

func normalizeFinding(d diag, changed map[string]bool) (Finding, bool) {
	sev := strings.ToLower(strings.TrimSpace(d.Severity))
	if sev != "error" && sev != "warning" {
		return Finding{}, false
	}
	code := strings.TrimSpace(d.Code)
	if !relevantCode(code) {
		return Finding{}, false
	}
	files := extractFiles(d)
	if len(changed) > 0 {
		matched := false
		for _, f := range files {
			if changed[strings.TrimPrefix(filepath.ToSlash(f), "./")] {
				matched = true
				break
			}
		}
		if !matched {
			for p := range changed {
				if strings.Contains(d.Message, p) {
					matched = true
					break
				}
			}
		}
		if !matched {
			return Finding{}, false
		}
	}
	line := 0
	if d.Subject != nil {
		switch v := d.Subject["line"].(type) {
		case float64:
			line = int(v)
		case int:
			line = v
		}
	}
	primary := ""
	if len(files) > 0 {
		primary = files[0]
	}
	msg := strings.ReplaceAll(d.Message, "\r", " ")
	msg = strings.ReplaceAll(msg, "\n", " ")
	return Finding{
		Code: code, Severity: sev, File: primary, Line: line,
		Files: files, Message: strings.TrimSpace(msg),
	}, true
}

func extractFiles(d diag) []string {
	var files []string
	seen := map[string]bool{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			return
		}
		seen[p] = true
		files = append(files, p)
	}
	var walk func(v any, key string)
	walk = func(v any, key string) {
		switch x := v.(type) {
		case map[string]any:
			for k, vv := range x {
				walk(vv, k)
			}
		case []any:
			for _, vv := range x {
				walk(vv, key)
			}
		case string:
			switch key {
			case "file", "files", "path", "paths":
				add(x)
			}
		}
	}
	walk(d.Subject, "")
	for _, p := range d.EvidenceDigest.Files {
		add(p)
	}
	for _, p := range d.Evidence.Files {
		add(p)
	}
	sort.Strings(files)
	return files
}

func relevantCode(code string) bool {
	switch code {
	case "coupling/import-cycle", "coupling/cycle", "coupling/concentration":
		return true
	}
	return strings.HasPrefix(code, "architecture/") || strings.HasPrefix(code, "complexity/")
}

func codeRank(code string) int {
	switch code {
	case "coupling/import-cycle":
		return 0
	case "coupling/cycle":
		return 1
	case "architecture/violation", "architecture/layer":
		return 2
	case "coupling/concentration":
		return 3
	}
	if strings.HasPrefix(code, "architecture/") {
		return 2
	}
	if strings.HasPrefix(code, "complexity/") {
		return 4
	}
	return 9
}

func sortFindings(fs []Finding) {
	sort.SliceStable(fs, func(i, j int) bool {
		a, b := fs[i], fs[j]
		sa, sb := 1, 1
		if a.Severity == "error" {
			sa = 0
		}
		if b.Severity == "error" {
			sb = 0
		}
		if sa != sb {
			return sa < sb
		}
		if ra, rb := codeRank(a.Code), codeRank(b.Code); ra != rb {
			return ra < rb
		}
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Message < b.Message
	})
}
