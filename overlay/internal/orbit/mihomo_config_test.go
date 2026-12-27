package orbit

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const mihomoTestParams = `{
 "mode":"Rule","log-level":"warning","ipv6":false,"allow-lan":false,"tcp-concurrent":true,
 "find-process-mode":"strict","sniffing":false,"mixed-port":7890,"socks-port":7891,"port":0,
 "redir-port":0,"tproxy-port":0,"unified-delay":false,"keep-alive-interval":30,
 "keep-alive-idle":45,"disable-keep-alive":false,"secret":"private-controller",
 "authentication":["alice:private-password"],"ss-config":"private-url","bind-address":"*",
 "tun":{"enable":true,"stack":"gVisor","auto-route":true,"auto-detect-interface":true,
 "device":"private-interface","dns-hijack":["private-dns"]},"tun.mtu":1234,
 "tuic-server":{"private-key":"private-key"}}`

func mihomoTestController(t *testing.T, handle http.HandlerFunc) netController {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer private-access" || r.URL.RequestURI() != "/configs" {
			t.Error("unexpected controller target or credentials")
			w.WriteHeader(403)
			return
		}
		if r.Method != "GET" && (r.Method != "PATCH" || r.Header.Get("Content-Type") != "application/json") {
			t.Error("unexpected write method or content type")
			w.WriteHeader(400)
			return
		}
		handle(w, r)
	}))
	t.Cleanup(srv.Close)
	return netController{Port: srv.Listener.Addr().(*net.TCPAddr).Port, Secret: "private-access"}
}

func mihomoConfigEdit(t *testing.T, v mihomoConfigView, changes string) mihomoConfigChange {
	t.Helper()
	var a mihomoConfigChange
	if err := json.Unmarshal([]byte(changes), &a.Changes); err != nil {
		t.Fatal(err)
	}
	a.Revision = v.Revision
	a.Confirm = true
	return a
}
func TestMihomoConfigProjection(t *testing.T) {
	var data map[string]json.RawMessage
	if err := json.Unmarshal([]byte(mihomoTestParams), &data); err != nil {
		t.Fatal(err)
	}
	c := netController{Port: 9090, Secret: "private-access"}
	view, err := c.configProjection(data)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(view)
	if strings.Contains(string(raw), "private-") || len(view.Values) != 22 || len(view.Editable) != 18 || !slices.IsSorted(view.Editable) {
		t.Fatal("invalid public projection")
	}
	expected := map[string]any{"mode": "rule", "tun.stack": "gvisor", "tun.strict-route": false, "tun.mtu": 0, "tun.enable": true, "ipv6": false, "port": 0, "socks-port": 7891, "mixed-port": 7890, "allow-lan": false}
	for k, v := range expected {
		if view.Values[k] != v {
			t.Errorf("missing or incorrect %s", k)
		}
	}
	for _, k := range []string{"unified-delay", "keep-alive-idle", "keep-alive-interval", "disable-keep-alive"} {
		if view.Values[k] == nil || slices.Contains(view.Editable, k) {
			t.Errorf("should only display %s", k)
		}
	}
	if changed, _ := (netController{Port: 9090, Secret: "new-key"}).configProjection(data); changed.Revision == view.Revision {
		t.Fatal("accepted a different controller")
	}
	data["authentication"] = json.RawMessage(`["rotated"]`)
	if same, _ := c.configProjection(data); same.Revision != view.Revision {
		t.Fatal("irrelevant fields invalidated the editor")
	}
	for _, invalid := range []string{`{}`, `{"mode":"secret"}`, `{"mode":false}`} {
		var input map[string]json.RawMessage
		_ = json.Unmarshal([]byte(invalid), &input)
		if _, err := c.configProjection(input); err == nil {
			t.Fatal("accepted invalid configuration")
		}
	}
	data["tun"] = json.RawMessage(`{"enable":false,"stack":"Mips","auto-route":false,"auto-detect-interface":false}`)
	if off, err := c.configProjection(data); err != nil || off.Values["tun.stack"] != "mips" || off.Values["tun.mtu"] != 0 || off.Values["tun.strict-route"] != false {
		t.Fatal("disabled Mips TUN configuration was dropped")
	}
	var old map[string]json.RawMessage
	_ = json.Unmarshal([]byte(`{"mode":"direct","tun":{"enable":false},"log-level":"private-key","port":-1,"ipv6":null,"sniffing":0}`), &old)
	partial, err := c.configProjection(old)
	if err != nil || len(partial.Values) != 2 || !slices.Equal(partial.Editable, []string{"mode", "tun.enable"}) {
		t.Fatalf("unexpected legacy fields %v", partial)
	}
}

func TestMihomoConfigChanges(t *testing.T) {
	var mu sync.Mutex
	var patches []string
	data := mihomoTestParams
	c := mihomoTestController(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.Method == "GET" {
			io.WriteString(w, data)
			return
		}
		body, _ := io.ReadAll(r.Body)
		patches = append(patches, string(body))
		data = strings.NewReplacer(`"mode":"Rule"`, `"mode":"global"`, `"stack":"gVisor"`, `"stack":"mixed"`, `"socks-port":7891`, `"socks-port":0`).Replace(data)
		w.WriteHeader(204)
	})
	initial, err := c.readMihomoConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	edit := mihomoConfigEdit(t, initial, `{"mode":"global","log-level":"warning","tun.stack":"mixed","socks-port":0}`)
	view, err := c.applyMihomoConfig(t.Context(), edit)
	if err != nil || view.Values["mode"] != "global" || view.Values["socks-port"] != 0 || view.Values["tun.enable"] != true || view.Values["tun.stack"] != "mixed" || view.Revision == initial.Revision {
		t.Fatalf("did not return the accepted settings: %v", err)
	}
	if _, err = c.applyMihomoConfig(t.Context(), edit); err == nil {
		t.Fatal("stale write accepted")
	}
	edit.Revision = view.Revision
	if _, err = c.applyMihomoConfig(t.Context(), edit); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(patches) != 1 || patches[0] != `{"mode":"global","socks-port":0,"tun":{"enable":true,"stack":"mixed"}}` {
		t.Fatal("expected just one differential write preserving TUN enable")
	}
}

