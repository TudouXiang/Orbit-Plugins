package orbit

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"orbit/web"
)

// Data is scoped to a single saved controller. A reconnect drops the whole
// generation, including any pending reads, without retaining a copy of the key.
type mihomoCache struct {
	source                                                         string
	totals, connections, groups, config, rules, version, providers snapshotCache
}

func parseMihomoConnectionQuery(raw string) (mihomoConnectionQuery, bool, error) {
	values, err := url.ParseQuery(raw)
	if err != nil {
		return mihomoConnectionQuery{}, false, errors.New("连接筛选参数无效")
	}
	paged := false
	for _, key := range []string{"query", "order", "limit", "offset"} {
		if _, ok := values[key]; ok {
			paged = true
			if len(values[key]) != 1 {
				return mihomoConnectionQuery{}, false, errors.New("连接筛选参数不能重复")
			}
		}
	}
	if !paged {
		return mihomoConnectionQuery{}, false, nil
	}
	q := mihomoConnectionQuery{Order: "start", Limit: 50}
	if values.Has("query") {
		q.Search = strings.TrimSpace(values.Get("query"))
		if utf8.RuneCountInString(q.Search) > 256 || !utf8.ValidString(q.Search) || strings.IndexFunc(q.Search, unicode.IsControl) >= 0 {
			return mihomoConnectionQuery{}, false, errors.New("连接搜索最多 256 个字符")
		}
	}
	if values.Has("order") {
		q.Order = values.Get("order")
		if q.Order != "start" && q.Order != "download" && q.Order != "upload" {
			return mihomoConnectionQuery{}, false, errors.New("请选择支持的连接排序")
		}
	}
	number := func(name string, low, high int) (int, error) {
		if !values.Has(name) {
			if name == "offset" {
				return 0, nil
			}
			return q.Limit, nil
		}
		text := values.Get(name)
		if text == "" || len(text) > 7 {
			return 0, errors.New("连接分页参数无效")
		}
		for _, ch := range text {
			if ch < '0' || ch > '9' {
				return 0, errors.New("连接分页参数无效")
			}
		}
		n, err := strconv.Atoi(text)
		if err != nil || n < low || n > high {
			return 0, errors.New("连接分页参数超出范围")
		}
		return n, nil
	}
	if q.Limit, err = number("limit", 1, mihomoConnectionLimit); err != nil {
		return mihomoConnectionQuery{}, false, err
	}
	if q.Offset, err = number("offset", 0, mihomoConnectionLimit); err != nil {
		return mihomoConnectionQuery{}, false, err
	}
	return q, true, nil
}

func (n *networkCenter) mihomoSource() (netData, *mihomoCache) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.mihomo == nil {
		n.mihomo = &mihomoCache{source: rand.Text()}
	}
	return n.data, n.mihomo
}

