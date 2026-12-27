package orbit

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func runtimeControllerFixture(t *testing.T, handler http.HandlerFunc) netController {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer local-test" {
			t.Error("missing controller credential")
		}
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	return netController{Port: server.Listener.Addr().(*net.TCPAddr).Port, Secret: "local-test"}
}

func TestMihomoRuntimeProjection(t *testing.T) {
	c := runtimeControllerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/connections" {
			t.Error("unexpected request", r.URL, r.Method)
		}
		io.WriteString(w, `{"uploadTotal": 9300, "downloadTotal": 300000, "memory": 80000000, "connections": [
          {"id":"90da8431-459f-4883-b37c-18856bf0868e","metadata":{"network":"tcp","host":"files.example","destinationIP":"198.51.100.22","destinationPort":"443","sourceIP":"192.0.2.92","processPath":"C:\\private\\desktop.exe","inboundUser":"secret"},"start":"2026-12-27T12:10:04+08:00","upload":42,"download":6800,"rule":"DomainSuffix","rulePayload":"secret","chains":["Tokyo, 1","Work"]},
          {"id":"580beb2a-2672-49f6-bc5b-e72183704b55","metadata":{"network":"udp","host":"https://private:secret@example.test/","process":"/private/core","destinationIP":"2001:db8::1","destinationPort":53},"start":"2026-12-27T04:11:09Z","chains":["https://secret","China"]},
          {"id":"aba42363-5695-46f7-be1a-d30ad4e21f24","metadata":{"network":"tcp","host":"","sniffHost":"api.example","destinationPort":400},"start":"2026-12-27T04:10:10Z"}
        ]}`)
	})
	v, err := c.mihomoOverview(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if v.At <= 0 || v.UploadTotal != 9300 || v.DownloadTotal != 300000 || v.Memory != 80000000 || v.Count != 3 || len(v.Connections) != 3 {
		t.Fatal("incorrect connection summary", v)
	}
	a, b, d := v.Connections[0], v.Connections[1], v.Connections[2]
	if a.Host != "2001:db8::1" || a.Network != "udp" || a.Port != 53 || a.Process != "core" || len(a.Chains) != 1 || b.Host != "api.example" || d.Host != "files.example" || d.Process != "desktop.exe" || d.Port != 443 || d.Rule != "DomainSuffix" || d.Download != 6800 || d.Upload != 42 || len(d.Chains) != 2 {
		t.Fatal("invalid projection", v)
	}
	body, err := json.Marshal(v)
	if err != nil || strings.Contains(string(body), "private") || strings.Contains(string(body), "secret") || strings.Contains(string(body), "192.0.2.92") || strings.Contains(string(body), "198.51.100.22") {
		t.Fatal("private fields escaped projection")
	}
	v, err = c.mihomoTotals(t.Context())
	if err != nil || v.Count != 3 || v.DownloadTotal != 300000 || v.Connections != nil {
		t.Fatal("summary retrieved metadata", v, err)
	}
	body, err = json.Marshal(v)
	if err != nil || strings.Contains(string(body), "connections") {
		t.Fatal("summary must not include the list")
	}
}

func TestMihomoRuntimeIdleAndInvalid(t *testing.T) {
	for _, fragment := range []string{"null", "[]", "[  ]", "{}", "false", "12"} {
		c := runtimeControllerFixture(t, func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `{"uploadTotal":0,"downloadTotal":0,"connections":%s}`, fragment)
		})
		v, err := c.mihomoOverview(t.Context())
		if fragment == "null" || strings.HasPrefix(fragment, "[") {
			if err != nil || v.Count != 0 || v.Connections == nil {
				t.Error("idle", v, err)
			}
		} else if err == nil {
			t.Error("accepted invalid connection list", fragment)
		}
	}
	for _, body := range []string{`{}`, `{"connections":[]}`, `{"downloadTotal":0,"uploadTotal":0}`, `{"uploadTotal":0,"downloadTotal":-1,"connections":[]}`} {
		c := runtimeControllerFixture(t, func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, body) })
		if _, err := c.mihomoTotals(t.Context()); err == nil {
			t.Error("accepted invalid metrics", body)
		}
		if _, err := c.mihomoRules(t.Context()); err == nil {
			t.Error("unrelated endpoint accepted")
		}
	}
}

