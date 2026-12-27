package orbit

import (
	"encoding/json"
	"fmt"
)

func init() {
	registerPlugin(appPlugin{
		local: &toolSpec{
			rank:   6,
			binary: "beszel",
			port:   8090,
			hint:   "启动独立 Hub。请先在本机创建管理员，再配对受监控设备的 Agent。",
			args:   func(dir, address string, port int) []string { return []string{"serve", "--http", address} }},
		appType:     appType{"beszel", "Beszel", "监测", 8090, "cpu", "汇总主机在线情况。需要 Beszel 用户令牌。", "https://www.beszel.dev/guide/rest-api", "/api/collections/systems/records?perPage=200&fields=status", "raw", "", ""},
		order:       100,
		recommended: true,
		summarize: func(r *appReport, data []byte) {
			var d struct {
				TotalItems *int
				Items      []struct{ Status string }
			}
			if json.Unmarshal(data, &d) != nil || d.TotalItems == nil || *d.TotalItems < 0 {
				return
			}
			r.ok("已登记 %d 台设备", *d.TotalItems)
			up := 0
			for _, x := range d.Items {
				if x.Status == "up" {
					up++
				}
			}
			r.info("本页在线", fmt.Sprintf("%d / %d", up, len(d.Items)))
		},
	})
}
