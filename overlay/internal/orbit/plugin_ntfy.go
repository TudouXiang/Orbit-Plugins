package orbit

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
)

func init() {
	registerPlugin(appPlugin{
		inputs: pluginInputs{AllowBasic: true, Body: "text"},
		local: &toolSpec{
			rank:   1,
			binary: "ntfy",
			port:   18081,
			hint:   "独立本机通知服务。手机订阅需另设安全入口和主题权限。",
			args: func(dir, address string, port int) []string {
				return []string{"serve", "--config", filepath.Join(dir, "server.yml"), "--listen-http", address}
			},
			seed: func(port, dashboard int) (string, string) {
				return "server.yml", fmt.Sprintf("listen-http: \"127.0.0.1:%d\"\n", port)
			},
			accountKind: "topics",
			accounts:    (accountCLI).ntfyAccounts,
		},
		appType:     appType{"ntfy", "ntfy", "通知", 80, "bolt", "向指定主题推送消息，也可接收 Orbit 的故障与恢复提醒。", "https://docs.ntfy.sh/publish/", "/v1/health", "bearer", "主题名", "发送消息"},
		order:       20,
		recommended: true,
		validate:    validTopic,
		build: func(param, text string) (pluginRequest, error) {
			if strings.TrimSpace(text) == "" {
				return pluginRequest{}, errors.New("请填写消息内容")
			}
			return pluginRequest{"/", map[string]string{"topic": param, "title": "Orbit", "message": text}}, nil
		},
		summarize: func(r *appReport, data []byte) {
			var d struct{ Healthy *bool }
			if json.Unmarshal(data, &d) != nil || d.Healthy == nil {
				return
			}
			if *d.Healthy {
				r.ok("推送服务正常")
			} else {
				r.Detail = "推送服务自检异常"
			}
		},
	})
}
