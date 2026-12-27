package orbit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

func init() {
	registerPlugin(appPlugin{
		appType:  appType{"upsnap", "UpSnap", "设备", 8090, "power", "读取已配置的设备数量，按设备记录 ID 唤醒。", "https://github.com/seriousm4x/UpSnap/wiki/Rest-API", "/api/collections/devices/records?perPage=1", "raw", "设备记录 ID", "唤醒设备"},
		order:    50,
		validate: validActionID,
		build: func(param, text string) (pluginRequest, error) {
			return pluginRequest{path: "/api/upsnap/wake/" + url.PathEscape(param)}, nil
		},
		summarize: func(r *appReport, data []byte) {
			var d struct {
				TotalItems *int
				Items      []struct{ Status string }
			}
			if json.Unmarshal(data, &d) != nil || d.TotalItems == nil || *d.TotalItems < 0 {
				return
			}
			r.ok("已登记 %d 台设备", *d.TotalItems)
		},
	})
	registerPlugin(appPlugin{
		appType: appType{"smokeping", "SmokePing", "网络", 80, "globe", "检查图表入口，打开链路延迟和丢包记录。", "https://oss.oetiker.ch/smokeping/", "", "", "", ""},
		order:   70,
	})
	registerPlugin(appPlugin{
		appType: appType{"dozzle", "Dozzle", "监测", 8080, "list", "检测日志服务，打开容器实时输出。", "https://dozzle.dev/guide/healthcheck", "/healthcheck", "", "", ""},
		order:   80,
		summarize: func(r *appReport, data []byte) {
			if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("<")) {
				r.ok("存活检查通过")
			}
		},
	})
	registerPlugin(appPlugin{
		appType: appType{"ittools", "IT-Tools", "开发", 80, "code", "打开常用开发工具。可把具体工具的路径设为默认入口。", "https://github.com/CorentinTh/it-tools", "", "", "", ""},
		order:   120,
	})
	registerPlugin(appPlugin{
		appType: appType{"dockge", "Dockge", "开发", 5001, "cube", "检查控制台入口，打开 Compose 项目。", "https://github.com/louislam/dockge", "", "", "", ""},
		order:   130,
	})
	registerPlugin(appPlugin{
		appType: appType{"speedtest", "Speedtest Tracker", "网络", 80, "bolt", "读取最近一次测速和延迟。令牌需有 results:read 权限。", "https://docs.speedtest-tracker.dev/api/responses/results", "/api/v1/results?per.page=1&sort=-created_at", "bearer", "", ""},
		order:   140,
		summarize: func(r *appReport, data []byte) {
			var d struct {
				Data []struct {
					Ping *float64
					Down float64 `json:"download_bits"`
					Up   float64 `json:"upload_bits"`
					When string  `json:"created_at"`
				}
			}
			if json.Unmarshal(data, &d) != nil || d.Data == nil {
				return
			}
			if len(d.Data) == 0 {
				r.ok("暂无测速记录")
				return
			}
			sample := d.Data[0]
			if sample.Ping == nil {
				r.Detail = "最近一次测速没有延迟数据"
				return
			}
			r.ok("延迟 %.1f ms", *sample.Ping)
			if sample.Down > 0 || sample.Up > 0 {
				r.info("下载", fmt.Sprintf("%.1f Mbps", sample.Down/1e6))
				r.info("上传", fmt.Sprintf("%.1f Mbps", sample.Up/1e6))
			}
			if stamp, err := time.Parse(time.RFC3339, sample.When); err == nil {
				r.info("测量时间", stamp.Local().Format("01-02 15:04"))
			}
		},
	})
	registerPlugin(appPlugin{
		appType:   appType{"diun", "Diun", "通知", 80, "cube", "通过 Diun 配置的 ntfy 主题读取最近一天的镜像更新。填写 ntfy 服务地址。", "https://crazymax.dev/diun/notif/ntfy/", "/{topic}/json?poll=1&since=24h", "bearer", "ntfy 主题名", ""},
		order:     150,
		sensitive: true,
		validate:  validTopic,
		summarize: func(r *appReport, data []byte) {
			count := 0
			for _, line := range bytes.Split(data, []byte("\n")) {
				if len(bytes.TrimSpace(line)) == 0 {
					continue
				}
				var o struct{ Event string }
				if json.Unmarshal(line, &o) != nil || o.Event == "" {
					return
				}
				if o.Event == "message" {
					count++
				}
			}
			r.ok("近 24 小时 %d 条主题消息", count)
		},
	})
	registerPlugin(appPlugin{
		appType: appType{"victorialogs", "VictoriaLogs", "监测", 9428, "database", "统计最近 15 分钟日志中的 error 记录，可为故障补充上下文。", "https://docs.victoriametrics.com/victorialogs/querying/", "/select/logsql/query?query=error%20%7C%20stats%20count%28%29%20as%20total&start=15m", "bearer", "", ""},
		order:   160,
		summarize: func(r *appReport, data []byte) {
			var d struct{ Total json.Number }
			if json.Unmarshal(data, &d) != nil {
				return
			}
			n, e := d.Total.Int64()
			if e != nil {
				return
			}
			r.ok("近 15 分钟 %d 条 error 日志", n)
		},
	})
	registerPlugin(appPlugin{
		appType: appType{"adguard", "AdGuard Home", "网络", 3000, "lock", "查看 DNS 防护状态与运行版本。请填写实际管理地址。", "https://github.com/AdguardTeam/AdGuardHome", "/control/status", "basic", "", ""},
		order:   170,
		summarize: func(r *appReport, data []byte) {
			var d struct {
				Protection *bool `json:"protection_enabled"`
				Version    string
			}
			if json.Unmarshal(data, &d) != nil || d.Protection == nil {
				return
			}
			if *d.Protection {
				r.ok("DNS 防护已开启")
			} else {
				r.ok("DNS 防护已暂停")
				r.State = "warn"
			}
			if len(d.Version) < 48 {
				r.info("版本", d.Version)
			}
		},
	})
	registerPlugin(appPlugin{
		appType: appType{"pairdrop", "PairDrop", "数据", 3000, "link", "打开浏览器间的临时文件与文字传输。", "https://github.com/schlagmichdoch/PairDrop", "", "", "", ""},
		order:   180,
	})
	registerPlugin(appPlugin{
		appType: appType{"librespeed", "LibreSpeed", "网络", 80, "globe", "打开局域网测速页，手动开始测试以免挤占带宽。", "https://github.com/librespeed/speedtest", "", "", "", ""},
		order:   190,
	})
	registerPlugin(appPlugin{
		inputs:  pluginInputs{HTTPS: true},
		appType: appType{"sunshine", "Sunshine", "设备", 47990, "monitor", "打开主机的串流设置。自签证书需要先在本机建立信任。", "https://docs.lizardbyte.dev/projects/sunshine/latest/", "", "", "", ""},
		order:   200,
	})
	registerPlugin(appPlugin{
		appType: appType{"changedetection", "changedetection.io", "通知", 5000, "discover", "读取监控页面数量和暂停、出错情况。", "https://github.com/dgtlmoon/changedetection.io", "/api/v1/watch", "key", "", ""},
		order:   210,
		summarize: func(r *appReport, data []byte) {
			var items map[string]struct {
				Paused bool
				Error  string `json:"last_error"`
			}
			if json.Unmarshal(data, &items) != nil || items == nil {
				return
			}
			bad, paused := 0, 0
			for _, d := range items {
				if d.Paused {
					paused++
				} else if d.Error != "" {
					bad++
				}
			}
			r.ok("监控 %d 个页面", len(items))
			r.info("暂停", paused)
			r.info("最近出错", bad)
			if bad > 0 {
				r.State = "warn"
			}
		},
	})
	registerPlugin(appPlugin{
		appType: appType{"forgejo", "Forgejo", "开发", 3000, "code", "查看 Git 服务器版本，进入私人代码仓库。", "https://forgejo.org/docs/latest/user/api/versions/", "/api/forgejo/v1/version", "", "", ""},
		order:   220,
		summarize: func(r *appReport, data []byte) {
			var d struct{ Version string }
			if json.Unmarshal(data, &d) != nil || d.Version == "" || len(d.Version) > 72 {
				return
			}
			r.ok("版本 %s", d.Version)
		},
	})
	registerPlugin(appPlugin{
		inputs:  pluginInputs{Body: "text", Example: "/orbit/event"},
		appType: appType{"nodered", "Node-RED", "自动化", 1880, "orbit", "通过现成的 HTTP In 路径触发流程。只发送用户填写的消息。", "https://nodered.org/docs/", "", "bearer", "POST 路径", "触发流程"},
		order:   230,
		validate: func(p string) bool {
			return validPath(p) && p != "" && !strings.ContainsAny(p, "?#%") && !strings.Contains(p, "..")
		},
		build: func(param, text string) (pluginRequest, error) {
			return pluginRequest{param, map[string]string{"source": "Orbit", "message": text}}, nil
		},
	})
	registerPlugin(appPlugin{
		inputs:  pluginInputs{Body: "url"},
		appType: appType{"readeck", "Readeck", "数据", 8000, "folder", "检查阅读库并保存指定网址。请使用单独的应用令牌。", "https://readeck.org/", "/api/bookmarks?limit=1", "bearer", "", "收藏网页"},
		order:   240,
		build: func(param, text string) (pluginRequest, error) {
			u, err := url.Parse(strings.TrimSpace(text))
			if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
				return pluginRequest{}, errors.New("请提供有效的网页地址")
			}
			return pluginRequest{"/api/bookmarks", map[string]string{"url": u.String()}}, nil
		},
		summarize: func(r *appReport, data []byte) {
			var items []json.RawMessage
			if json.Unmarshal(data, &items) != nil || items == nil {
				return
			}
			r.ok("可以读取书签")
		},
	})
	registerPlugin(appPlugin{
		appType: appType{"vaultwarden", "Vaultwarden", "数据", 80, "lock", "仅检查服务存活状态，不读取密码库。", "https://github.com/dani-garcia/vaultwarden", "/alive", "", "", ""},
		order:   250,
		summarize: func(r *appReport, data []byte) {
			if !bytes.HasPrefix(bytes.TrimSpace(data), []byte("<")) {
				r.ok("存活检查通过")
			}
		},
	})
	registerPlugin(appPlugin{
		appType: appType{"web", "自定义网页", "其他", 8080, "globe", "给其他已部署的 Web 服务添加快捷入口和 HTTP 检查。", "", "", "", "", ""},
		order:   270,
	})
}
