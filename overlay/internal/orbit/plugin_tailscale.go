package orbit

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

func init() {
	registerPlugin(appPlugin{
		appType: appType{ID: "tailnet", Name: "Tailscale", Group: "网络", Port: 41641, Mark: "tailscale", Help: "查看本机连接与网络设备，切换出口节点、局域网访问、DNS 和子网路由。", Docs: "https://tailscale.com/kb/1103/exit-nodes"},
		order:   14, native: true, recommended: true,
	})
}

type tailControlModule struct {
	mu      sync.Mutex
	run     tailRunner
	cached  tailControlView
	expires time.Time
}

type tailControlHost struct {
	Name   string `json:"name"`
	DNS    string `json:"dns"`
	IP     string `json:"ip"`
	IPv6   string `json:"ipv6"`
	OS     string `json:"os"`
	Online bool   `json:"online"`
}

type tailControlPeer struct {
	tailControlHost
	Relation       string `json:"relation"`
	ExitNodeOption bool   `json:"exitNodeOption"`
	Active         bool   `json:"active"`
	Connection     string `json:"connection"`
	PathKind       string `json:"pathKind"`
	Relay          string `json:"relay"`
	RxBytes        int64  `json:"rxBytes"`
	TxBytes        int64  `json:"txBytes"`
}

type tailControlView struct {
	tailControlHost
	State         string            `json:"state"`
	Version       string            `json:"version"`
	Remote        bool              `json:"remote"`
	PrefsKnown    bool              `json:"prefsKnown"`
	ExitNode      string            `json:"exitNode"`
	ExitUnknown   bool              `json:"exitUnknown"`
	ExitOffline   bool              `json:"exitOffline,omitempty"`
	AllowLAN      bool              `json:"allowLAN"`
	AcceptDNS     bool              `json:"acceptDNS"`
	AcceptRoutes  bool              `json:"acceptRoutes"`
	ShieldsUp     bool              `json:"shieldsUp"`
	AdvertiseExit bool              `json:"advertiseExit"`
	Peers         []tailControlPeer `json:"peers"`
	Warning       string            `json:"warning"`
	CanConnect    bool              `json:"canConnect"`
}

// Never return raw status or prefs. They contain account identifiers, auth
// URLs, device keys and public endpoint addresses unrelated to the controls.
type tailNodeInfo struct {
	ID, HostName, DNSName, OS, CurAddr, Relay, PeerRelay string
	TailscaleIPs                                         []string
	Online, Active, ExitNode, ExitNodeOption             bool
	ShareeNode, Expired                                  bool
	UserID                                               uint64
	Tags                                                 []string
	RxBytes, TxBytes                                     int64
}

func (n tailNodeInfo) host() tailControlHost {
	h := tailControlHost{Name: n.HostName, DNS: strings.TrimSuffix(n.DNSName, "."), OS: n.OS, Online: n.Online}
	for _, item := range n.TailscaleIPs {
		ip, err := netip.ParseAddr(item)
		if err != nil || ip.Zone() != "" {
			continue
		}
		if ip.Is4() && h.IP == "" {
			h.IP = ip.String()
		}
		if ip.Is6() && h.IPv6 == "" {
			h.IPv6 = ip.String()
		}
	}
	if h.IP == "" {
		h.IP = h.IPv6
	}
	if h.Name == "" {
		h.Name, _, _ = strings.Cut(h.DNS, ".")
	}
	return h
}

type tailControlPrefs struct {
	ExitNodeID, ExitNodeIP                               string
	ExitNodeAllowLANAccess, CorpDNS, RouteAll, ShieldsUp *bool
	LoggedOut                                            bool
	AdvertiseRoutes                                      []string
}

