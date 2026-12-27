package orbit

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Use the actual Orbit router and a disposable loopback controller. No calls
// to an installed proxy, the Verge pipe or any external probe targets.
type mihomoPanelFixture struct {
	s      *Server
	h      http.Handler
	source string
}

const mihomoAPITestSecret = "fixture-controller-secret"

func newMihomoPanelFixture(t *testing.T, upstream http.HandlerFunc) *mihomoPanelFixture {
	t.Helper()
	core := httptest.NewServer(upstream)
	t.Cleanup(core.Close)
	s := testNetServer(t)
	if err := s.network.save(netData{Controller: netController{Port: core.Listener.Addr().(*net.TCPAddr).Port, Secret: mihomoAPITestSecret}}); err != nil {
		t.Fatal(err)
	}
	f := &mihomoPanelFixture{s: s, h: s.handler()}
	f.source = f.readSource(t)
	return f
}

func (f *mihomoPanelFixture) request(method, path, body string, operator bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://127.0.0.1:9780/api/mihomo"+path, strings.NewReader(body))
	r.Header.Set("X-Orbit", "1")
	if operator {
		r.Header.Set("X-Orbit-Key", f.s.operator)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}

func (f *mihomoPanelFixture) readSource(t *testing.T) string {
	t.Helper()
	w := f.request("GET", "", "", true)
	var panel struct {
		Source    string
		HasSecret bool
		Port      int
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &panel) != nil || panel.Source == "" || !panel.HasSecret || !validPort(panel.Port) || strings.Contains(w.Body.String(), mihomoAPITestSecret) {
		t.Fatal("invalid controller summary", w.Code, w.Body)
	}
	return panel.Source
}

func (f *mihomoPanelFixture) call(t *testing.T, path, body string, want int) string {
	t.Helper()
	method := "GET"
	if body != "" {
		method = "POST"
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	w := f.request(method, path+sep+"source="+url.QueryEscape(f.source), body, true)
	text := w.Body.String()
	if w.Code != want || strings.Contains(text, mihomoAPITestSecret) || strings.Contains(text, "sensitive-upstream") {
		t.Fatalf("%s %s response %d (expected %d): %s", method, path, w.Code, want, text)
	}
	if want == 200 && (!json.Valid(w.Body.Bytes()) || w.Header().Get("Cache-Control") != "no-store") {
		t.Fatal("response not private JSON", w.Header())
	}
	return text
}

func TestMihomoAPIGates(t *testing.T) {
	var upstream atomic.Int32
	f := newMihomoPanelFixture(t, func(w http.ResponseWriter, r *http.Request) {
		upstream.Add(1)
		http.Error(w, "sensitive-upstream", 500)
	})
	for _, path := range []string{"", "/config", "/providers", "/version", "/connections", "/rules", "/groups", "/totals", "/select", "/delay", "/close"} {
		for _, method := range []string{"GET", "POST"} {
			if w := f.request(method, path+"?source="+f.source, "{}", false); w.Code != 403 {
				t.Fatal(method, path, w.Code)
			}
		}
	}
	if w := f.request("DELETE", "/connections?source="+f.source, "", true); w.Code != 405 {
		t.Fatal("arbitrary method accepted", w.Code)
	}
	if w := f.request("GET", "/groups", "", true); w.Code != 409 {
		t.Fatal("missing source", w.Code)
	}
	f.call(t, "/not-a-route", "", 404)
	f.call(t, "/close", `{"id":"bad","confirm":false}`, 400)
	f.call(t, "/close", `{"id":"","confirm":true}`, 400)
	f.call(t, "/close", `{"id":"12345678-abcd-abcd-abcd-000000000000","confirm":true,"all":true}`, 400)
	f.call(t, "/delay", `{"target":"https://invalid","group":"G","nodes":["A"]}`, 400)
	f.call(t, "/providers", `{"kind":"../proxies","name":"G","confirm":true}`, 400)
	f.s.network.op.Lock()
	w := f.request("POST", "/config?source="+f.source, "{}", true)
	f.s.network.op.Unlock()
	if w.Code != 409 {
		t.Fatalf("concurrent network write: %d", w.Code)
	}
	f.s.network.readOnly = true
	f.call(t, "/close", `{"id":"12345678-abcd-abcd-abcd-000000000000","confirm":true}`, 403)
	f.s.network.readOnly = false
	pluginCall(t, f.s, "/toggle", `{"id":"mihomo","enabled":false}`, true, 200)
	if w := f.request("GET", "", "", true); w.Code != 403 {
		t.Fatal("disabled plugin advertised")
	}
	f.call(t, "/config", "", 403)
	f.call(t, "/providers", "{}", 403)
	pluginCall(t, f.s, "/toggle", `{"id":"mihomo","enabled":true}`, true, 200)
	if err := f.s.network.save(netData{}); err != nil {
		t.Fatal(err)
	}
	f.call(t, "/version", "", 409)
	if upstream.Load() != 0 {
		t.Fatal("rejected requests reached controller")
	}
}

func TestMihomoAPISourceAndCache(t *testing.T) {
	var hits atomic.Int32
	f := newMihomoPanelFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/version" {
			t.Error("unexpected request", r.Method, r.URL)
			return
		}
		n := hits.Add(1)
		secret := mihomoAPITestSecret
		if n > 2 {
			secret += "2"
		}
		if r.Header.Get("Authorization") != "Bearer "+secret || r.Header.Get("X-Orbit-Key") != "" {
			t.Error("unexpected headers")
		}
		fmt.Fprintf(w, `{"version":"v%d","secret":"sensitive-upstream"}`, n)
	})
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			w := f.request("GET", "/version?source="+f.source, "", true)
			if w.Code != 200 || w.Body.String() != `{"version":"v1"}` {
				t.Error("inconsistent cache", w.Code, w.Body)
			}
		})
	}
	wg.Wait()
	if hits.Load() != 1 {
		t.Fatal("did not coalesce concurrent reads", hits.Load())
	}
	if v := f.call(t, "/version?fresh=1", "", 200); !strings.Contains(v, "v2") {
		t.Fatal(v)
	}
	next, _ := f.s.network.snapshot()
	next.Controller.Secret += "2"
	if err := f.s.network.save(next); err != nil {
		t.Fatal(err)
	}
	f.call(t, "/version", "", 409)
	f.call(t, "/config", "{}", 409)
	generation := f.readSource(t)
	if generation == f.source {
		t.Fatal("same port with changed credential reused source")
	}
	f.source = generation
	if v := f.call(t, "/version", "", 200); !strings.Contains(v, "v3") || hits.Load() != 3 {
		t.Fatal("stale version", v)
	}
}

