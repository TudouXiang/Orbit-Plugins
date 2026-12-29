package orbit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

const tailStatusFixture = `{
 "BackendState":"Running","Version":"1.98","HaveNodeKey":true,
 "AuthURL":"sensitive-auth","User":{"42":{"LoginName":"sensitive-login"}},
 "Self":{"ID":"self","UserID":42,"HostName":"laptop","DNSName":"laptop.example.ts.net.","Online":true,"OS":"windows","TailscaleIPs":["fd7a:115c:a1e0::1","100.64.1.1"]},
 "Peer":{
   "sensitive-public-key":{"ID":"node1","UserID":42,"HostName":"router","OS":"linux","Online":true,"Active":true,"CurAddr":"sensitive-endpoint","Relay":"nyc","TailscaleIPs":["100.64.1.2"],"ExitNodeOption":true,"RxBytes":12,"TxBytes":34},
   "other":{"ID":"node2","HostName":"desktop","Online":true,"Active":true,"Relay":"sea","TailscaleIPs":["100.64.1.3"]},
   "away":{"ID":"node3","HostName":"away","Online":false,"TailscaleIPs":["100.64.1.4"],"ExitNodeOption":true}
 }
}`
const tailPrefsFixture = `{"RouteAll":false,"ShieldsUp":false,"CorpDNS":true,"ExitNodeID":"","ExitNodeAllowLANAccess":false,"Config":{"PrivateNodeKey":"sensitive-secret"},"AdvertiseRoutes":["10.1.0.0/16"]}`

func tailControlRequest(t *testing.T, s *Server, raw string, remote bool, want int) tailControlView {
	t.Helper()
	method := "GET"
	if raw != "" {
		method = "POST"
	}
	req := httptest.NewRequest(method, "/api/tailscale", strings.NewReader(raw))
	req.Host = "127.0.0.1:9780"
	req.Header.Set("X-Orbit", "1")
	req.Header.Set("X-Orbit-Key", s.operator)
	if remote {
		req = req.WithContext(context.WithValue(req.Context(), ownerKey{}, true))
	}
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, req)
	if w.Code != want || strings.Contains(w.Body.String(), "sensitive-") {
		t.Fatalf("%s: got %d, want %d, response %s", raw, w.Code, want, w.Body.String())
	}
	var v tailControlView
	if want == 200 && json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatal("invalid response")
	}
	return v
}

func TestTailControlStatus(t *testing.T) {
	s := sampleHub(t)
	var calls atomic.Int32
	s.tailControl.run = func(args ...string) ([]byte, error) {
		calls.Add(1)
		switch strings.Join(args, " ") {
		case "status --json":
			return []byte(tailStatusFixture), nil
		case "debug prefs":
			return []byte(strings.Replace(tailPrefsFixture, `"ExitNodeID":""`, `"ExitNodeID":"node3"`, 1)), nil
		default:
			t.Errorf("unexpected command %q", args)
			return nil, errors.New("unexpected")
		}
	}
	v := tailControlRequest(t, s, "", false, 200)
	if !v.Online || v.Remote || !v.PrefsKnown || !v.AcceptDNS || v.AdvertiseExit || v.Name != "laptop" || v.DNS != "laptop.example.ts.net" || v.IP != "100.64.1.1" || v.IPv6 != "fd7a:115c:a1e0::1" || v.ExitNode != "100.64.1.4" || len(v.Peers) != 3 {
		t.Fatal(v)
	}
	if v.Peers[0].Connection != "relay" || v.Peers[0].Relay != "sea" || v.Peers[1].Connection != "direct" || v.Peers[1].Relay != "" || v.Peers[1].RxBytes != 12 || v.Peers[1].TxBytes != 34 || !v.Peers[1].ExitNodeOption || v.Peers[2].Online {
		t.Fatal(v.Peers)
	}
	expires := s.tailControl.expires
	if remote := tailControlRequest(t, s, "", true, 200); !remote.Remote || calls.Load() != 2 || !s.tailControl.expires.Equal(expires) {
		t.Fatal("cache must expire and keep per-request authorization")
	}
}