func TestMihomoConfigValidation(t *testing.T) {
	c := mihomoTestController(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("unexpected write")
			w.WriteHeader(400)
			return
		}
		io.WriteString(w, mihomoTestParams)
	})
	initial, err := c.readMihomoConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range []string{
		`{}`, `{"mode":"script"}`, `{"port":65536}`, `{"port":-1}`, `{"port":0.1}`, `{"port":"7890"}`, `{"port":9780}`,
		`{"port":7891}`, `{"port":8989,"mixed-port":8989}`, fmt.Sprintf(`{"port":%d}`, c.Port),
		`{"allow-lan":1}`, `{"ipv6":"true"}`, `{"tcp-concurrent":null}`, `{"log-level":"trace"}`,
		`{"tun":{"enable":false}}`, `{"tun.mtu":900}`, `{"tun.mtu":65536}`, `{"tun.stack":"x"}`,
		`{"authentication":["other"]}`, `{"unified-delay":true}`, `{"keep-alive-interval":150}`,
		`{"secret":"new"}`, `{"external-controller":"0.0.0.0:9090"}`, `{"mode":"direct","path":"x"}`,
	} {
		if _, err := c.applyMihomoConfig(t.Context(), mihomoConfigEdit(t, initial, input)); err == nil {
			t.Error("accepted", input)
		}
	}
	for _, input := range []string{`{"port":6789}`, `{"allow-lan":true}`, `{"tun.enable":false}`, `{"tun.mtu":1500}`} {
		edit := mihomoConfigEdit(t, initial, input)
		edit.Confirm = false
		if _, err := c.applyMihomoConfig(t.Context(), edit); err == nil {
			t.Error("missing risk confirmation", input)
		}
	}
	edit := mihomoConfigEdit(t, initial, `{"mixed-port":9779}`)
	edit.managementPort = 9779
	if _, err := c.applyMihomoConfig(t.Context(), edit); err == nil {
		t.Error("allowed collision with Orbit")
	}
}

func TestMihomoConfigRollback(t *testing.T) {
	for i, tc := range []struct{ changes, actual, undo, want string }{
		{`{"mode":"global","ipv6":true}`, `{"mode":"global","ipv6":false,"log-level":"error"}`, `{"mode":"rule"}`, "已回退"},
		{`{"mixed-port":8010}`, `{"mode":"rule","mixed-port":0}`, `{"mixed-port":7890}`, "已回退"},
		{`{"sniffing":true}`, mihomoTestParams, "", "未生效"},
		{`{"mode":"global"}`, `{"mode":"direct"}`, "", "无法恢复"},
		{`{"tun.stack":"mixed"}`, `{"mode":"rule","tun":{"enable":false,"stack":"mixed"},"ipv6":false}`, `{"tun":{"enable":false,"stack":"gvisor"}}`, "tun.enable"},
	} {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			var mu sync.Mutex
			var writes []string
			curr := mihomoTestParams
			c := mihomoTestController(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				defer mu.Unlock()
				if r.Method == "GET" {
					io.WriteString(w, curr)
					return
				}
				body, _ := io.ReadAll(r.Body)
				writes = append(writes, string(body))
				if len(writes) == 1 {
					curr = tc.actual
				} else {
					curr = mihomoTestParams
				}
				w.WriteHeader(204)
			})
			v, err := c.readMihomoConfig(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			if _, err = c.applyMihomoConfig(t.Context(), mihomoConfigEdit(t, v, tc.changes)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatal("unexpected update result", err)
			}
			mu.Lock()
			defer mu.Unlock()
			if tc.undo == "" && len(writes) != 1 || tc.undo != "" && (len(writes) != 2 || writes[1] != tc.undo) {
				t.Fatal("unexpected rollback", writes)
			}
		})
	}
}

func TestMihomoConfigReadbackFailure(t *testing.T) {
	var mu sync.Mutex
	wrote := false
	c := mihomoTestController(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if wrote {
			w.WriteHeader(502)
			io.WriteString(w, "private-body")
			return
		}
		if r.Method == "PATCH" {
			wrote = true
			w.WriteHeader(204)
			return
		}
		io.WriteString(w, mihomoTestParams)
	})
	v, err := c.readMihomoConfig(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.applyMihomoConfig(t.Context(), mihomoConfigEdit(t, v, `{"mode":"global"}`)); err == nil || !strings.Contains(err.Error(), "回读") || strings.Contains(err.Error(), "private") {
		t.Fatal("unverified write or raw controller error escaped", err)
	}
}

func BenchmarkMihomoConfigProjection(b *testing.B) {
	var input map[string]json.RawMessage
	if err := json.Unmarshal([]byte(mihomoTestParams), &input); err != nil {
		b.Fatal(err)
	}
	c := netController{Port: 9090, Secret: "private-key"}
	orig := maps.Clone(input)
	b.ReportAllocs()
	for b.Loop() {
		if _, err := c.configProjection(input); err != nil {
			b.Fatal(err)
		}
	}
	for k, raw := range orig {
		if string(input[k]) != string(raw) {
			b.Fatal("projection mutated input")
		}
	}
}
