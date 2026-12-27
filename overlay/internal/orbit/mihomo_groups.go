package orbit

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"
)

// Store only the order of members in each group. Node metadata and recent
// history are shared even if every selector lists the same subscription.
type mihomoGroupView struct {
	Groups    []mihomoGroup         `json:"groups"`
	Nodes     map[string]mihomoNode `json:"nodes"`
	Targets   []netTarget           `json:"targets"`
	AutoGroup string                `json:"autoGroup,omitempty"`
	Warning   string                `json:"warning,omitempty"`
}

type mihomoGroup struct {
	Name       string   `json:"name"`
	Type       string   `json:"type"`
	Current    string   `json:"current"`
	Nodes      []string `json:"nodes"`
	Selectable bool     `json:"selectable"`
}

type mihomoNode struct {
	Type     string `json:"type"`
	Delay    int    `json:"delay"`
	History  []int  `json:"history,omitempty"`
	Alive    *bool  `json:"alive,omitempty"`
	UDP      bool   `json:"udp"`
	Testable bool   `json:"testable"`
	provider string
}

type mihomoNodeChange struct {
	Group   string `json:"group"`
	Current string `json:"current"`
	Node    string `json:"node"`
	Confirm bool   `json:"confirm"`
}

type mihomoDelayCheck struct {
	Group  string   `json:"group"`
	Target string   `json:"target"`
	Nodes  []string `json:"nodes"`
}

// Decode only routing labels, capabilities and delays. Server endpoints,
// provider URLs, user information and extra per-site test data stay upstream.
type mihomoProxy struct {
	Name, Type, Now string
	All             []string
	Hidden, UDP     bool
	Alive           *bool
	History         []struct{ Delay int }
}

func (p mihomoProxy) node() mihomoNode {
	n := mihomoNode{Type: p.Type, Alive: p.Alive, UDP: p.UDP}
	switch strings.ToLower(p.Type) {
	case "", "selector", "urltest", "fallback", "loadbalance", "relay", "direct", "reject", "rejectdrop", "reject-drop", "pass", "compatible", "dns", "hijack-dns", "match", "rematch":
	default:
		n.Testable = p.All == nil
	}
	// A zero sample is a failed check, not a zero-millisecond response.
	history := p.History[max(0, len(p.History)-8):]
	if len(history) > 0 {
		n.History = make([]int, len(history))
		for i, v := range history {
			if v.Delay > 0 && v.Delay < 65535 {
				n.History[i] = v.Delay
			}
		}
		n.Delay = n.History[len(n.History)-1]
	}
	return n
}

func (c netController) mihomoGroups(ctx context.Context) (mihomoGroupView, error) {
	var data struct{ Proxies map[string]mihomoProxy }
	if err := c.mihomoRequest(ctx, http.MethodGet, "/proxies", nil, &data); err != nil {
		return mihomoGroupView{}, err
	}
	if data.Proxies == nil {
		return mihomoGroupView{}, errors.New("未找到 Mihomo 代理列表，请检查控制器地址")
	}
	view, missing := projectMihomoGroups(data.Proxies)
	if len(missing) > 0 {
		// Some configurations use only proxy-providers. The group may name
		// members omitted from /proxies. Avoid a second call for normal lists.
		var data struct {
			Providers map[string]struct{ Proxies []mihomoProxy }
		}
		err := c.mihomoRequest(ctx, http.MethodGet, "/providers/proxies", nil, &data)
		if ctx.Err() != nil {
			return mihomoGroupView{}, ctx.Err()
		}
		if err == nil {
			for provider, list := range data.Providers {
				if !netValidName(provider) {
					continue
				}
				for _, proxy := range list.Proxies {
					if !missing[proxy.Name] || !netValidName(proxy.Type) {
						continue
					}
					if view.Nodes[proxy.Name].provider != "" {
						// Duplicate subscription labels make provider-specific
						// measurements ambiguous, even though the label is selectable.
						missing[proxy.Name] = false
						view.Nodes[proxy.Name] = mihomoNode{Type: "Provider"}
						continue
					}
					n := proxy.node()
					n.provider = provider
					view.Nodes[proxy.Name] = n
				}
			}
		}
		for name := range missing {
			if view.Nodes[name].provider == "" {
				view.Warning = "部分订阅节点无法确认来源，仅支持按名称选择。"
				break
			}
		}
	}
	return view, nil
}