func TestTailControlActions(t *testing.T) {
	stopped := strings.Replace(tailStatusFixture, "Running", "Stopped", 1)
	via := strings.Replace(tailPrefsFixture, `"ExitNodeID":""`, `"ExitNodeID":"node1"`, 1)
	lan := strings.Replace(via, `"ExitNodeAllowLANAccess":false`, `"ExitNodeAllowLANAccess":true`, 1)
	for _, tc := range []struct {
		body          string
		before, after string
		from, to      string
		args          []string
	}{
		{`{"action":"connect"}`, stopped, tailStatusFixture, tailPrefsFixture, tailPrefsFixture, []string{"up"}},
		{`{"action":"disconnect","confirm":true}`, tailStatusFixture, stopped, tailPrefsFixture, tailPrefsFixture, []string{"down"}},
		{`{"action":"exit-node","node":"100.64.1.2"}`, "", "", tailPrefsFixture, via, []string{"set", "--exit-node=100.64.1.2"}},
		{`{"action":"exit-node","node":""}`, "", "", lan, tailPrefsFixture, []string{"set", "--exit-node=", "--exit-node-allow-lan-access=false"}},
		{`{"action":"allow-lan","enabled":true}`, "", "", via, lan, []string{"set", "--exit-node-allow-lan-access=true"}},
		{`{"action":"accept-dns","enabled":false}`, "", "", tailPrefsFixture, strings.Replace(tailPrefsFixture, `"CorpDNS":true`, `"CorpDNS":false`, 1), []string{"set", "--accept-dns=false"}},
		{`{"action":"accept-routes","enabled":true}`, "", "", tailPrefsFixture, strings.Replace(tailPrefsFixture, `"RouteAll":false`, `"RouteAll":true`, 1), []string{"set", "--accept-routes=true"}},
		{`{"action":"shields-up","enabled":true,"confirm":true}`, "", "", tailPrefsFixture, strings.Replace(tailPrefsFixture, `"ShieldsUp":false`, `"ShieldsUp":true`, 1), []string{"set", "--shields-up=true"}},
		{`{"action":"advertise-exit","enabled":true,"confirm":true}`, "", "", tailPrefsFixture, strings.Replace(tailPrefsFixture, "10.1.0.0/16", "::/0", 1), []string{"set", "--advertise-exit-node=true"}},
	} {
		t.Run(tc.args[len(tc.args)-1], func(t *testing.T) {
			s := sampleHub(t)
			if tc.before == "" {
				tc.before, tc.after = tailStatusFixture, tailStatusFixture
			}
			status, prefs := tc.before, tc.from
			var commands int
			s.tailControl.run = func(args ...string) ([]byte, error) {
				switch strings.Join(args, " ") {
				case "status --json":
					return []byte(status), nil
				case "debug prefs":
					return []byte(prefs), nil
				default:
					commands++
					if !slices.Equal(args, tc.args) {
						t.Fatalf("got %q want %q", args, tc.args)
					}
					status, prefs = tc.after, tc.to
					return nil, nil
				}
			}
			s.states.body = &snapshot{}
			v := tailControlRequest(t, s, tc.body, false, 200)
			if v.CanConnect != (tc.args[0] == "down") {
				t.Fatal("unexpected reconnect capability")
			}
			if commands != 1 || s.states.body != nil {
				t.Fatal("write count or cache invalidation")
			}
		})
	}
}

func TestTailControlGuards(t *testing.T) {
	s := sampleHub(t)
	var calls atomic.Int32
	status, prefs := tailStatusFixture, tailPrefsFixture
	s.tailControl.run = func(args ...string) ([]byte, error) {
		calls.Add(1)
		switch strings.Join(args, " ") {
		case "status --json":
			return []byte(status), nil
		case "debug prefs":
			return []byte(prefs), nil
		}
		t.Errorf("unexpected mutation %q", args)
		return nil, errors.New("sensitive-error")
	}
	req := httptest.NewRequest("GET", "http://127.0.0.1:9780/api/tailscale", nil)
	req.Header.Set("X-Orbit", "1")
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, req)
	if w.Code != 403 {
		t.Fatal("operator required")
	}
	for _, raw := range []string{
		`{"action":"disconnect"}`, `{"action":"advertise-exit","enabled":true}`, `{"action":"shields-up","enabled":true}`,
		`{"action":"accept-routes"}`, `{"action":"exit-node"}`, `{"action":"exit-node","node":"--reset"}`,
		`{"action":"accept-dns","enabled":false,"extra":"--ssh"}`, `{"action":"logout"}`, `{"action":"connect"}{}`,
	} {
		tailControlRequest(t, s, raw, false, 400)
	}
	tailControlRequest(t, s, `{"action":"disconnect","confirm":true}`, true, 400)
	tailControlRequest(t, s, `{"action":"shields-up","enabled":true,"confirm":true}`, true, 400)
	if calls.Load() != 0 {
		t.Fatal("invalid operation ran the CLI")
	}
	for _, raw := range []string{
		`{"action":"exit-node","node":"100.64.1.3"}`, `{"action":"exit-node","node":"100.64.1.4"}`, `{"action":"exit-node","node":"100.64.1.5"}`,
		`{"action":"connect"}`, `{"action":"allow-lan","enabled":true}`,
	} {
		tailControlRequest(t, s, raw, false, 409)
	}
	prefs = `{}`
	tailControlRequest(t, s, `{"action":"accept-routes","enabled":true}`, false, 409)
	v := tailControlRequest(t, s, "", false, 200)
	if v.Warning == "" || v.PrefsKnown || len(v.Peers) != 3 {
		t.Fatal("missing preferences must be read-only")
	}
	status = strings.Replace(strings.Replace(tailStatusFixture, "Running", "Stopped", 1), `"HaveNodeKey":true`, `"HaveNodeKey":false`, 1)
	tailControlRequest(t, s, `{"action":"connect"}`, false, 409)
	pluginCall(t, s, "/toggle", `{"id":"tailnet","enabled":false}`, true, 200)
	tailControlRequest(t, s, "", false, 403)
}

func TestTailControlFailures(t *testing.T) {
	s := sampleHub(t)
	status := tailStatusFixture
	prefs := strings.Replace(tailPrefsFixture, `"ExitNodeID":""`, `"ExitNodeID":"sensitive-gone"`, 1)
	var commandErr error
	s.tailControl.run = func(args ...string) ([]byte, error) {
		switch strings.Join(args, " ") {
		case "status --json":
			return []byte(status), nil
		case "debug prefs":
			return []byte(prefs), nil
		default:
			return []byte("sensitive-output"), commandErr
		}
	}
	if v := tailControlRequest(t, s, "", false, 200); !v.ExitUnknown || v.Warning == "" {
		t.Fatal("lost unavailable exit")
	}
	tailControlRequest(t, s, `{"action":"advertise-exit","enabled":true,"confirm":true}`, false, 409)
	tailControlRequest(t, s, `{"action":"accept-dns","enabled":false}`, false, 502) // Exit 0 without applying.
	commandErr = errors.New("sensitive-error")
	tailControlRequest(t, s, `{"action":"exit-node","node":""}`, false, 502)
	status = "sensitive-malformed-json"
	tailControlRequest(t, s, "", false, 503)
}