func readTailControl(run tailRunner) (tailControlView, error) {
	// Both subprocesses use tailCommand's deadline. Parse prefs in place and
	// discard the raw buffer instead of retaining it in the response cache.
	prefs := make(chan tailControlPrefs, 1)
	go func() {
		var p tailControlPrefs
		raw, err := run("debug", "prefs")
		if err != nil || json.Unmarshal(raw, &p) != nil {
			p = tailControlPrefs{}
		}
		prefs <- p
	}()
	raw, err := run("status", "--json")
	p := <-prefs
	if err != nil {
		return tailControlView{}, errors.New("无法读取 Tailscale 状态，请确认已安装 Tailscale、服务正在运行且当前用户有权限")
	}
	var st struct {
		BackendState, Version string
		HaveNodeKey           bool
		Self                  tailNodeInfo
		TailscaleIPs          []string
		UserID                uint64
		Peer                  map[string]tailNodeInfo
		ExitNodeStatus        *struct {
			ID           string
			Online       bool
			TailscaleIPs []string
		}
		User map[string]struct{ LoginName string }
	}
	if json.Unmarshal(raw, &st) != nil || st.BackendState == "" {
		return tailControlView{}, errors.New("无法解析 Tailscale 状态，请检查客户端版本")
	}
	if len(st.Self.TailscaleIPs) == 0 {
		st.Self.TailscaleIPs = st.TailscaleIPs
	}
	if st.Self.UserID == 0 {
		st.Self.UserID = st.UserID
	}
	if len(st.Self.Tags) == 0 && st.Self.UserID != 0 {
		if _, ok := st.User[strconv.FormatUint(st.Self.UserID, 10)]; !ok {
			st.Self.UserID = 0 // owner identity was not confirmed by this snapshot
		}
	}
	v := tailControlView{tailControlHost: st.Self.host(), State: st.BackendState, Version: st.Version, Peers: make([]tailControlPeer, 0, len(st.Peer))}
	v.Online = v.State == "Running" && st.Self.Online
	v.CanConnect = v.State == "Stopped" && st.HaveNodeKey && !p.LoggedOut
	v.PrefsKnown = p.ExitNodeAllowLANAccess != nil && p.CorpDNS != nil && p.RouteAll != nil && p.ShieldsUp != nil
	if v.PrefsKnown {
		v.AllowLAN = *p.ExitNodeAllowLANAccess
		v.AcceptDNS = *p.CorpDNS
		v.AcceptRoutes = *p.RouteAll
		v.ShieldsUp = *p.ShieldsUp
		v.AdvertiseExit = slices.Contains(p.AdvertiseRoutes, "0.0.0.0/0") || slices.Contains(p.AdvertiseRoutes, "::/0")
	} else {
		v.Warning = "无法读取完整偏好，暂时只能查看设备和管理连接。请检查 Tailscale 版本和操作权限。"
	}
	selectedID := p.ExitNodeID
	if ip, err := netip.ParseAddr(p.ExitNodeIP); err == nil && !ip.IsUnspecified() {
		v.ExitNode = ip.String()
	}
	if st.ExitNodeStatus != nil && selectedID == "" && v.ExitNode == "" {
		selectedID = st.ExitNodeStatus.ID
		for _, entry := range st.ExitNodeStatus.TailscaleIPs {
			if prefix, err := netip.ParsePrefix(entry); err == nil {
				v.ExitNode = prefix.Addr().String()
				break
			}
		}
	}
	selectedOnline := st.ExitNodeStatus != nil && st.ExitNodeStatus.Online
	hasSelected := selectedID != "" || st.ExitNodeStatus != nil
	for _, n := range st.Peer {
		if n.ID == "" && n.ExitNode && v.ExitNode == n.host().IP {
			hasSelected = true
		}
	}
	for _, n := range st.Peer {
		h := n.host()
		peer := tailControlPeer{tailControlHost: h, Relation: peerRelation(nodeIdentity{ID: st.Self.ID, UserID: st.Self.UserID, Tags: st.Self.Tags}, nodeIdentity{ID: n.ID, UserID: n.UserID, Tags: n.Tags, ShareeNode: n.ShareeNode, Expired: n.Expired}), ExitNodeOption: n.ExitNodeOption, Active: n.Active, RxBytes: n.RxBytes, TxBytes: n.TxBytes}
		peer.PathKind = pathKind(n.Online, n.Active, n.CurAddr, n.PeerRelay, n.Relay, privateEndpoint)
		switch peer.PathKind {
		case "lan", "direct":
			peer.Connection = "direct"
		case "peer-relay":
			peer.Connection = "peer-relay"
		case "derp":
			peer.Connection = "relay"
			peer.Relay = n.Relay
		case "active":
			peer.Connection = "active"
		}
		v.Peers = append(v.Peers, peer)
		if (selectedID != "" && selectedID == n.ID) || (selectedID == "" && v.ExitNode == "" && n.ExitNode) || (v.ExitNode != "" && v.ExitNode == h.IPv6) {
			v.ExitNode = h.IP
			selectedOnline = n.Online && !n.Expired
			if peer.Relation == "shared" {
				v.Warning += " 当前出口为共享访客节点。请确认实际网络访问策略；Orbit 不会自动改线。"
			}
		}
	}
	v.ExitOffline = hasSelected && !selectedOnline
	if v.ExitNode != "" || v.ExitUnknown || v.ExitOffline {
		if v.ExitOffline {
			v.Warning += " 已选择的出口节点离线或不接受转发。可取消出口或手动切换其他节点，本机不会自动改线。"
		}
	}
	v.ExitUnknown = v.ExitNode == "" && (selectedID != "" || st.ExitNodeStatus != nil)
	if v.ExitUnknown {
		v.Warning += " 已设置的出口节点不在当前设备列表中，可取消出口后重新选择。"
	}
	if v.State == "Stopped" && !v.CanConnect {
		v.Warning += " 请先在本机 Tailscale 客户端登录。"
	}
	v.Warning = strings.TrimSpace(v.Warning)
	slices.SortFunc(v.Peers, func(a, b tailControlPeer) int {
		if a.Online != b.Online {
			if a.Online {
				return -1
			}
			return 1
		}
		if cmp := strings.Compare(a.Name, b.Name); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.IP, b.IP)
	})
	return v, nil
}

