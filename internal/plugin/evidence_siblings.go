// evidence_siblings.go —— Finding 证据裸文件名补全（同 finding 兄弟路径优先）。

package plugin

import "strings"

// resolveBareEvidenceRefs 原地补全 refs 里的裸文件名（无 '/'）。
//  1. 同 finding 内已有完整路径时，按 basename 唯一匹配补全——真实样本
//     "svc/internal/api/server.go:270；server.go:246"：server.go 全局同名多文件
//     会 ambiguous，但同一 evidence 已明确目录/完整路径；
//  2. 否则回退变更集/触达集唯一 basename 索引；同名多文件不猜，保持原样。
func resolveBareEvidenceRefs(refs []EvidenceRef, changed, touched []string) {
	siblingBases := map[string]string{}
	siblingAmbig := map[string]bool{}
	for _, ref := range refs {
		if !strings.Contains(ref.File, "/") {
			continue
		}
		base := ref.File[strings.LastIndexByte(ref.File, '/')+1:]
		if prev, ok := siblingBases[base]; ok && prev != ref.File {
			siblingAmbig[base] = true
			continue
		}
		siblingBases[base] = ref.File
	}
	baseIdx, ambiguous := indexEvidenceBases(changed, touched)
	for i := range refs {
		if strings.Contains(refs[i].File, "/") {
			continue
		}
		if !siblingAmbig[refs[i].File] {
			if full, ok := siblingBases[refs[i].File]; ok {
				refs[i].File = full
				continue
			}
		}
		if !ambiguous[refs[i].File] {
			if full, ok := baseIdx[refs[i].File]; ok {
				refs[i].File = full // 原地补全：核验、badRefs、返回面同一路径
			}
		}
	}
}
