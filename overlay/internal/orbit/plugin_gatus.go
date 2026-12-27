package orbit

import (
	"encoding/json"
	"fmt"
	"path/filepath"
)

func init() {
	registerPlugin(appPlugin{
		local: &toolSpec{
			rank:   2,
			binary: "gatus",
			port:   18080,
			hint:   "初始监测 Orbit 的本机端口，可在 config/config.yaml 添加目标。",
			seed: func(port, dashboard int) (string, string) {
				return filepath.Join("config", "config.yaml"), fmt.Sprintf(`web:
  address: "127.0.0.1"
  port: %d
endpoints:
  - name: Orbit
    url: "tcp://127.0.0.1:%d"
    interval: 60s
    conditions:
      - "[CONNECTED] == true"
`, port, dashboard)
			},
			env: func(env []string, dir, address, helper string) []string {
				env = append(env, "GATUS_CONFIG_PATH="+filepath.Join(dir, "config", "config.yaml"))
				return env
			},
			dirs: []string{"config"},
		},
		appType:     appType{"gatus", "Gatus", "监测", 8080, "monitor", "汇总各项服务最近一次检查的结果。", "https://github.com/TwiN/gatus", "/api/v1/endpoints/statuses", "bearer", "", ""},
		order:       10,
		recommended: true,
		summarize: func(r *appReport, data []byte) {
			var list []struct{ Results []struct{ Success *bool } }
			if json.Unmarshal(data, &list) != nil || list == nil {
				return
			}
			n, known := 0, 0
			for _, v := range list {
				if l := len(v.Results); l > 0 && v.Results[l-1].Success != nil {
					known++
					if *v.Results[l-1].Success {
						n++
					}
				}
			}
			r.ok("%d / %d 项通过", n, known)
			if n < known {
				r.State = "warn"
				r.info("异常", known-n)
			}
			if known == 0 {
				r.Detail = "尚无检查结果"
			}
			if known < len(list) {
				r.info("待检查", len(list)-known)
			}
		},
	})
}
