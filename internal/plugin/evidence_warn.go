package plugin

import (
	"strconv"
	"strings"
)

func formatEvidenceWarnNote(badRefs []EvidenceRef, reasons []string) string {
	var b strings.Builder
	b.WriteString(" " + evidenceWarnMark + "（")
	for i, r := range badRefs {
		if i > 0 {
			b.WriteString("、")
		}
		b.WriteString(r.File + ":" + strconv.Itoa(r.Line))
		if r.EndLine > r.Line {
			b.WriteString("-" + strconv.Itoa(r.EndLine))
		}
	}
	if len(reasons) > 0 {
		b.WriteString(" " + strings.Join(dedupeStrings(reasons), "；"))
	}
	b.WriteString("）")
	return b.String()
}
