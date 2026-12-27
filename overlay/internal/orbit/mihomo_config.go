package orbit

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// /configs also contains authentication, tunnel URLs and server keys. Never
// return that object, or pass user-provided maps through as a controller patch.
type mihomoConfigView struct {
	Revision string         `json:"revision"`
	Values   map[string]any `json:"values"`
	Editable []string       `json:"editable"`
}
type mihomoConfigChange struct {
	Revision       string                     `json:"revision"`
	Changes        map[string]json.RawMessage `json:"changes"`
	Confirm        bool                       `json:"confirm"`
	managementPort int
}

// A revision identifies a snapshot of the active controller, including its
// binding. A private per-process key keeps controller secrets out of the UI.
var mihomoRevisionKey = []byte(rand.Text())

var mihomoPortFields = []string{"port", "socks-port", "mixed-port", "redir-port", "tproxy-port"}

// Part of /configs GET but absent from the upstream PATCH schema.
var mihomoReadOnlyFields = []string{"unified-delay", "keep-alive-interval", "keep-alive-idle", "disable-keep-alive"}

func mihomoConfigValue(key string, raw json.RawMessage) (any, bool) {
	switch key {
	case "mode", "log-level", "find-process-mode", "tun.stack":
		if len(raw) > 80 {
			return nil, false
		}
		s, err := strconv.Unquote(string(raw))
		if err != nil {
			return nil, false
		}
		s = strings.ToLower(s)
		switch key {
		case "mode":
			return s, s == "rule" || s == "global" || s == "direct"
		case "log-level":
			return s, s == "silent" || s == "error" || s == "warning" || s == "info" || s == "debug"
		case "find-process-mode":
			return s, s == "always" || s == "off" || s == "strict"
		default:
			return s, s == "system" || s == "gvisor" || s == "mixed" || s == "mips"
		}
	case "ipv6", "tcp-concurrent", "sniffing", "allow-lan", "tun.enable", "tun.auto-route", "tun.auto-detect-interface", "tun.strict-route", "unified-delay", "disable-keep-alive":
		switch string(raw) {
		case "true":
			return true, true
		case "false":
			return false, true
		}
	case "keep-alive-interval", "keep-alive-idle":
		n, err := strconv.Atoi(string(raw))
		return n, err == nil && n >= -1 && n <= 1<<31-1
	case "tun.mtu":
		n, err := strconv.Atoi(string(raw))
		return n, err == nil && (n == 0 || n >= 1280 && n <= 65535)
	default:
		if slices.Contains(mihomoPortFields, key) {
			n, err := strconv.Atoi(string(raw))
			return n, err == nil && (n == 0 || validPort(n))
		}
	}
	return nil, false
}

func (c netController) readMihomoConfig(ctx context.Context) (mihomoConfigView, error) {
	var payload map[string]json.RawMessage
	if err := c.mihomoRequest(ctx, http.MethodGet, "/configs", nil, &payload); err != nil {
		return mihomoConfigView{}, err
	}
	return c.configProjection(payload)
}

func (c netController) configProjection(payload map[string]json.RawMessage) (mihomoConfigView, error) {
	out := mihomoConfigView{Values: make(map[string]any, 22), Editable: make([]string, 0, 18)}
	add := func(key string, raw json.RawMessage) {
		val, ok := mihomoConfigValue(key, raw)
		if !ok {
			return
		}
		out.Values[key] = val
		if !slices.Contains(mihomoReadOnlyFields, key) {
			out.Editable = append(out.Editable, key)
		}
	}
	for key, raw := range payload {
		if !strings.Contains(key, ".") {
			add(key, raw)
		}
	}
	if _, ok := out.Values["mode"]; !ok {
		return mihomoConfigView{}, errors.New("未识别 Mihomo 运行参数，请检查控制器地址和内核版本")
	}
	if data := payload["tun"]; len(data) > 0 {
		var tun map[string]json.RawMessage
		if json.Unmarshal(data, &tun) == nil {
			if _, ok := mihomoConfigValue("tun.enable", tun["enable"]); ok {
				for k, v := range tun {
					add("tun."+k, v)
				}
				// Current cores omit these two zero values from GET. Only infer them
				// for the complete TUN schema, not legacy enable-only controllers.
				if out.Values["tun.stack"] != nil && out.Values["tun.auto-route"] != nil && out.Values["tun.auto-detect-interface"] != nil {
					if _, ok := tun["strict-route"]; !ok {
						add("tun.strict-route", []byte("false"))
					}
					if _, ok := tun["mtu"]; !ok {
						add("tun.mtu", []byte("0"))
					}
				}
			}
		}
	}
	slices.Sort(out.Editable)
	// Reuse the form's sorted key order. Encoding the map again would sort it
	// a second time and allocate temporary reflection values per entry.
	fields := make([]any, 0, 2+len(out.Editable)+len(mihomoReadOnlyFields))
	fields = append(fields, c, out.Editable)
	for _, key := range out.Editable {
		fields = append(fields, out.Values[key])
	}
	for _, key := range mihomoReadOnlyFields {
		fields = append(fields, out.Values[key])
	}
	mac := hmac.New(sha256.New, mihomoRevisionKey)
	_ = json.NewEncoder(mac).Encode(fields)
	out.Revision = base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return out, nil
}