func TestMihomoRuntimeCloseOne(t *testing.T) {
	const id = "00d06150-ef9e-4457-85aa-ed1ba4c355bb"
	var calls atomic.Int32
	c := runtimeControllerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.RequestURI() != "/connections/"+id || r.Method != "DELETE" {
			t.Errorf("unexpected deletion %s %s", r.Method, r.URL)
		}
		w.WriteHeader(204)
	})
	for _, bad := range []string{"", "/", "..", "../all", "%2e%2e", "*", id + "/..", id + "?all=1", id + "\n", id[:35] + "Z"} {
		if err := c.closeMihomoConnection(t.Context(), bad); err == nil {
			t.Error("invalid ID accepted", bad)
		}
	}
	if err := c.closeMihomoConnection(t.Context(), id); err != nil || calls.Load() != 1 {
		t.Fatal(err, calls.Load())
	}
}

func TestMihomoRuntimeRules(t *testing.T) {
	c := runtimeControllerFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.RequestURI() != "/rules" {
			t.Error("unexpected request")
		}
		io.WriteString(w, `{"rules":[{"type":"DomainSuffix","payload":"example.net","proxy":"Best","extra":{"hitCount":24,"disabled":true,"missAt":"secret"}},{"type":"ProcessPath","payload":"C:\\private\\worker.exe","proxy":"DIRECT"},{"type":"IN-USER","payload":"secret","proxy":"DIRECT"},{"type":"Match","payload":"","proxy":"DIRECT"}]}`)
	})
	v, err := c.mihomoRules(t.Context())
	if err != nil || v.Total != 4 || len(v.Rules) != 4 {
		t.Fatal(err, v)
	}
	if v.Rules[0].Hits != 24 || !v.Rules[0].Disabled || v.Rules[0].Payload != "example.net" || v.Rules[0].Proxy != "Best" || v.Rules[0].Index != 1 || v.Rules[1].Payload != "worker.exe" || v.Rules[2].Payload != "" || v.Rules[3].Index != 4 {
		t.Fatal(v)
	}
	buf, _ := json.Marshal(v)
	if strings.Contains(string(buf), "private") || strings.Contains(string(buf), "secret") {
		t.Fatal("exposed private metadata")
	}
	body := []byte("[" + strings.Repeat(`{"type":"Domain","proxy":"Rule","payload":"a,bc"},`, mihomoRuleLimit+1) + "{}]")
	var list mihomoRuleList
	if err := json.Unmarshal(body, &list); err != nil || list.Total != mihomoRuleLimit+2 || len(list.Rules) != mihomoRuleLimit {
		t.Fatal(err, list.Total, len(list.Rules))
	}
}

func sampleMihomoTracks(n int) []byte {
	var b strings.Builder
	b.WriteByte('[')
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `{"id":"00d06150-ef9e-4457-85aa-%012x","metadata":{"network":"tcp","host":"host.example","destinationPort":"443","process":"desktop.exe","sourceIP":"198.51.100.125"},"start":"%s","chains":["Server 1,2","selector"],"download":200,"upload":1}`, i, time.Unix(int64(i), 0).UTC().Format(time.RFC3339))
	}
	b.WriteByte(']')
	return []byte(b.String())
}

func TestMihomoRuntimeLimit(t *testing.T) {
	const n = 3*mihomoConnectionLimit + 7
	body := sampleMihomoTracks(n)
	v := mihomoTracks{details: true}
	if err := json.Unmarshal(body, &v); err != nil {
		t.Fatal(err)
	}
	if v.count != n || len(v.rows) != mihomoConnectionLimit || v.rows[0].Start.Unix() != n-1 || v.rows[len(v.rows)-1].Start.Unix() != n-mihomoConnectionLimit {
		t.Fatal("newest connection limit", v.count, len(v.rows))
	}
}

func BenchmarkMihomoRuntime(b *testing.B) {
	data := sampleMihomoTracks(500)
	for _, details := range []bool{true, false} {
		name := "graph"
		if details {
			name = "connections"
		}
		b.Run(name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				v := mihomoTracks{details: details}
				if err := json.Unmarshal(data, &v); err != nil || v.count != 500 {
					b.Fatal(err)
				}
			}
		})
	}
}
