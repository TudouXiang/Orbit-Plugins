package orbit

import (
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
)

func testTailView(t *testing.T, status, prefs string) tailControlView {
	s := sampleHub(t)
	s.tailControl.run = func(args ...string) ([]byte, error) {
		if strings.Join(args, " ") == "status --json" {
			return []byte(status), nil
		}
		if strings.Join(args, " ") == "debug prefs" {
			return []byte(prefs), nil
		}
		return nil, errors.New("unexpected")
	}
	req := httptest.NewRequest("GET", "/api/tailscale", nil)
	req.Host = "127.0.0.1:9780"
	req.Header.Set("X-Orbit", "1")
	req.Header.Set("X-Orbit-Key", s.operator)
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, req)
	if w.Code != 200 || strings.Contains(w.Body.String(), "sensitive-") {
		t.Fatal(w.Code, w.Body.String())
	}
	var v tailControlView
	if json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatal("invalid response")
	}
	return v
}

func TestTailControlPathKinds(t *testing.T) {
	base, _ := json.Marshal(map[string]any{"BackendState": "Running", "User": map[string]any{"42": map[string]any{}}, "Self": map[string]any{"ID": "self", "UserID": 42, "HostName": "laptop", "DNSName": "laptop.example.ts.net.", "Online": true}, "Peer": map[string]any{"router": map[string]any{"ID": "router", "UserID": 42, "HostName": "router", "DNSName": "router.example.ts.net.", "Online": true, "Active": true, "CurAddr": "192.168.0.102:41641", "Relay": "hkg", "PeerRelay": ""}}})
	for _, tc := range []struct {
		name                                    string
		online, active                          bool
		cur, peerRelay, relay, kind, connection string
	}{
		{"lan", true, true, "192.168.0.102:41641", "", "hkg", "lan", "direct"},
		{"direct", true, true, "203.0.113.42:41641", "", "hkg", "direct", "direct"},
		{"peer-relay", true, true, "", "192.168.0.102:41641", "hkg", "peer-relay", "peer-relay"},
		{"derp", true, true, "", "", "hkg", "derp", "relay"},
		{"idle-home-derp", true, false, "", "", "hkg", "none", ""},
		{"offline", false, false, "192.168.0.102:41641", "", "hkg", "none", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var data map[string]any
			_ = json.Unmarshal(base, &data)
			peer := data["Peer"].(map[string]any)["router"].(map[string]any)
			peer["Online"], peer["Active"], peer["CurAddr"], peer["PeerRelay"], peer["Relay"] = tc.online, tc.active, tc.cur, tc.peerRelay, tc.relay
			out, _ := json.Marshal(data)
			v := testTailView(t, string(out), tailPrefsFixture)
			found := false
			for _, p := range v.Peers {
				if p.Name == "router" {
					found = true
					if p.PathKind != tc.kind || p.Connection != tc.connection || p.Connection == "relay" && p.Relay != tc.relay {
						t.Fatal(p.PathKind, p.Connection, p.Relay)
					}
				}
			}
			if !found {
				t.Fatal("missing peer")
			}
		})
	}
}

func TestTailControlPeerIdentityAndExitHealth(t *testing.T) {
	for _, tc := range []struct {
		name, change, relation string
	}{
		{"owner", `"HostName":"router",`, "owner"},
		{"shared", `"HostName":"router","UserID":7,"ShareeNode":true,`, "shared"},
		{"tagged", `"HostName":"router","Tags":["tag:server"],`, "tagged"},
		{"other", `"HostName":"router","UserID":43,`, "other"},
		{"expired", `"HostName":"router","Expired":true,"ShareeNode":true,`, "expired"},
		{"unknown", `"HostName":"router","UserID":0,`, "other"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status := strings.Replace(tailStatusFixture, `"HostName":"router",`, tc.change, 1)
			if tc.relation == "owner" {
				status = strings.Replace(status, `"ID":"node1",`, `"ID":"node1","UserID":42,`, 1)
			} else if tc.name == "shared" || tc.name == "expired" {
				status = strings.Replace(status, `"ID":"node1",`, `"ID":"node1","UserID":7,`, 1)
			} else if tc.name == "tagged" {
				status = strings.Replace(status, `"ID":"node1",`, `"ID":"node1","UserID":42,`, 1)
			} else if tc.name == "other" {
				status = strings.Replace(status, `"ID":"node1",`, `"ID":"node1","UserID":43,`, 1)
			} else {
				status = strings.Replace(status, `"ID":"node1",`, `"ID":"node1","UserID":0,`, 1)
			}
			v := testTailView(t, status, tailPrefsFixture)
			found := false
			for _, p := range v.Peers {
				if p.Name == "router" {
					found = true
					if p.Relation != tc.relation {
						t.Fatal(p.Relation, tc.relation)
					}
				}
			}
			if !found {
				t.Fatal("missing peer")
			}
		})
	}
	for _, tc := range []struct {
		name, status, prefs string
		offline             bool
	}{
		{"online", tailStatusFixture, strings.Replace(tailPrefsFixture, `"ExitNodeID":""`, `"ExitNodeID":"node1"`, 1), false},
		{"offline", tailStatusFixture, strings.Replace(tailPrefsFixture, `"ExitNodeID":""`, `"ExitNodeID":"node3"`, 1), true},
		{"expired", strings.Replace(tailStatusFixture, `"ID":"node3",`, `"ID":"node3","Expired":true,"Online":true,`, 1), strings.Replace(tailPrefsFixture, `"ExitNodeID":""`, `"ExitNodeID":"node3"`, 1), true},
		{"status-only", strings.Replace(tailStatusFixture, `"ID":"node1",`, `"ID":"node1","ExitNode":true,`, 1), tailPrefsFixture, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := testTailView(t, tc.status, tc.prefs)
			if v.ExitOffline != tc.offline {
				t.Fatal(v.ExitOffline, v.ExitNode, v.Warning)
			}
			if tc.offline && v.Warning == "" {
				t.Fatal("missing warning")
			}
		})
	}
}

func TestTailControlRejectsUnconfirmedOwnerIdentity(t *testing.T) {
	status := strings.Replace(tailStatusFixture, `"User":{"42":{"LoginName":"sensitive-login"}},`, `"User":{},`, 1)
	v := testTailView(t, status, tailPrefsFixture)
	for _, peer := range v.Peers {
		if peer.Name == "router" && peer.Relation != "other" {
			t.Fatal(peer.Relation, "owner identity must be confirmed before matching peers")
		}
	}
}
