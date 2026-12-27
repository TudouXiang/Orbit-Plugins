package orbit

import (
	"encoding/json"
	"fmt"
)

func init() {
	registerPlugin(appPlugin{
		local: &toolSpec{
			rank:   5,
			binary: "syncthing",
			port:   8384,
			hint:   "独立同步实例，默认不共享目录。请配对设备并设置同步地址。",
			args: func(dir, address string, port int) []string {
				return []string{"serve", "--home=" + dir, "--gui-address=" + address, "--no-browser", "--no-restart", "--no-upgrade"}
			},
			seed: func(port, dashboard int) (string, string) { // Start with a private identity, no shared folders and no discovery.
				// Syncthing fills the missing API key and migrates the XML on save.
				return "config.xml", fmt.Sprintf(`<configuration version="37">
    <gui enabled="true"><address>127.0.0.1:%d</address></gui>
    <options>
        <listenAddress>tcp://127.0.0.1:0</listenAddress>
        <globalAnnounceEnabled>false</globalAnnounceEnabled>
        <localAnnounceEnabled>false</localAnnounceEnabled>
        <relaysEnabled>false</relaysEnabled>
        <natEnabled>false</natEnabled>
        <startBrowser>false</startBrowser>
        <urAccepted>-1</urAccepted>
        <crashReportingEnabled>false</crashReportingEnabled>
    </options>
</configuration>
`, port)
			}},
		appType:     appType{"syncthing", "Syncthing", "数据", 8384, "refresh", "在这里查看同步引擎运行时间和内存使用。", "https://docs.syncthing.net/rest/system-status-get", "/rest/system/status", "key", "", ""},
		order:       90,
		recommended: true,
		summarize: func(r *appReport, data []byte) {
			var d struct {
				Uptime *int64
				Alloc  int64
			}
			if json.Unmarshal(data, &d) != nil || d.Uptime == nil {
				return
			}
			r.ok("已运行 %d 分钟", *d.Uptime/60)
			r.info("已分配内存", fmt.Sprintf("%.1f MiB", float64(d.Alloc)/(1<<20)))
		},
	})
}
