package orbit

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestPluginAccountsValidate(t *testing.T) {
	yes, no := true, false
	listing := pluginAccountView{ID: "ntfy", Users: []pluginAccount{{Username: "alice", Admin: true}, {Username: "reader"}, {Username: "everyone"}}}
	for _, bad := range []pluginAccountRequest{
		{Action: "remove", Username: "alice", Confirm: true},
		{Action: "save", Username: "alice", Admin: &no},
		{Action: "remove", Username: "reader"},
		{Action: "remove", Username: "everyone", Confirm: true},
		{Action: "save", Username: "reader"},
		{Action: "save", Username: "-x", Password: rand.Text(), Admin: &yes},
		{Action: "save", Username: "bob", Password: "short", Admin: &no},
		{Action: "save", Username: "bob", Password: strings.Repeat("a", 73), Admin: &no},
		{Action: "save", Username: "bob", Password: strings.Repeat(" ", 12), Admin: &no},
		{Action: "access", Username: "alice", Topic: "news", Access: "read-only"},
		{Action: "access", Username: "reader", Topic: "--reset", Access: "deny"},
		{Action: "access", Username: "missing", Topic: "*", Access: "deny"},
		{Action: "access", Username: "everyone", Topic: "news/a", Access: "read-write"},
		{Action: "access", Username: "everyone", Topic: "*", Access: "all"},
	} {
		if _, err := bad.validate(listing); err == nil {
			t.Errorf("accepted invalid action %q on user %s", bad.Action, bad.Username)
		}
	}
	if _, err := (pluginAccountRequest{Username: "everyone", Action: "access", Topic: "news*", Access: "reset"}).validate(listing); err != nil {
		t.Fatal(err)
	}
}

func TestPluginAccountsNtfyList(t *testing.T) {
	listing := "user alice (role: admin, tier: none)\r\n- read-write access to all topics (admin role)\nuser tom (role: user, tier: none)\n- no access to topic one\n- read-only access to topic two*\nuser * (role: anonymous, tier: none)\n- no topic-specific permissions\n- no access to any (other) topics (server config)"
	users, err := parseNtfyAccounts(listing)
	if err != nil || len(users) != 3 || !users[0].Admin || users[2].Username != "everyone" || !slices.Equal(users[1].Rules, []topicRule{{"one", "deny"}, {"two*", "read-only"}}) {
		t.Fatal("bad ntfy user listing", err, users)
	}
	for _, bad := range []string{"", "new output format", listing + "\n- unsupported entry"} {
		if _, err := parseNtfyAccounts(bad); err == nil {
			t.Fatal("accepted unknown output")
		}
	}
}

