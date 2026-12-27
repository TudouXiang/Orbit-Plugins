package orbit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func mihomoGroupFixture(t *testing.T, handler http.HandlerFunc) netController {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Error("missing local authentication")
			http.Error(w, "forbidden", 403)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(s.Close)
	return netController{Port: s.Listener.Addr().(*net.TCPAddr).Port, Secret: "test-key"}
}

func TestMihomoGroups(t *testing.T) {
	c := mihomoGroupFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/proxies" {
			t.Errorf("unexpected controller request %s", r.URL)
			return
		}
		io.WriteString(w, `{"proxies":{
			"Main":{"type":"Selector","now":"Asia","all":["Asia","A","DIRECT","REJECT","A","Main","..","bad\nmember"]},
			"Asia":{"type":"URLTest","now":"A","all":["A","B"]},
			"hidden":{"type":"Selector","hidden":true,"now":"A","all":["A","B"]},
			"empty":{"type":"LoadBalance","all":[]},
			"DIRECT":{"type":"Direct"},"REJECT":{"type":"Reject"},
			"A":{"type":"VMess","udp":true,"alive":true,"history":[{"delay":2},{"delay":3},{"delay":4},{"delay":5},{"delay":6},{"delay":7},{"delay":8},{"delay":9},{"delay":10}],"extra":{"private-url":[]},"secret":"test-key"},
			"B":{"type":"SS","alive":false,"history":[{"delay":28},{"delay":0}]},
			"other":{"type":"VLESS","udp":true,"alive":true}
		}}`)
	})
	v, err := c.mihomoGroups(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Groups) != 3 || len(v.Nodes) != 5 || v.Groups[0].Name != "Main" || v.Groups[0].Current != "Asia" || !v.Groups[0].Selectable || !slices.Equal(v.Groups[0].Nodes, []string{"Asia", "A", "DIRECT", "REJECT"}) {
		t.Fatal("unexpected group projection", v)
	}
	if v.Groups[1].Name != "Asia" || v.Groups[1].Selectable || v.Groups[2].Nodes == nil || len(v.Groups[2].Nodes) > 0 {
		t.Fatal(v.Groups)
	}
	if a := v.Nodes["A"]; !a.Testable || !a.UDP || a.Delay != 10 || a.Alive == nil || !*a.Alive || !slices.Equal(a.History, []int{3, 4, 5, 6, 7, 8, 9, 10}) {
		t.Fatal(a)
	}
	if b := v.Nodes["B"]; b.Delay != 0 || b.Alive == nil || *b.Alive {
		t.Fatal(b)
	}
	for _, name := range []string{"Asia", "DIRECT", "REJECT"} {
		if v.Nodes[name].Testable {
			t.Fatal("not a leaf proxy", name)
		}
	}
	raw, _ := json.Marshal(v)
	for _, s := range []string{"test-key", "private-url", "other", "hidden"} {
		if strings.Contains(string(raw), s) {
			t.Errorf("unexpected property: %s", s)
		}
	}
}

func TestMihomoGroupSelect(t *testing.T) {
	const group = "工作 / G#1"
	var writes atomic.Int32
	var current atomic.Value
	current.Store("A")
	var ignore atomic.Bool
	c := mihomoGroupFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/proxies":
			fmt.Fprintf(w, `{"proxies":{"工作 / G#1":{"type":"Selector","now":%q,"all":["A","B","自动","DIRECT"]},"自动":{"type":"Fallback","now":"A","all":["A","B"]},"A":{"type":"VLESS"},"B":{"type":"VMess"},"DIRECT":{"type":"Direct"}}}`, current.Load())
		case r.Method == "PUT" && r.URL.EscapedPath() == "/proxies/"+url.PathEscape(group):
			var body struct{ Name string }
			if json.NewDecoder(r.Body).Decode(&body) != nil || body.Name == "" {
				t.Error("bad body")
			}
			if !ignore.Load() {
				current.Store(body.Name)
			}
			writes.Add(1)
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected controller request %s %s", r.Method, r.URL)
		}
	})
	for _, a := range []mihomoNodeChange{{group, "A", "B", false}, {group, "C", "B", true}, {group, "A", "bad", true}, {"自动", "A", "B", true}, {"..", "A", "B", true}, {group, "A", "", true}} {
		if _, err := c.selectMihomoNode(t.Context(), a, nil); err == nil {
			t.Fatal("invalid selection accepted", a)
		}
	}
	change := mihomoNodeChange{Group: group, Current: "A", Node: "B", Confirm: true}
	if _, err := c.selectMihomoNode(t.Context(), change, &netAutoRule{Group: group}); err == nil {
		t.Fatal("overrode automatic policy")
	}
	if _, err := c.selectMihomoNode(t.Context(), mihomoNodeChange{group, "A", "A", true}, nil); err != nil || writes.Load() != 0 {
		t.Fatal("unexpected write", err)
	}
	v, err := c.selectMihomoNode(t.Context(), change, &netAutoRule{Group: "other"})
	if err != nil || v.AutoGroup != "other" || v.Groups[0].Current != "B" || writes.Load() != 1 {
		t.Fatal(err, v)
	}
	change.Current = "B"
	change.Node = "自动"
	if v, err = c.selectMihomoNode(t.Context(), change, nil); err != nil || v.Groups[0].Current != "自动" {
		t.Fatal(err, v)
	}
	ignore.Store(true)
	change.Current = "自动"
	change.Node = "DIRECT"
	if _, err := c.selectMihomoNode(t.Context(), change, nil); err == nil || writes.Load() != 3 {
		t.Fatal("a successful PUT without a changed selection was accepted")
	}
}