func (s *Server) mihomoAPI(w http.ResponseWriter, r *http.Request) {
	n := &s.network
	if !s.operatorOnly(w, r) {
		return
	}
	if !s.hub.pinPlugin("mihomo") {
		http.Error(w, "Mihomo 插件已停用", 403)
		return
	}
	defer s.hub.unpinPlugin("mihomo")
	path := strings.TrimPrefix(r.URL.Path, "/api/mihomo")
	if r.Method == http.MethodPost {
		if !n.op.TryLock() {
			http.Error(w, "其他网络操作正在进行，请稍后再试", 409)
			return
		}
		defer n.op.Unlock()
		if n.readOnly {
			http.Error(w, "网络设置只读，请先检查网络配置", 403)
			return
		}
	} else if r.Method != http.MethodGet {
		http.Error(w, "不支持此操作", 405)
		return
	}
	d, cache := n.mihomoSource()
	c := d.Controller
	if path == "" && r.Method == http.MethodGet {
		orbitReply(w, map[string]any{"source": cache.source, "port": c.Port, "hasSecret": c.Secret != "", "verge": vergePipe() != "", "readOnly": n.readOnly}, nil)
		return
	}
	if c.Port == 0 {
		http.Error(w, "请先连接本机控制器", 409)
		return
	}
	if r.URL.Query().Get("source") != cache.source {
		http.Error(w, "控制器已变化，请重新载入面板", 409)
		return
	}
	if r.Method == http.MethodGet {
		// Short shared samples avoid an upstream request per open tab. Only the
		// detailed connection screen ever asks for domains or process names.
		serve := func(bucket *snapshotCache, ttl time.Duration, read func(context.Context) (any, error)) {
			bucket.serve(w, r, ttl, func() ([]byte, error) {
				ctx, cancel := context.WithTimeout(context.Background(), 14*time.Second)
				defer cancel()
				result, err := read(ctx)
				if err != nil {
					return nil, err
				}
				return json.Marshal(result)
			})
		}
		switch path {
		case "/version":
			serve(&cache.version, 5*time.Minute, func(ctx context.Context) (any, error) {
				var v struct {
					Version string `json:"version"`
				}
				if err := c.mihomoRequest(ctx, http.MethodGet, "/version", nil, &v); err != nil {
					return nil, err
				}
				if !netValidName(v.Version) {
					return nil, errors.New("无法读取版本")
				}
				return v, nil
			})
		case "/totals":
			serve(&cache.totals, time.Second, func(ctx context.Context) (any, error) { return c.mihomoTotals(ctx) })
		case "/connections":
			query, paged, err := parseMihomoConnectionQuery(r.URL.RawQuery)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if !paged {
				serve(&cache.connections, time.Second, func(ctx context.Context) (any, error) { return c.mihomoOverview(ctx) })
				break
			}
			// Reuse the shared one-second overview. Each tab gets only its own
			// sorted/filtered window, and close invalidation clears this sample.
			sample, err := cache.connections.get(r.Context(), r.URL.Query().Get("fresh") == "1", time.Second, func() ([]byte, error) {
				ctx, cancel := context.WithTimeout(context.Background(), 14*time.Second)
				defer cancel()
				view, err := c.mihomoOverview(ctx)
				if err != nil {
					return nil, err
				}
				return json.Marshal(view)
			})
			if err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
			var overview mihomoOverview
			if err := json.Unmarshal(sample.raw, &overview); err != nil {
				http.Error(w, "无法读取连接快照", http.StatusServiceUnavailable)
				return
			}
			raw, err := json.Marshal(projectMihomoConnections(overview, query))
			if err != nil {
				http.Error(w, "无法生成连接列表", http.StatusServiceUnavailable)
				return
			}
			body := raw
			if len(body) >= 2048 && web.AcceptsGzip(r.Header.Get("Accept-Encoding")) {
				body = newSnapshot(raw).gzip()
				w.Header().Set("Content-Encoding", "gzip")
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("Vary", "Accept-Encoding")
			w.Header().Set("Content-Length", strconv.Itoa(len(body)))
			_, _ = w.Write(body)
		case "/groups":
			serve(&cache.groups, 5*time.Second, func(ctx context.Context) (any, error) {
				view, err := c.mihomoGroups(ctx)
				d, _ := n.snapshot()
				if d.Controller == c && d.Rule != nil {
					view.AutoGroup = d.Rule.Group
				}
				return view, err
			})
		case "/config":
			serve(&cache.config, 2*time.Second, func(ctx context.Context) (any, error) { return c.readMihomoConfig(ctx) })
		case "/rules":
			serve(&cache.rules, 30*time.Second, func(ctx context.Context) (any, error) { return c.mihomoRules(ctx) })
		case "/providers":
			serve(&cache.providers, 15*time.Second, func(ctx context.Context) (any, error) { return c.mihomoProviders(ctx) })
		default:
			http.NotFound(w, r)
		}
		return
	}
	ctx := r.Context()
	switch path {
	case "/config":
		var change mihomoConfigChange
		if !orbitBody(w, r, &change) {
			return
		}
		change.managementPort = s.port
		// A closed browser tab must not interrupt the verification/restore phase.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 32*time.Second)
		defer cancel()
		view, err := c.applyMihomoConfig(ctx, change)
		cache.config.invalidate()
		orbitReply(w, view, err)
	case "/select":
		var a mihomoNodeChange
		if !orbitBody(w, r, &a) {
			return
		}
		view, err := c.selectMihomoNode(ctx, a, d.Rule)
		cache.groups.invalidate()
		orbitReply(w, view, err)
	case "/delay":
		var a mihomoDelayCheck
		if !orbitBody(w, r, &a) {
			return
		}
		rows, err := c.measureMihomoNodes(ctx, a)
		cache.groups.invalidate()
		orbitReply(w, rows, err)
	case "/close":
		var a struct {
			ID      string `json:"id"`
			Confirm bool   `json:"confirm"`
		}
		if !orbitBody(w, r, &a) {
			return
		}
		if !a.Confirm {
			http.Error(w, "请确认断开此连接", 400)
			return
		}
		err := c.closeMihomoConnection(ctx, a.ID)
		cache.connections.invalidate()
		cache.totals.invalidate()
		orbitReply(w, struct{}{}, err)
	case "/providers":
		var a mihomoProviderUpdate
		if !orbitBody(w, r, &a) {
			return
		}
		err := c.updateMihomoProvider(ctx, a)
		cache.providers.invalidate()
		cache.groups.invalidate()
		cache.rules.invalidate()
		orbitReply(w, struct{}{}, err)
	default:
		http.NotFound(w, r)
	}
}