type tailControlAction struct {
	Action  string  `json:"action"`
	Enabled *bool   `json:"enabled"`
	Node    *string `json:"node"`
	Confirm bool    `json:"confirm"`
}

func (a tailControlAction) validate(remote bool) error {
	if a.Action == "exit-node" {
		if a.Node == nil || a.Enabled != nil {
			return errors.New("请明确选择或取消出口节点")
		}
		if *a.Node != "" {
			if ip, err := netip.ParseAddr(*a.Node); err != nil || ip.Zone() != "" {
				return errors.New("出口节点地址无效")
			}
		}
		return nil
	}
	if a.Node != nil {
		return errors.New("此操作不接受节点地址")
	}
	switch a.Action {
	case "connect", "disconnect":
		if a.Enabled != nil {
			return errors.New("连接操作不接受额外开关")
		}
	case "allow-lan", "accept-dns", "accept-routes", "shields-up", "advertise-exit":
		if a.Enabled == nil {
			return errors.New("请明确指定开关状态")
		}
	default:
		return errors.New("不支持的 Tailscale 操作")
	}
	losesAccess := a.Action == "disconnect" || (a.Action == "shields-up" && *a.Enabled)
	if remote && losesAccess {
		return errors.New("此操作会切断当前管理连接，请在本机操作")
	}
	if (losesAccess || a.Action == "advertise-exit" && *a.Enabled) && !a.Confirm {
		return errors.New("请确认此操作对网络连接的影响")
	}
	return nil
}

// Build exactly one command from an allowlist and a fresh device list. No
// user-provided name, argument vector or shell command reaches the CLI.
func (a tailControlAction) command(v tailControlView) ([]string, error) {
	switch a.Action {
	case "connect":
		if !v.CanConnect {
			return nil, errors.New("只能重连已登录且已停止的设备，请先在本机客户端检查登录状态")
		}
		return []string{"up"}, nil
	case "disconnect":
		if v.State != "Running" && v.State != "Starting" {
			return nil, errors.New("本机当前未连接")
		}
		return []string{"down"}, nil
	}
	if !v.PrefsKnown {
		return nil, errors.New("未能确认现有偏好，暂不更改设置")
	}
	if !v.Online {
		return nil, errors.New("请先连接 Tailscale")
	}
	usingExit := v.ExitNode != "" || v.ExitUnknown
	if a.Action == "exit-node" {
		if *a.Node == "" {
			return []string{"set", "--exit-node=", "--exit-node-allow-lan-access=false"}, nil
		}
		if v.AdvertiseExit {
			return nil, errors.New("本机正在提供出口，请先停止提供出口")
		}
		for _, peer := range v.Peers {
			if peer.IP == *a.Node && peer.Online && peer.ExitNodeOption && peer.Relation != "expired" {
				return []string{"set", "--exit-node=" + peer.IP}, nil
			}
		}
		return nil, errors.New("请选择在线且已提供出口的设备")
	}
	flag := a.Action
	switch a.Action {
	case "allow-lan":
		if !usingExit || v.ExitUnknown {
			return nil, errors.New("请先选择可用的出口节点")
		}
		flag = "exit-node-allow-lan-access"
	case "advertise-exit":
		if *a.Enabled && usingExit {
			return nil, errors.New("请先取消使用其他出口节点")
		}
		flag = "advertise-exit-node"
	}
	return []string{"set", "--" + flag + "=" + strconv.FormatBool(*a.Enabled)}, nil
}