func projectMihomoGroups(proxies map[string]mihomoProxy) (mihomoGroupView, map[string]bool) {
	hint := min(len(proxies), 4096)
	view := mihomoGroupView{Groups: []mihomoGroup{}, Nodes: make(map[string]mihomoNode, hint), Targets: netTargets}
	// A single index handles membership deduplication for all groups. Only
	// first encounters require label validation and node projection.
	lastGroup := make(map[string]int, hint)
	var missing map[string]bool
	for name, p := range proxies {
		if p.All == nil || p.Hidden || !netValidName(name) || !netValidName(p.Type) {
			continue
		}
		g := mihomoGroup{Name: name, Type: p.Type, Nodes: make([]string, 0, len(p.All)), Selectable: strings.EqualFold(p.Type, "selector")}
		if netValidName(p.Now) {
			g.Current = p.Now
		}
		index := len(view.Groups) + 1
		for _, member := range p.All {
			last := lastGroup[member]
			if last == index || member == name || (last == 0 && !netValidName(member)) {
				continue
			}
			lastGroup[member] = index
			g.Nodes = append(g.Nodes, member)
			if last != 0 {
				continue
			}
			if v, ok := proxies[member]; ok && netValidName(v.Type) {
				view.Nodes[member] = v.node()
			} else {
				if missing == nil {
					missing = make(map[string]bool)
				}
				missing[member] = true
				view.Nodes[member] = mihomoNode{Type: "Provider"}
			}
		}
		view.Groups = append(view.Groups, g)
	}
	slices.SortFunc(view.Groups, func(a, b mihomoGroup) int {
		if a.Selectable != b.Selectable {
			if a.Selectable {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return view, missing
}

func (v mihomoGroupView) group(name string) (mihomoGroup, bool) {
	for _, g := range v.Groups {
		if g.Name == name {
			return g, true
		}
	}
	return mihomoGroup{}, false
}

func (c netController) selectMihomoNode(ctx context.Context, a mihomoNodeChange, rule *netAutoRule) (mihomoGroupView, error) {
	if !a.Confirm || !netValidName(a.Group) || !netValidName(a.Node) || (a.Current != "" && !netValidName(a.Current)) {
		return mihomoGroupView{}, errors.New("请确认策略组和要切换的节点")
	}
	if rule != nil && rule.Group == a.Group {
		return mihomoGroupView{}, errors.New("此组正由网络质量自动切换，请先关闭该组的自动切换")
	}
	view, err := c.mihomoGroups(ctx)
	if err != nil {
		return mihomoGroupView{}, err
	}
	if rule != nil {
		view.AutoGroup = rule.Group
	}
	group, ok := view.group(a.Group)
	if !ok || !group.Selectable || !slices.Contains(group.Nodes, a.Node) {
		return mihomoGroupView{}, errors.New("请选择手动策略组中的有效节点")
	}
	if group.Current != a.Current {
		return mihomoGroupView{}, errors.New("当前线路已变化，请刷新后再切换")
	}
	if group.Current == a.Node {
		return view, nil
	}
	if err := c.mihomoRequest(ctx, http.MethodPut, "/proxies/"+url.PathEscape(group.Name), map[string]string{"name": a.Node}, nil); err != nil {
		return mihomoGroupView{}, err
	}
	view, err = c.mihomoGroups(ctx)
	if err != nil {
		return mihomoGroupView{}, errors.New("已发送切换请求，未能回读结果，请刷新后确认")
	}
	group, ok = view.group(a.Group)
	if !ok || group.Current != a.Node {
		return mihomoGroupView{}, errors.New("控制器未使用所选节点，请刷新策略组")
	}
	if rule != nil {
		view.AutoGroup = rule.Group
	}
	return view, nil
}

func mihomoDelayQuery(t netTarget) string {
	expected := "200-299"
	if t.Auth {
		expected += "/401"
	}
	return url.Values{"timeout": {"4500"}, "url": {t.URL}, "expected": {expected}}.Encode()
}

const mihomoDelayBatch = 12

func (c netController) measureMihomoNodes(ctx context.Context, a mihomoDelayCheck) ([]netResult, error) {
	target, ok := netTargetByID(a.Target)
	if !ok || !netValidName(a.Group) || len(a.Nodes) < 1 || len(a.Nodes) > mihomoDelayBatch {
		return nil, errors.New("请选择检测目标和 1 至 12 个节点")
	}
	view, err := c.mihomoGroups(ctx)
	if err != nil {
		return nil, err
	}
	group, ok := view.group(a.Group)
	if !ok {
		return nil, errors.New("策略组已变化，请刷新后再试")
	}
	query := mihomoDelayQuery(target)
	paths := make([]string, len(a.Nodes))
	for i, name := range a.Nodes {
		node := view.Nodes[name]
		if !node.Testable || !slices.Contains(group.Nodes, name) || slices.Contains(a.Nodes[:i], name) {
			return nil, errors.New("请选择组内可测速的节点，不能重复选择")
		}
		// /group/.../delay resets manual choices. Only check individual leaves.
		if node.provider != "" {
			paths[i] = "/providers/proxies/" + url.PathEscape(node.provider) + "/" + url.PathEscape(name) + "/healthcheck?" + query
		} else {
			paths[i] = "/proxies/" + url.PathEscape(name) + "/delay?" + query
		}
	}
	rows := make([]netResult, len(a.Nodes))
	var wg sync.WaitGroup
	tasks := make(chan int, len(paths))
	for i := range paths {
		tasks <- i
	}
	close(tasks)
	for range min(4, len(paths)) {
		wg.Go(func() {
			for i := range tasks {
				if ctx.Err() != nil {
					return
				}
				var reply struct{ Delay uint16 }
				row := netResult{At: time.Now().UnixMilli(), Target: a.Target, Group: a.Group, Node: a.Nodes[i]}
				if err := c.mihomoRequest(ctx, http.MethodGet, paths[i], nil, &reply); err != nil {
					row.Detail = err.Error()
				} else if reply.Delay == 0 || reply.Delay == 65535 {
					row.Detail = "未返回有效延迟"
				} else {
					row.MS = int(reply.Delay)
					row.OK = true
				}
				rows[i] = row
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, errors.New("已取消测速")
	}
	return rows, nil
}
