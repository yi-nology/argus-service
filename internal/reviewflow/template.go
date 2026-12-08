package reviewflow

// templates 内置模板（静态示例；Bot slug 为占位，导入/应用时按当前部署校验）。
var templates = []Template{
	{
		Slug:        "parallel-review",
		Name:        "并行审查（两专家）",
		Description: "两个 Bot 同层并行，各自审查后统一合并；适合并发+安全等互补专家。",
		Config: Config{
			SchemaVersion: SchemaV1,
			Slug:          "parallel-review",
			Name:          "并行审查",
			Steps: []Step{
				{ID: "concurrency", Bot: "go-expert", Mode: ModeReview},
				{ID: "security", Bot: "security-reviewer", Mode: ModeReview},
			},
		},
	},
	{
		Slug:        "serial-review",
		Name:        "串行审查（基础→补充）",
		Description: "后一步在基础审查之后执行，可读取前一步产出做补充审查。",
		Config: Config{
			SchemaVersion: SchemaV1,
			Slug:          "serial-review",
			Name:          "串行审查",
			Steps: []Step{
				{ID: "base", Bot: "go-expert", Mode: ModeReview},
				{ID: "deep", Bot: "go-expert", Mode: ModeReview, Needs: []string{"base"}},
			},
		},
	},
	{
		Slug:        "cross-review",
		Name:        "交叉复核（基础→复核）",
		Description: "复核 Bot 读取基础步骤 findings，判断真伪/严重度；不改变 R5 真值表。",
		Config: Config{
			SchemaVersion: SchemaV1,
			Slug:          "cross-review",
			Name:          "交叉复核",
			Steps: []Step{
				{ID: "base", Bot: "go-expert", Mode: ModeReview},
				{ID: "verify", Bot: "cross-reviewer", Mode: ModeCrossReview,
					Needs: []string{"base"}, InputFrom: []string{"base"}},
			},
		},
	},
}

// Templates 返回内置模板副本（防调用方修改全局）。
func Templates() []Template {
	out := make([]Template, len(templates))
	for i := range templates {
		out[i] = templates[i]
		out[i].Config.Steps = append([]Step(nil), templates[i].Config.Steps...)
	}
	return out
}
