package orbit

// Mihomo is a native panel, so it does not accept generic HTTP connections.
func init() {
	registerPlugin(appPlugin{
		local: &toolSpec{
			rank:   9,
			binary: "",
			port:   9090,
			hint:   "连接 Clash Verge 本机管道或本机控制端口，直接管理已运行的核心。",
		},
		appType: appType{"mihomo", "Mihomo", "网络", 9090, "globe", "管理代理模式与节点，查看实时流量、活跃连接、规则和订阅，调整核心运行参数。", "https://wiki.metacubex.one/api/", "", "", "", ""},
		order:   15, native: true, recommended: true,
	})
}
