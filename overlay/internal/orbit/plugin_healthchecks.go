package orbit

import "encoding/json"

func init() {
	registerPlugin(appPlugin{
		local: &toolSpec{
			rank:   10,
			binary: "",
			port:   8000,
			hint:   "使用独立的 Healthchecks 服务和 API 密钥，心跳在自动化中配置。",
		},
		appType:     appType{"healthchecks", "Healthchecks", "监测", 8000, "check", "读取定时任务心跳。建议将监测端独立部署，使用只读 API 密钥。", "https://healthchecks.io/docs/api/", "/api/v3/checks/", "key", "", ""},
		order:       60,
		recommended: true,
		summarize: func(r *appReport, data []byte) {
			var set struct{ Checks []struct{ Status string } }
			if json.Unmarshal(data, &set) != nil || set.Checks == nil {
				return
			}
			down := 0
			for _, c := range set.Checks {
				if c.Status == "down" || c.Status == "grace" {
					down++
				}
			}
			r.ok("%d 个任务 · %d 个需关注", len(set.Checks), down)
			if down > 0 {
				r.State = "warn"
			}
		},
	})
}