func TestMihomoGroupProvider(t *testing.T) {
	var probes atomic.Int32
	c := mihomoGroupFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/proxies":
			io.WriteString(w, `{"proxies":{"Main":{"type":"Selector","now":"HK/1","all":["HK/1","duplicate","missing","DIRECT"]},"DIRECT":{"type":"DIRECT"}}}`)
		case "/providers/proxies":
			io.WriteString(w, `{"providers":{"private/source":{"proxies":[{"name":"HK/1","type":"VLESS","history":[{"delay":38}]},{"name":"duplicate","type":"HTTP"},{"name":"extra","type":"HTTP"}]},"other":{"proxies":[{"name":"duplicate","type":"VMess"}]}}}`)
		case "/providers/proxies/private%2Fsource/HK%2F1/healthcheck":
			if r.Method != "GET" || r.URL.Query().Get("url") != netTargets[0].URL || r.URL.Query().Get("expected") != "200-299/401" {
				t.Error("changed target", r.URL)
			}
			probes.Add(1)
			io.WriteString(w, `{"delay":41}`)
		default:
			t.Error("unexpected controller path", r.URL)
		}
	})
	v, err := c.mihomoGroups(t.Context())
	if err != nil || v.Warning == "" || len(v.Nodes) != 4 || v.Nodes["HK/1"].Delay != 38 || !v.Nodes["HK/1"].Testable || v.Nodes["duplicate"].Testable || v.Nodes["missing"].Testable {
		t.Fatal(v, err)
	}
	raw, _ := json.Marshal(v)
	if strings.Contains(string(raw), "private/") || strings.Contains(string(raw), "extra") {
		t.Fatal("provider details leaked")
	}
	req := mihomoDelayCheck{"Main", "openai", []string{"HK/1"}}
	rows, err := c.measureMihomoNodes(t.Context(), req)
	if err != nil || len(rows) != 1 || !rows[0].OK || rows[0].MS != 41 || probes.Load() != 1 {
		t.Fatal(rows, err)
	}
}

func TestMihomoGroupMeasure(t *testing.T) {
	var active, peaks, checks atomic.Int32
	names := make([]string, mihomoDelayBatch)
	proxies := map[string]any{"DIRECT": map[string]string{"type": "Direct"}, "foreign": map[string]string{"type": "HTTP"}}
	for i := range names {
		names[i] = fmt.Sprintf("Node %02d", i)
		proxies[names[i]] = map[string]string{"type": "VLESS"}
	}
	proxies["G"] = map[string]any{"type": "URLTest", "all": append(slices.Clone(names), "DIRECT")}
	payload, _ := json.Marshal(map[string]any{"proxies": proxies})
	c := mihomoGroupFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/proxies" {
			w.Write(payload)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/proxies/Node ") || !strings.HasSuffix(r.URL.Path, "/delay") || r.URL.Query().Get("url") != "https://api.github.com/" || r.Method != "GET" {
			t.Errorf("unexpected test %s", r.URL)
			return
		}
		checks.Add(1)
		n := active.Add(1)
		defer active.Add(-1)
		for peak := peaks.Load(); n > peak && !peaks.CompareAndSwap(peak, n); peak = peaks.Load() {
		}
		time.Sleep(12 * time.Millisecond)
		switch {
		case strings.Contains(r.URL.Path, "00"):
			http.Error(w, "private-upstream", 503)
		case strings.Contains(r.URL.Path, "01"):
			io.WriteString(w, `{"delay":0}`)
		default:
			io.WriteString(w, `{"delay":100}`)
		}
	})
	ctx := t.Context()
	for _, a := range []mihomoDelayCheck{
		{"G", "https://private.invalid", names[:1]}, {"wrong", "github", names[:2]}, {"G", "github", []string{"DIRECT"}}, {"G", "github", []string{"foreign"}}, {"G", "github", nil}, {"G", "github", []string{names[2], names[2]}}, {"G", "github", append(slices.Clone(names), "foreign")},
	} {
		if _, err := c.measureMihomoNodes(ctx, a); err == nil {
			t.Fatal("accepted invalid measurement", a)
		}
	}
	if checks.Load() != 0 {
		t.Fatal("invalid request caused a probe")
	}
	rows, err := c.measureMihomoNodes(ctx, mihomoDelayCheck{"G", "github", names})
	if err != nil || len(rows) != len(names) || checks.Load() != mihomoDelayBatch || peaks.Load() > 4 || peaks.Load() == 0 {
		t.Fatal(err, checks.Load(), peaks.Load())
	}
	for i, r := range rows {
		if r.Node != names[i] || r.OK != (i > 1) || strings.Contains(r.Detail, "private-upstream") || r.Target != "github" || r.Group != "G" {
			t.Error("invalid result", r)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.measureMihomoNodes(cancelled, mihomoDelayCheck{"G", "github", names}); err == nil {
		t.Error("cancellation ignored")
	}
}

func BenchmarkMihomoGroupProjection(b *testing.B) {
	proxies := make(map[string]mihomoProxy)
	names := make([]string, 1000)
	for i := range names {
		names[i] = fmt.Sprintf("Server %04d", i)
		proxies[names[i]] = mihomoProxy{Type: "VLESS", History: []struct{ Delay int }{{25}, {30}, {44}}}
	}
	for i := range 24 {
		proxies[fmt.Sprintf("Group %02d", i)] = mihomoProxy{Type: "Selector", Now: names[i], All: names}
	}
	b.ReportAllocs()
	for b.Loop() {
		out, _ := projectMihomoGroups(proxies)
		if len(out.Groups) != 24 || len(out.Nodes) != 1000 {
			b.Fatal("unexpected projection")
		}
	}
}