func TestPluginAccountsAuthorization(t *testing.T) {
	s := runtimeFixture(t)
	s.operator = rand.Text()
	test := func(method, path, body string, auth bool, want int) {
		t.Helper()
		r := httptest.NewRequest(method, "/api/plugin-accounts"+path, strings.NewReader(body))
		if auth {
			r.Header.Set("X-Orbit-Key", s.operator)
		}
		w := httptest.NewRecorder()
		s.pluginAccountsAPI(w, r)
		if w.Code != want {
			t.Fatalf("got %d want %d", w.Code, want)
		}
	}
	test("GET", "", "", false, 403)
	test("POST", "", "{}", false, 403)
	test("DELETE", "", "", true, 405)
	test("POST", "", `{"command":"hello"}`, true, 400)
	test("POST", "", `{}`, true, 400)
	test("GET", "?port=0&managed=unknown", "", true, 400)
	port := accountFreePort(t)
	p, err := s.toolProgram("ntfy", port)
	if err != nil {
		t.Fatal(err)
	}
	s.config = Config{Services: []Service{{Port: port, Managed: "linked"}}, Programs: map[string]Program{"linked": p}}
	path := "?port=" + strconv.Itoa(port) + "&managed=linked"
	test("GET", path, "", true, 200)
	test("GET", path+"-stale", "", true, 400)
	s.processes.entries = map[int]*managedProcess{port: {status: ProcessStatus{State: "running"}}}
	test("GET", path, "", true, 200)
	test("POST", "", "{\"action\":\"save\",\"managed\":\"linked\",\"port\":"+strconv.Itoa(port)+"}", true, 400)
	s.processes.entries = nil
	cfg := filepath.Join(p.Dir, "server.yml")
	old := []byte("auth-file: private.db\n")
	if err = os.WriteFile(cfg, old, 0600); err != nil {
		t.Fatal(err)
	}
	test("GET", path, "", true, 400)
	if b, err := os.ReadFile(cfg); err != nil || !bytes.Equal(b, old) {
		t.Fatal("custom config changed")
	}
	if err = os.WriteFile(p.Executable, []byte("changed"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pluginAccounts(t.Context(), pluginAccountRequest{Port: port, Managed: "linked"}); err == nil || !strings.Contains(err.Error(), "登记记录") {
		t.Fatal("changed executable was not blocked", err)
	}
}

func accountFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// Use only an explicit trusted tool tree. No local accounts or services are
// touched. Exercise real CLI mutations and actual HTTP access after restart.
func TestPluginAccountsReal(t *testing.T) {
	bin := os.Getenv("ORBIT_TEST_TOOL_BIN")
	if !programPath(bin) {
		t.Skip("set ORBIT_TEST_TOOL_BIN to run native account checks")
	}
	for _, id := range []string{"filebrowser", "ntfy"} {
		t.Run(id, func(t *testing.T) {
			tmp := t.TempDir()
			s := &Server{file: filepath.Join(tmp, "services.json"), port: 9780, operator: rand.Text()}
			defer s.processes.Close()
			for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "ProgramData", "TMP", "TEMP"} {
				t.Setenv(key, tmp)
			}
			dest := filepath.Join(s.toolsRoot(), "bin", id)
			if err := os.CopyFS(dest, os.DirFS(filepath.Join(bin, id))); err != nil {
				t.Fatal(err)
			}
			port := accountFreePort(t)
			p, err := s.toolProgram(id, port)
			if err != nil || !strings.EqualFold(filepath.Dir(p.Executable), dest) {
				t.Fatal("test binary not isolated", err)
			}
			s.config = Config{Services: []Service{{Port: port, Managed: "linked"}}, Programs: map[string]Program{"linked": p}}
			adminPass, userPass, newPass := rand.Text(), rand.Text(), rand.Text()
			yes, no := true, false
			call := func(a pluginAccountRequest, want int) pluginAccountView {
				t.Helper()
				a.Managed = "linked"
				a.Port = port
				raw, _ := json.Marshal(a)
				method, path := "POST", "/api/plugin-accounts"
				if a.Action == "" {
					method = "GET"
					path += "?port=" + strconv.Itoa(port) + "&managed=linked"
				}
				r := httptest.NewRequest(method, path, bytes.NewReader(raw))
				r.Header.Set("X-Orbit-Key", s.operator)
				w := httptest.NewRecorder()
				s.pluginAccountsAPI(w, r)
				body := w.Body.String()
				for _, secret := range []string{adminPass, userPass, newPass, "$2a$", "$2b$", "password", tmp} {
					if strings.Contains(body, secret) {
						t.Fatal("account response leaked internal data")
					}
				}
				if w.Code != want {
					t.Fatalf("got %d want %d: %s", w.Code, want, body)
				}
				var view pluginAccountView
				if want == 200 {
					if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
						t.Fatal(err)
					}
				}
				return view
			}
			start := func() {
				t.Helper()
				if err := s.processes.Control(port, p, "start"); err != nil {
					t.Fatal(err)
				}
				deadline := time.Now().Add(10 * time.Second)
				for time.Now().Before(deadline) {
					c, e := net.DialTimeout("tcp4", serveLoopback(port), 150*time.Millisecond)
					if e == nil {
						c.Close()
						return
					}
					time.Sleep(80 * time.Millisecond)
				}
				t.Fatal("test server did not start")
			}
			stop := func() {
				t.Helper()
				if err := s.processes.Control(port, p, "stop"); err != nil {
					t.Fatal(err)
				}
			}
			client := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			access := func(path, username, password string, ok bool) string {
				t.Helper()
				payload := "test message"
				if id == "filebrowser" {
					b, _ := json.Marshal(map[string]string{"username": username, "password": password})
					payload = string(b)
				}
				req, _ := http.NewRequest("POST", "http://"+serveLoopback(port)+path, strings.NewReader(payload))
				if id == "filebrowser" {
					req.Header.Set("Content-Type", "application/json")
				} else if username != "" {
					req.SetBasicAuth(username, password)
				}
				res, e := client.Do(req)
				if e != nil {
					t.Fatal(e)
				}
				defer res.Body.Close()
				body, err := io.ReadAll(io.LimitReader(res.Body, 8192))
				if err != nil {
					t.Fatal(err)
				}
				if ok && (res.StatusCode < 200 || res.StatusCode >= 300) || !ok && (res.StatusCode != 401 && res.StatusCode != 403) {
					t.Errorf("%s %s expected allow=%v, status=%d", username, path, ok, res.StatusCode)
				}
				return string(body)
			}
			first := call(pluginAccountRequest{}, 200)
			if first.Notice == "" || len(first.Users) != 0 {
				t.Fatal("missing initialization notice")
			}
			if id == "filebrowser" {
				start()
				if !call(pluginAccountRequest{}, 200).Running {
					t.Fatal("running instance not detected")
				}
				stop()
			} else {
				call(pluginAccountRequest{Action: "save", Username: "reader", Password: userPass, Admin: &no}, 400)
			}
			call(pluginAccountRequest{Action: "save", Username: "admin", Password: adminPass, Admin: &yes}, 200)
			call(pluginAccountRequest{Action: "remove", Username: "admin", Confirm: true}, 400)
			call(pluginAccountRequest{Action: "save", Username: "reader", Password: userPass, Admin: &no, Permissions: &filePermissions{Download: true}}, 200)
			v := call(pluginAccountRequest{Action: "save", Username: "reader", Password: newPass, Admin: &no, Permissions: &filePermissions{Modify: true, Download: true}}, 200)
			call(pluginAccountRequest{Action: "save", Username: "reader", Admin: &no}, 200)
			if id == "ntfy" {
				call(pluginAccountRequest{Action: "access", Username: "everyone", Topic: "public", Access: "read-only"}, 200)
				call(pluginAccountRequest{Action: "access", Username: "everyone", Topic: "public", Access: "reset"}, 200)
				call(pluginAccountRequest{Action: "access", Username: "reader", Topic: "alerts*", Access: "write-only"}, 200)
			} else if !slices.ContainsFunc(v.Users, func(u pluginAccount) bool {
				return u.Username == "reader" && !u.Admin && u.Permissions.Modify && u.Permissions.Download && !u.Permissions.Delete
			}) {
				t.Fatal("File Browser permissions not applied")
			}
			start()
			if id == "filebrowser" {
				access("/api/login", "admin", adminPass, true)
				token := access("/api/login", "reader", newPass, true)
				access("/api/login", "reader", userPass, false)
				if err := os.WriteFile(filepath.Join(p.Dir, "files", "fixture.txt"), []byte("sample"), 0600); err != nil {
					t.Fatal(err)
				}
				for _, op := range []struct {
					method, path string
					want         int
				}{
					{"GET", "/api/raw/fixture.txt", 200},
					{"DELETE", "/api/resources/fixture.txt", 403},
				} {
					req, _ := http.NewRequest(op.method, "http://"+serveLoopback(port)+op.path, nil)
					req.Header.Set("X-Auth", token)
					res, err := client.Do(req)
					if err != nil {
						t.Fatal(err)
					}
					res.Body.Close()
					if res.StatusCode != op.want {
						t.Errorf("file access %s got %d want %d", op.method, res.StatusCode, op.want)
					}
				}
			} else {
				access("/alerts", "", "", false)
				access("/alerts", "reader", userPass, false)
				access("/alerts", "reader", newPass, true)
				access("/unrelated", "reader", newPass, false)
				access("/unrelated", "admin", adminPass, true)
			}
			stop()
			v = call(pluginAccountRequest{Action: "remove", Username: "reader", Confirm: true}, 200)
			if slices.ContainsFunc(v.Users, func(u pluginAccount) bool { return u.Username == "reader" }) {
				t.Fatal("user still present")
			}
		})
	}
}