func TestMihomoAPIProviders(t *testing.T) {
	const subscription = "线路/A + 1"
	var writes, reads, rules, groups atomic.Int32
	f := newMihomoPanelFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+mihomoAPITestSecret {
			t.Error("missing controller authorization")
		}
		switch r.Method + " " + r.URL.EscapedPath() {
		case "GET /providers/proxies":
			reads.Add(1)
			io.WriteString(w, `{"providers":{
				"线路/A + 1":{"vehicleType":"HTTP","updatedAt":"2026-01-01T00:00:00Z","proxies":[{"name":"sensitive-upstream"},{"type":"VLESS"}],"url":"sensitive-upstream","subscriptionInfo":{"token":"sensitive-upstream"}},
				"local":{"vehicleType":"File","proxies":[]},
				"compat":{"vehicleType":"Compatible"},"..":{"vehicleType":"HTTP"}}}`)
		case "GET /providers/rules":
			io.WriteString(w, `{"providers":{"rules-A":{"vehicleType":"HTTP","ruleCount":157,"path":"sensitive-upstream"}}}`)
		case "GET /rules":
			rules.Add(1)
			io.WriteString(w, `{"rules":[]}`)
		case "GET /proxies":
			groups.Add(1)
			io.WriteString(w, `{"proxies":{}}`)
		case "PUT /providers/proxies/" + url.PathEscape(subscription), "PUT /providers/rules/rules-A":
			if r.ContentLength > 0 || r.URL.RawQuery != "" {
				t.Error("unexpected upstream update parameters")
			}
			writes.Add(1)
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Error("unexpected provider endpoint", r.Method, r.URL)
		}
	})
	var result struct {
		Items   []mihomoProvider
		Partial bool
	}
	if err := json.Unmarshal([]byte(f.call(t, "/providers", "", 200)), &result); err != nil || result.Partial || len(result.Items) != 3 {
		t.Fatal(result, err)
	}
	local, remote, rule := result.Items[0], result.Items[1], result.Items[2]
	if local.Name != "local" || local.Refreshable || remote.Kind != "proxies" || remote.Count != 2 || !remote.Refreshable || remote.Name != subscription || remote.Updated == "" || rule.Kind != "rules" || rule.Count != 157 || !rule.Refreshable {
		t.Fatal(result)
	}
	f.call(t, "/providers", "", 200)
	if reads.Load() != 1 {
		t.Fatal("provider cache missed")
	}
	for _, body := range []string{
		`{"kind":"proxies","name":"local","confirm":true}`,
		`{"kind":"proxies","name":"compat","confirm":true}`,
		`{"kind":"proxies","name":"missing","confirm":true}`,
		`{"kind":"rules","name":"rules-A","confirm":false}`,
	} {
		f.call(t, "/providers", body, 400)
	}
	if writes.Load() != 0 {
		t.Fatal("unapproved update")
	}
	f.call(t, "/groups", "", 200)
	f.call(t, "/rules", "", 200)
	f.call(t, "/providers", `{"kind":"proxies","name":"线路/A + 1","confirm":true}`, 200)
	f.call(t, "/providers", `{"kind":"rules","name":"rules-A","confirm":true}`, 200)
	before := reads.Load()
	f.call(t, "/providers", "", 200)
	f.call(t, "/groups", "", 200)
	f.call(t, "/rules", "", 200)
	if writes.Load() != 2 || reads.Load() != before+1 || rules.Load() != 2 || groups.Load() != 2 {
		t.Error("update did not refresh all dependent caches", writes.Load(), reads.Load(), rules.Load(), groups.Load())
	}
}