func (c netController) configDelta(before mihomoConfigView, a mihomoConfigChange) (map[string]any, error) {
	if before.Revision != a.Revision {
		return nil, errors.New("运行参数或控制器已变化，请刷新后再修改")
	}
	if a.managementPort == 0 {
		a.managementPort = 9780
	}
	next := make(map[string]any, len(a.Changes))
	for k, raw := range a.Changes {
		if !slices.Contains(before.Editable, k) {
			return nil, errors.New("包含只读或当前内核不支持的参数")
		}
		value, ok := mihomoConfigValue(k, raw)
		if !ok {
			return nil, fmt.Errorf("请检查参数 %s 的取值", k)
		}
		if before.Values[k] == value {
			continue
		}
		port := slices.Contains(mihomoPortFields, k)
		if !a.Confirm && (port || k == "allow-lan" || strings.HasPrefix(k, "tun.")) {
			return nil, errors.New("更改监听端口、局域网访问或 TUN 可能中断连接，请确认后再应用")
		}
		if port && (value == c.Port || value == a.managementPort) {
			return nil, errors.New("代理端口不能与 Orbit 或控制器端口相同")
		}
		next[k] = value
	}
	for _, key := range mihomoPortFields {
		n, changed := next[key]
		if !changed || n == 0 {
			continue
		}
		for _, other := range mihomoPortFields {
			if key != other && (n == before.Values[other] || n == next[other]) {
				return nil, errors.New("代理端口冲突，请先释放已有监听端口")
			}
		}
	}
	return next, nil
}

// Mihomo decodes tun.enable as a non-pointer bool. Omitting it when any
// sibling is patched would silently turn off an already enabled TUN.
func configPatchBody(changes map[string]any, base mihomoConfigView) map[string]any {
	body := make(map[string]any, len(changes))
	var tun map[string]any
	for key, val := range changes {
		if k, ok := strings.CutPrefix(key, "tun."); ok {
			if tun == nil {
				tun = map[string]any{"enable": base.Values["tun.enable"]}
				body["tun"] = tun
			}
			tun[k] = val
		} else {
			body[key] = val
		}
	}
	return body
}

// The caller holds networkCenter.op to serialize Orbit writes and controller
// changes. Check the current values again because other clients may edit them.
func (c netController) applyMihomoConfig(ctx context.Context, a mihomoConfigChange) (mihomoConfigView, error) {
	var empty mihomoConfigView
	if len(a.Revision) != 43 || len(a.Changes) == 0 || len(a.Changes) > 18 {
		return empty, errors.New("请选择要修改的运行参数并刷新版本")
	}
	before, err := c.readMihomoConfig(ctx)
	if err != nil {
		return empty, err
	}
	delta, err := c.configDelta(before, a)
	if err != nil {
		return empty, err
	}
	if len(delta) == 0 {
		return before, nil
	}
	if ctx.Err() != nil {
		return empty, errors.New("操作已取消")
	}
	writeErr := c.mihomoRequest(ctx, http.MethodPatch, "/configs", configPatchBody(delta, before), nil)
	// Once PATCH has been sent, finish verification even if a tab was closed.
	verify, cancel := context.WithTimeout(context.WithoutCancel(ctx), 18*time.Second)
	defer cancel()
	after, err := c.readMihomoConfig(verify)
	if err != nil {
		return empty, errors.New("未能回读运行参数，请重新连接核对后再操作")
	}
	var failed []string
	drift := false
	for k, v := range delta {
		if after.Values[k] != v {
			failed = append(failed, k)
		}
		if strings.HasPrefix(k, "tun.") && delta["tun.enable"] == nil && before.Values["tun.enable"] != after.Values["tun.enable"] {
			drift = true
		}
	}
	if drift {
		// An implicit enable change is unexpected. Report it without forcing
		// TUN back on after a kernel error or an external edit.
		failed = append(failed, "tun.enable")
	}
	if len(failed) == 0 {
		return after, nil
	}
	slices.Sort(failed)
	// Some kernels acknowledge unsupported keys and failed binds with HTTP 204.
	// Compensate only the fields this patch changed. Don't undo an unrelated
	// external edit. A failed listener bind can leave a previously live port at 0.
	undo := make(map[string]any)
	for k, target := range delta {
		got, old := after.Values[k], before.Values[k]
		if got == old {
			continue
		}
		if got == target || (got == 0 && slices.Contains(mihomoPortFields, k)) {
			undo[k] = old
		} else {
			drift = true
		}
	}
	if len(undo) == 0 && !drift && writeErr != nil {
		return empty, writeErr
	}
	msg := "未生效的参数为 " + strings.Join(failed, "、")
	if len(undo) > 0 {
		_ = c.mihomoRequest(verify, http.MethodPatch, "/configs", configPatchBody(undo, after), nil)
		restored, e := c.readMihomoConfig(verify)
		if e != nil {
			return empty, errors.New(msg + "，无法确认回退结果，请重新连接核对")
		}
		for k := range delta {
			if restored.Values[k] != before.Values[k] {
				drift = true
			}
		}
	}
	if drift {
		return empty, errors.New(msg + "，部分值无法恢复，请刷新并检查当前设置")
	}
	if len(undo) > 0 {
		return empty, errors.New(msg + "，本次已修改的参数已回退")
	}
	return empty, errors.New(msg + "，请检查内核支持情况、端口和权限")
}
