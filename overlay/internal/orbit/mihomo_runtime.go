package orbit

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

const (
	mihomoConnectionLimit = 500
	mihomoRuleLimit       = 10_000
)

// The controller includes process paths, inbound users, source addresses and
// rule payloads. Project only fields used by the operator panel.
type mihomoOverview struct {
	At            int64              `json:"at"`
	UploadTotal   uint64             `json:"uploadTotal"`
	DownloadTotal uint64             `json:"downloadTotal"`
	Memory        uint64             `json:"memory"`
	Count         int                `json:"count"`
	Connections   []mihomoConnection `json:"connections,omitzero"`
}

type mihomoConnectionQuery struct {
	Search string
	Order  string
	Limit  int
	Offset int
}

// A new client asks the controller-side Orbit process for one sorted and
// filtered window. The legacy response above remains unchanged for older tabs.
type mihomoConnectionPage struct {
	mihomoOverview
	Matched  int  `json:"matched"`
	Retained int  `json:"retained"`
	Limit    int  `json:"limit"`
	Offset   int  `json:"offset"`
	HasMore  bool `json:"hasMore"`
}

type mihomoConnection struct {
	ID       string    `json:"id"`
	Host     string    `json:"host"`
	Port     int       `json:"port"`
	Network  string    `json:"network"`
	Process  string    `json:"process"`
	Chains   []string  `json:"chains"`
	Rule     string    `json:"rule"`
	Upload   uint64    `json:"upload"`
	Download uint64    `json:"download"`
	Start    time.Time `json:"start"`
}

func (c netController) mihomoOverview(ctx context.Context) (mihomoOverview, error) {
	return c.readMihomoTraffic(ctx, true)
}

func (c netController) mihomoTotals(ctx context.Context) (mihomoOverview, error) {
	return c.readMihomoTraffic(ctx, false)
}

func (c netController) readMihomoTraffic(ctx context.Context, details bool) (mihomoOverview, error) {
	var src struct {
		DownloadTotal, UploadTotal *uint64
		Memory                     uint64
		Connections                mihomoTracks
	}
	src.Connections = mihomoTracks{details: details, count: -1}
	if err := c.mihomoRequest(ctx, http.MethodGet, "/connections", nil, &src); err != nil {
		return mihomoOverview{}, err
	}
	if src.DownloadTotal == nil || src.UploadTotal == nil || src.Connections.count < 0 {
		return mihomoOverview{}, errors.New("未找到 Mihomo 连接统计，请检查控制端口和核心版本")
	}
	return mihomoOverview{
		At: time.Now().UnixMilli(), DownloadTotal: *src.DownloadTotal, UploadTotal: *src.UploadTotal,
		Memory: src.Memory, Count: src.Connections.count, Connections: src.Connections.rows,
	}, nil
}

func mihomoSearchTerms(row mihomoConnection) string {
	// Append to a fresh slice. Appending directly to row.Chains would share
	// its backing array when it has capacity and could mutate cached rows.
	parts := make([]string, 0, len(row.Chains)+5)
	parts = append(parts, row.Host, row.Process, row.Network, strconv.Itoa(row.Port), row.Rule)
	parts = append(parts, row.Chains...)
	return strings.ToLower(strings.Join(parts, " "))
}

func projectMihomoConnections(overview mihomoOverview, query mihomoConnectionQuery) mihomoConnectionPage {
	retained := len(overview.Connections)
	matched := overview.Connections
	if query.Search != "" {
		term := strings.ToLower(query.Search)
		matched = make([]mihomoConnection, 0, retained)
		for _, row := range overview.Connections {
			if strings.Contains(mihomoSearchTerms(row), term) {
				matched = append(matched, row)
			}
		}
	} else if query.Order != "start" {
		matched = slices.Clone(matched)
	}
	// latest() already sorts snapshots newest first. A stable secondary sort
	// keeps that order for ties and leaves the cached slice untouched.
	switch query.Order {
	case "download":
		slices.SortStableFunc(matched, func(a, b mihomoConnection) int { return cmp.Compare(b.Download, a.Download) })
	case "upload":
		slices.SortStableFunc(matched, func(a, b mihomoConnection) int { return cmp.Compare(b.Upload, a.Upload) })
	}
	if matched == nil {
		matched = []mihomoConnection{}
	}
	start := min(query.Offset, len(matched))
	end := min(start+query.Limit, len(matched))
	overview.Connections = matched[start:end]
	return mihomoConnectionPage{
		mihomoOverview: overview, Matched: len(matched), Retained: retained,
		Limit: query.Limit, Offset: query.Offset, HasMore: end < len(matched),
	}
}

// The snapshots are already validated by encoding/json. A graph tick only
// needs the length of the array, never a copy of each connection's metadata.
type mihomoTracks struct {
	details bool
	count   int
	rows    []mihomoConnection
}