func TestMihomoAPIProviderFailures(t *testing.T) {
	var failRules atomic.Bool
	f := newMihomoPanelFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/providers/rules" && !failRules.Load() {
			io.WriteString(w, `{"providers":{}}`)
			return
		}
		http.Error(w, "sensitive-upstream", 503)
	})
	var v struct {
		Items   []mihomoProvider
		Partial bool
	}
	if err := json.Unmarshal([]byte(f.call(t, "/providers", "", 200)), &v); err != nil || !v.Partial || v.Items == nil || len(v.Items) > 0 {
		t.Fatal(v, err)
	}
	failRules.Store(true)
	f.call(t, "/providers?fresh=1", "", 503)
	failRules.Store(false)
	f.call(t, "/providers", "", 200)
}

func TestMihomoAPIRuntime(t *testing.T) {
	const id = "12345678-abcd-abcd-abcd-000000000000"
	var direct, closed atomic.Bool
	f := newMihomoPanelFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /configs":
			mode := "rule"
			if direct.Load() {
				mode = "direct"
			}
			fmt.Fprintf(w, `{"mode":%q,"mixed-port":7890,"secret":"sensitive-upstream"}`, mode)
		case "PATCH /configs":
			data, _ := io.ReadAll(r.Body)
			if string(data) != `{"mode":"direct"}` {
				t.Error("unrelated config submitted", string(data))
			}
			direct.Store(true)
			w.WriteHeader(204)
		case "GET /connections":
			rows := `[{"id":"` + id + `","metadata":{"host":"example.test","inboundUser":"sensitive-upstream"}}]`
			if closed.Load() {
				rows = "[]"
			}
			fmt.Fprintf(w, `{"uploadTotal":10,"downloadTotal":100,"connections":%s}`, rows)
		case "DELETE /connections/" + id:
			closed.Store(true)
			w.WriteHeader(204)
		default:
			t.Error("unexpected runtime endpoint", r.Method, r.URL.Path)
		}
	})
	var initial mihomoConfigView
	if err := json.Unmarshal([]byte(f.call(t, "/config", "", 200)), &initial); err != nil || initial.Values["mode"] != "rule" {
		t.Fatal(initial, err)
	}
	f.call(t, "/config", fmt.Sprintf(`{"revision":%q,"changes":{"mixed-port":9780},"confirm":true}`, initial.Revision), 400)
	change := fmt.Sprintf(`{"revision":%q,"changes":{"mode":"direct"}}`, initial.Revision)
	f.call(t, "/config", change, 200)
	if !strings.Contains(f.call(t, "/config", "", 200), `"mode":"direct"`) {
		t.Fatal("old configuration after write")
	}
	f.call(t, "/config", change, 400)
	if totals := f.call(t, "/totals", "", 200); !strings.Contains(totals, `"count":1`) || strings.Contains(totals, "example.test") {
		t.Fatal(totals)
	}
	if !strings.Contains(f.call(t, "/connections", "", 200), "example.test") {
		t.Fatal("missing detail")
	}
	f.call(t, "/close", `{"id":"`+id+`","confirm":true}`, 200)
	for _, path := range []string{"/totals", "/connections"} {
		if body := f.call(t, path, "", 200); !strings.Contains(body, `"count":0`) || strings.Contains(body, "example.test") {
			t.Fatal(body)
		}
	}
}

