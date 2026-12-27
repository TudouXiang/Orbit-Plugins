package orbit

import (
	"fmt"
)

func init() {
	registerPlugin(appPlugin{
		local: &toolSpec{
			rank:   3,
			binary: "OliveTin",
			port:   1337,
			hint:   "独立空白动作库。请在 config.yaml 添加可信动作，再绑定动作 ID。",
			args:   func(dir, address string, port int) []string { return []string{"--configdir", dir} },
			seed: func(port, dashboard int) (string, string) {
				return "config.yaml", fmt.Sprintf(`listenAddressSingleHTTPFrontend: "127.0.0.1:%d"
listenAddressRestActions: "127.0.0.1:1338"
listenAddressWebUI: "127.0.0.1:1340"
listenAddressPrometheus: "127.0.0.1:1341"
actions: []
`, port)
			},
			reserved: []int{1338, 1340, 1341},
		},
		appType:     appType{"olivetin", "OliveTin", "自动化", 1337, "play", "从 Orbit 触发一个已配置的无参数动作。请填写绑定 ID。", "https://docs.olivetin.app/api/start_action.html", "", "bearer", "绑定 ID", "执行动作"},
		order:       30,
		recommended: true,
		jsonReply:   true,
		validate:    validActionID,
		build: func(param, text string) (pluginRequest, error) {
			return pluginRequest{"/olivetin.api.v1.OliveTinApiService/StartAction", map[string]string{"bindingId": param}}, nil
		},
	})
}
