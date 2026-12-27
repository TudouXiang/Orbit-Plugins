package orbit

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestToolServices(t *testing.T) {
	s := &Server{file: filepath.Join(t.TempDir(), "test.json"), port: 9780, operator: "test"}
	// The Windows indexer can briefly keep the replaced config delete-pending.
	dir := filepath.Dir(s.file)
	t.Cleanup(func() {
		for wait := time.Millisecond; wait <= 256*time.Millisecond; wait *= 2 {
			if os.RemoveAll(dir) == nil {
				return
			}
			time.Sleep(wait)
		}
	})
	s.startApps()
	h := s.handler()
	api := func(a *toolRegistration, auth bool) *httptest.ResponseRecorder {
		method := "GET"
		if a != nil {
			method = "POST"
		}
		data, _ := json.Marshal(a)
		r := httptest.NewRequest(method, "/api/tool-services", bytes.NewReader(data))
		r.Host = "localhost:9780"
		r.Header.Set("X-Orbit", "1")
		if auth {
			r.Header.Set("X-Orbit-Key", "test")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if api(nil, false).Code != http.StatusForbidden {
		t.Fatal("executable paths exposed")
	}
	root := filepath.Join(s.toolsRoot(), "bin", "ntfy")
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, toolFilename("ntfy"))
	if err := os.WriteFile(path, []byte("unused fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	exe, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	a := &toolRegistration{ID: "ntfy", Port: port, Executable: exe, Confirm: true}
	if api(a, false).Code != 403 || api(a, true).Code != 400 {
		t.Fatal("permission/occupied check")
	}
	ln.Close()
	a.Confirm = false
	if api(a, true).Code != 400 {
		t.Fatal("no confirmation")
	}
	a.Confirm = true
	a.Executable = exe + ".untrusted"
	if api(a, true).Code != 400 {
		t.Fatal("substitution")
	}
	a.Executable = exe
	if w := api(a, true); w.Code != 200 {
		t.Fatal(w.Body.String())
	}
	cfg := s.currentConfig()
	svc := cfg.Services[0]
	if s.processes.Busy(svc.Port) || svc.Managed == "" || svc.Port != port || len(cfg.Mounts) > 0 {
		t.Fatal("registration should not start or share")
	}
	var links struct{ Links map[string][]int }
	if w := api(nil, true); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &links) != nil || len(links.Links["ntfy"]) != 1 || links.Links["ntfy"][0] != port {
		t.Fatal("binding missing")
	}
	if api(a, true).Code != 400 {
		t.Fatal("duplicate registration")
	}
	mismatch := svc
	mismatch.Port = port - 1
	if s.mutate(Action{Action: "save", Port: port, Previous: &svc, Service: mismatch, Privileged: true}) == nil {
		t.Fatal("template port changed without changing launcher")
	}
	mismatch = svc
	mismatch.Protocol = "https"
	if s.mutate(Action{Action: "save", Port: port, Previous: &svc, Service: mismatch, Privileged: true}) == nil {
		t.Fatal("template protocol changed")
	}
	modified := cfg.Programs[svc.Managed]
	modified.Args = []string{"changed"}
	if s.mutate(Action{Action: "save", Port: port, Previous: &svc, Service: svc, Program: &modified, Privileged: true}) == nil {
		t.Fatal("template arguments replaced")
	}
	unchanged := svc
	unchanged.Name = "Test"
	if err := s.mutate(Action{Action: "save", Port: port, Previous: &svc, Service: unchanged, Privileged: true}); err != nil {
		t.Fatal(err)
	}
	svc = unchanged
	enable := true
	startup := toolStartup{Port: svc.Port, Managed: svc.Managed, Enabled: &enable}
	if err := s.setToolStartup(startup); err != nil || !s.currentConfig().Programs[svc.Managed].WithOrbit {
		t.Fatal("startup registration", err)
	}
	copy := &Server{file: s.file, port: 9780}
	if err := copy.load(); err != nil || !copy.currentConfig().Programs[svc.Managed].WithOrbit {
		t.Fatal("startup setting not persisted")
	}
	startup.Port++
	if s.setToolStartup(startup) == nil {
		t.Fatal("stale instance accepted")
	}
	startup.Port--
	disabled := false
	if _, err := s.updatePlugins(pluginToggle{ID: "ntfy", Enabled: &disabled}); err != nil {
		t.Fatal(err)
	}
	if s.setToolStartup(startup) == nil {
		t.Fatal("disabled plugin startup accepted")
	}
	startup.Enabled = &disabled
	if err := s.setToolStartup(startup); err != nil || s.currentConfig().Programs[svc.Managed].WithOrbit {
		t.Fatal("cannot cancel startup")
	}
	if err := s.mutate(Action{Action: "start", Privileged: true, Service: svc, Port: port}); err == nil || err.Error() != "请先启用对应的工具插件" {
		t.Fatalf("disabled template %v", err)
	}
}

func TestBindingPermissions(t *testing.T) {
	s := Server{}
	svc := Service{Port: 6767, Name: "Paseo", Unit: localPaseo, Protocol: "http", Remote: 6767}
	c := Config{Services: []Service{svc}}
	if _, err := s.apply(Action{Action: "save", Service: svc, Port: 6767}, &c); err == nil {
		t.Fatal("unprivileged edit")
	}
	if _, err := s.apply(Action{Action: "save", Service: Service{Port: 7954, Name: "Wrong port", Unit: localPaseo, Protocol: "http", Remote: 7954}, Privileged: true}, &c); err == nil {
		t.Fatal("wrong adapter")
	}
	if validUnit("orbit-local:unknown") {
		t.Fatal("unknown adapter")
	}
}