// A successful subprocess may have only queued a change, or a policy may
// override it. Never report success based solely on the process exit code.
func (a tailControlAction) applied(v tailControlView) bool {
	switch a.Action {
	case "connect":
		return v.State == "Running" || v.State == "Starting"
	case "disconnect":
		return v.State == "Stopped"
	}
	if !v.PrefsKnown {
		return false
	}
	switch a.Action {
	case "exit-node":
		return !v.ExitUnknown && v.ExitNode == *a.Node && (*a.Node != "" || !v.AllowLAN)
	case "allow-lan":
		return v.AllowLAN == *a.Enabled
	case "accept-dns":
		return v.AcceptDNS == *a.Enabled
	case "accept-routes":
		return v.AcceptRoutes == *a.Enabled
	case "shields-up":
		return v.ShieldsUp == *a.Enabled
	case "advertise-exit":
		return v.AdvertiseExit == *a.Enabled
	}
	return false
}

func (s *Server) tailscaleAPI(w http.ResponseWriter, r *http.Request) {
	if !s.operatorOnly(w, r) {
		return
	}
	if !s.hub.pinPlugin("tailnet") {
		http.Error(w, "Tailscale 插件已停用", 403)
		return
	}
	defer s.hub.unpinPlugin("tailnet")
	var a tailControlAction
	remote := tailOwner(r)
	switch r.Method {
	case http.MethodPost:
		if !orbitBody(w, r, &a) {
			return
		}
		if err := a.validate(remote); err != nil {
			http.Error(w, err.Error(), 400)
			return
		}
	case http.MethodGet:
	default:
		http.Error(w, "操作不支持", 405)
		return
	}
	m := &s.tailControl
	if !m.mu.TryLock() {
		http.Error(w, "正在读取或修改 Tailscale，请稍后重试", 409)
		return
	}
	defer m.mu.Unlock()
	run := m.run
	if run == nil {
		run = tailCommand
	}
	if r.Method == http.MethodGet && time.Now().Before(m.expires) {
		v := m.cached
		v.Remote = remote
		orbitReply(w, v, nil)
		return
	}
	m.expires = time.Time{}
	v, err := readTailControl(run)
	if err != nil {
		http.Error(w, err.Error(), 503)
		return
	}
	if r.Method == http.MethodPost {
		args, err := a.command(v)
		if err != nil {
			http.Error(w, err.Error(), 409)
			return
		}
		if r.Context().Err() != nil {
			return
		}
		if !s.writeMu.TryLock() {
			http.Error(w, "其他服务操作尚未完成，请稍后再试", 409)
			return
		}
		defer s.writeMu.Unlock()
		_, err = run(args...)
		s.states.invalidate()
		if err != nil {
			http.Error(w, "Tailscale 操作未能确认，请先刷新状态并检查本机操作权限、登录或网络设置", 502)
			return
		}
		v, err = readTailControl(run)
		if err != nil || !a.applied(v) {
			http.Error(w, "已提交更改，但 Tailscale 尚未确认生效，请刷新后核对状态", 502)
			return
		}
	}
	m.cached = v
	m.expires = time.Now().Add(time.Second)
	v.Remote = remote
	orbitReply(w, v, nil)
}
