package orbit

import "encoding/json"

func init() {
	registerPlugin(appPlugin{
		local: &toolSpec{
			rank:   8,
			binary: "ollama",
			port:   11434,
			hint:   "本机 Ollama 的兼容接口。需要已安装的模型，不自动下载模型。",
			args:   func(dir, address string, port int) []string { return []string{"serve"} },
			env: func(env []string, dir, address, helper string) []string {
				env = append(env, "OLLAMA_HOST="+address)
				return env
			},
			basePath:  "/v1",
			page:      "/v1/models",
			nestedBin: true,
		},
		appType:     appType{"ai", "AI 分析接口", "自动化", 11434, "orbit", "为诊断提供兼容 Chat Completions 的模型。填 API 基础地址（含 /v1），每次发送前可预览。", "https://platform.openai.com/docs/api-reference/chat/create", "/models", "bearer", "模型名称", ""},
		order:       260,
		recommended: true,
		sensitive:   true,
		validate:    func(p string) bool { return p != "" },
		summarize: func(r *appReport, data []byte) {
			var d struct{ Data []json.RawMessage }
			if json.Unmarshal(data, &d) != nil || d.Data == nil {
				return
			}
			r.ok("已读取 %d 个模型", len(d.Data))
		},
	})
}