func TestMihomoAPISelectorAndPolicy(t *testing.T) {
	wait := make(chan struct{})
	release := sync.OnceFunc(func() { close(wait) })
	started := make(chan struct{})
	var reads atomic.Int32
	var selected atomic.Bool
	f := newMihomoPanelFixture(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /proxies":
			if reads.Add(1) == 1 {
				close(started)
				<-wait
			}
			name := "A"
			if selected.Load() {
				name = "B"
			}
			fmt.Fprintf(w, `{"proxies":{"G":{"type":"Selector","now":%q,"all":["A","B"]},"A":{"type":"VLESS"},"B":{"type":"VMess"}}}`, name)
		case "GET /proxies/B/delay":
			if r.URL.Query().Get("url") != "https://api.github.com/" {
				t.Error("probe URL changed")
			}
			io.WriteString(w, `{"delay":42}`)
		case "PUT /proxies/G":
			body, _ := io.ReadAll(r.Body)
			if string(body) != `{"name":"B"}` {
				t.Error("bad selection")
			}
			selected.Store(true)
			w.WriteHeader(204)
		default:
			t.Error("unexpected route", r.Method, r.URL)
		}
	})
	defer release()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- f.request("GET", "/groups?source="+f.source, "", true) }()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("missed first groups request")
	}
	next, _ := f.s.network.snapshot()
	next.Rule = &netAutoRule{Group: "G", Target: "github", Nodes: []string{"A", "B"}, Current: "A", LastCheck: time.Now().UnixMilli()}
	if err := f.s.network.save(next); err != nil {
		t.Fatal(err)
	}
	release()
	select {
	case w := <-done:
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"autoGroup":"G"`) {
			t.Fatal("old rule after cache invalidation", w.Code, w.Body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("superseded groups request stuck")
	}
	body := `{"group":"G","current":"A","node":"B","confirm":true}`
	f.call(t, "/select", body, 400)
	if selected.Load() {
		t.Fatal("automatic rule overridden")
	}
	next.Rule = nil
	if err := f.s.network.save(next); err != nil {
		t.Fatal(err)
	}
	if row := f.call(t, "/delay", `{"group":"G","nodes":["B"],"target":"github"}`, 200); !strings.Contains(row, `"ms":42`) {
		t.Fatal(row)
	}
	f.call(t, "/select", body, 200)
	if got := f.call(t, "/groups", "", 200); !strings.Contains(got, `"current":"B"`) || strings.Contains(got, "autoGroup") {
		t.Fatal(got)
	}
}