func (batch *mihomoTracks) UnmarshalJSON(raw []byte) error {
	// A quiet Mihomo instance sends null instead of [].
	if bytes.Equal(raw, []byte("null")) {
		raw = []byte("[]")
	}
	if len(raw) == 0 || raw[0] != '[' {
		return errors.New("无效的连接列表")
	}
	batch.count = countJSONItems(raw)
	if !batch.details {
		return nil
	}
	batch.rows = make([]mihomoConnection, 0, min(batch.count, 2*mihomoConnectionLimit))
	// Start at the array token, so JSON commas are consumed by the decoder.
	reader := json.NewDecoder(bytes.NewReader(raw))
	if _, err := reader.Token(); err != nil {
		return err
	}
	type record struct {
		ID, Rule         string
		Start            time.Time
		Upload, Download uint64
		Chains           []string
		Metadata         struct {
			Network, Host, SniffHost, DestinationIP, Process, ProcessPath string
			DestinationPort                                               json.Number
		}
	}

	var row record
	for reader.More() {
		// Reuse the decode buffer, but never carry metadata across connections.
		row = record{Chains: row.Chains[:0]}
		if err := reader.Decode(&row); err != nil {
			return err
		}
		if !mihomoConnectionID.MatchString(row.ID) {
			continue
		}
		meta := row.Metadata
		port, err := strconv.ParseUint(string(meta.DestinationPort), 10, 16)
		if err != nil {
			port = 0
		}
		process := meta.Process
		if process == "" {
			process = meta.ProcessPath
		}
		chains := make([]string, 0, min(12, len(row.Chains)))
		for _, name := range row.Chains[:min(12, len(row.Chains))] {
			if name = mihomoLabel(name, 256); name != "" {
				chains = append(chains, name)
			}
		}
		batch.rows = append(batch.rows, mihomoConnection{
			ID: row.ID, Start: row.Start, Upload: row.Upload, Download: row.Download, Chains: chains,
			Rule: mihomoLabel(row.Rule, 80), Network: mihomoLabel(meta.Network, 12),
			Host: mihomoHost(meta.Host, meta.SniffHost, meta.DestinationIP), Port: int(port),
			Process: mihomoBasename(process),
		})
		if len(batch.rows) == 2*mihomoConnectionLimit {
			batch.latest()
		}
	}
	batch.latest()
	return nil
}

// The core's connection map is unordered. Keep the newest rows even if they
// arrive last, while bounding retained metadata for large snapshots.
func (batch *mihomoTracks) latest() {
	slices.SortFunc(batch.rows, func(a, b mihomoConnection) int {
		if order := b.Start.Compare(a.Start); order != 0 {
			return order
		}
		return strings.Compare(a.ID, b.ID)
	})
	if len(batch.rows) > mihomoConnectionLimit {
		clear(batch.rows[mihomoConnectionLimit:])
		batch.rows = batch.rows[:mihomoConnectionLimit]
	}
}

func mihomoLabel(s string, limit int) string {
	if len(s) > limit || strings.IndexFunc(s, unicode.IsControl) >= 0 || strings.Contains(s, "://") {
		return ""
	}
	return s
}

func mihomoBasename(s string) string {
	return mihomoLabel(s[strings.LastIndexAny(s, "/\\")+1:], 256)
}

func mihomoHost(host, sniff, ip string) string {
	for _, v := range [...]string{host, sniff, ip} {
		if v == "" || len(v) > 255 {
			continue
		}
		if strings.Contains(v, ":") {
			if addr, err := netip.ParseAddr(v); err == nil && addr.Zone() == "" {
				return v
			}
			continue
		}
		if strings.IndexFunc(v, func(r rune) bool {
			return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '-' && r != '.' && r != '_'
		}) < 0 {
			return v
		}
	}
	return ""
}

// Never interpolate an unchecked ID. In particular DELETE /connections
// without an ID would close all active connections.
var mihomoConnectionID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func (c netController) closeMihomoConnection(ctx context.Context, id string) error {
	if !mihomoConnectionID.MatchString(id) {
		return errors.New("请选择有效连接")
	}
	return c.mihomoRequest(ctx, http.MethodDelete, "/connections/"+id, nil, nil)
}

type mihomoRuleView struct {
	Total int          `json:"total"`
	Rules []mihomoRule `json:"rules"`
}

type mihomoRule struct {
	Index    int    `json:"index"`
	Type     string `json:"type"`
	Payload  string `json:"payload"`
	Proxy    string `json:"proxy"`
	Disabled bool   `json:"disabled,omitempty"`
	Hits     uint64 `json:"hits,omitempty"`
}

func (c netController) mihomoRules(ctx context.Context) (mihomoRuleView, error) {
	var src struct{ Rules mihomoRuleList }
	if err := c.mihomoRequest(ctx, http.MethodGet, "/rules", nil, &src); err != nil {
		return mihomoRuleView{}, err
	}
	if src.Rules.Rules == nil {
		return mihomoRuleView{}, errors.New("未找到 Mihomo 路由规则")
	}
	return mihomoRuleView(src.Rules), nil
}

type mihomoRuleList mihomoRuleView

func (v *mihomoRuleList) UnmarshalJSON(raw []byte) error {
	if len(raw) == 0 || raw[0] != '[' {
		return errors.New("无效的路由规则列表")
	}
	v.Total = countJSONItems(raw)
	v.Rules = make([]mihomoRule, 0, min(v.Total, mihomoRuleLimit))
	reader := json.NewDecoder(bytes.NewReader(raw))
	if _, err := reader.Token(); err != nil {
		return err
	}
	type record struct {
		Type, Payload, Proxy string
		Extra                struct {
			Disabled bool
			HitCount uint64
		}
	}

	var row record
	for reader.More() && len(v.Rules) < mihomoRuleLimit {
		row = record{}
		if err := reader.Decode(&row); err != nil {
			return err
		}
		payload := mihomoLabel(row.Payload, 512)
		switch strings.ToLower(strings.ReplaceAll(row.Type, "-", "")) {
		case "processpath", "processpathregex":
			payload = mihomoBasename(payload)
		case "inuser", "uid":
			payload = ""
		}
		v.Rules = append(v.Rules, mihomoRule{
			Index: len(v.Rules) + 1, Type: mihomoLabel(row.Type, 80), Payload: payload,
			Proxy: mihomoLabel(row.Proxy, 256), Disabled: row.Extra.Disabled, Hits: row.Extra.HitCount,
		})
	}
	return nil
}
