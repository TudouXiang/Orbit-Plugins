package orbit

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

func checkToolListeners(t *testing.T, pid uint32, port int) bool {
	t.Helper()
	if pid == 0 {
		return false
	}
	pids := map[uint32]bool{pid: true}
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(snap)
	var p syscall.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	for err := syscall.Process32First(snap, &p); err == nil; err = syscall.Process32Next(snap, &p) {
		if pids[p.ParentProcessID] {
			pids[p.ProcessID] = true
		}
	}
	found := false
	for _, family := range []uintptr{syscall.AF_INET, syscall.AF_INET6} {
		table, err := tcpOwnerTable(family, 3)
		if err != nil {
			t.Fatal(err)
		}
		size, addr, portOffset := 24, 4, 8
		if family == syscall.AF_INET6 {
			size, addr, portOffset = 56, 0, 20
		}
		table = table[4:]
		for len(table) >= size {
			row := table[:size]
			table = table[size:]
			if !pids[binary.LittleEndian.Uint32(row[size-4:])] {
				continue
			}
			ip := net.IP(row[addr:portOffset])
			if family == syscall.AF_INET6 {
				ip = ip[:16]
			}
			if !ip.IsLoopback() {
				t.Fatal("non-loopback listener")
			}
			if int(binary.BigEndian.Uint16(row[portOffset:])) == port {
				found = true
			}
		}
	}
	return found
}

// Explicitly opt in with a trusted, checksum-verified directory. Never run
// tools discovered from PATH or use a real user's config for this test.
func TestToolRuntimeReal(t *testing.T) {
	bin := os.Getenv("ORBIT_TEST_TOOL_BIN")
	if !programPath(bin) {
		t.Skip("set ORBIT_TEST_TOOL_BIN to a verified, isolated tools/bin tree")
	}
	for _, spec := range launchTools {
		if spec.binary == "" {
			continue
		}
		from := filepath.Join(bin, spec.id)
		if _, err := os.Stat(filepath.Join(from, toolFilename(spec.binary))); err != nil {
			continue
		}
		t.Run(spec.id, func(t *testing.T) {
			tmp := t.TempDir()
			dashboard := httptest.NewServer(http.NotFoundHandler())
			defer dashboard.Close()
			s := &Server{file: filepath.Join(tmp, "services.json"), port: dashboard.Listener.Addr().(*net.TCPAddr).Port}
			defer s.processes.Close()
			for _, key := range []string{"HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "ProgramData", "TMP", "TEMP"} {
				t.Setenv(key, tmp)
			}
			dest := filepath.Join(s.toolsRoot(), "bin", spec.id)
			if err := os.CopyFS(dest, os.DirFS(from)); err != nil {
				t.Fatal(err)
			}
			ln, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			port := ln.Addr().(*net.TCPAddr).Port
			ln.Close()
			prog, err := s.toolProgram(spec.id, port)
			if err != nil || !strings.EqualFold(filepath.Dir(prog.Executable), dest) {
				t.Fatal("invalid test program", err)
			}
			client := &http.Client{Timeout: 500 * time.Millisecond, Transport: &http.Transport{DisableKeepAlives: true},
				CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
			if spec.id == "ntfy" {
				// Reopen the persisted instance just as a fresh Orbit process
				// would. A disabled connector must suppress auto-start too.
				s.startApps()
				svc, err := s.registerTool(toolRegistration{ID: spec.id, Port: port, Confirm: true, Executable: prog.Executable})
				if err != nil {
					t.Fatal(err)
				}
				on, off := true, false
				if err := s.setToolStartup(toolStartup{Port: port, Managed: svc.Managed, Enabled: &on}); err != nil {
					t.Fatal(err)
				}
				fresh := &Server{file: s.file, port: s.port}
				if err := fresh.load(); err != nil {
					t.Fatal(err)
				}
				fresh.startApps()
				s = fresh
				defer s.processes.Close()
				if _, err := s.updatePlugins(pluginToggle{ID: spec.id, Enabled: &off}); err != nil {
					t.Fatal(err)
				}
				stop := s.startConfiguredTools(t.Context())
				time.Sleep(100 * time.Millisecond)
				stop()
				if s.processes.Busy(port) {
					t.Fatal("disabled plugin auto-started")
				}
				if _, err := s.updatePlugins(pluginToggle{ID: spec.id, Enabled: &on}); err != nil {
					t.Fatal(err)
				}
				defer s.startConfiguredTools(t.Context())()
				until := time.Now().Add(10 * time.Second)
				for !s.processes.Busy(port) && time.Now().Before(until) {
					time.Sleep(20 * time.Millisecond)
				}
				if !s.processes.Busy(port) {
					t.Fatal("configured instance did not launch")
				}
				t.Log("reloaded instance: startup suppressed when disabled and running when enabled")
			} else if err := s.processes.Control(port, prog, "start"); err != nil {
				t.Fatal(err)
			}
			path := map[string]string{"ntfy": "/v1/health", "gatus": "/api/v1/endpoints/statuses", "syncthing": "/rest/noauth/health", "ai": "/v1/models"}[spec.id]
			url := "http://127.0.0.1:" + strconv.Itoa(port) + path
			// Gatus staggers the first result. Allow an entire initial interval.
			deadline := time.Now().Add(20 * time.Second)
			if spec.id == "gatus" {
				deadline = time.Now().Add(70 * time.Second)
			}
			for {
				status := s.processes.Status(port)
				if status.State == "stopped" || time.Now().After(deadline) {
					// Preserve probe results only, never a generated password.
					t.Fatal("not ready", status.State, status.Error)
				}
				if status.Pid > 0 && checkToolListeners(t, uint32(status.Pid), port) {
					if r, err := client.Get(url); err == nil {
						body, readErr := io.ReadAll(io.LimitReader(r.Body, 1<<20))
						r.Body.Close()
						if readErr == nil && r.StatusCode >= 200 && r.StatusCode < 400 {
							if spec.id == "ntfy" || spec.id == "gatus" {
								var report appReport
								summarize(&report, spec.id, body)
								if report.State != "ok" {
									t.Fatal("plugin parser failed", report.Detail)
								}
								if spec.id == "gatus" && report.Detail == "尚无检查结果" {
									time.Sleep(200 * time.Millisecond)
									continue
								}
								t.Log("parsed by plugin", report.Detail)
							}
							t.Logf("verified loopback HTTP %d", r.StatusCode)
							break
						}
					}
				}
				time.Sleep(120 * time.Millisecond)
			}
			time.Sleep(500 * time.Millisecond)
			if !checkToolListeners(t, uint32(s.processes.Status(port).Pid), port) {
				t.Fatal("stopped unexpectedly")
			}
			if err := s.processes.Control(port, Program{}, "stop"); err != nil {
				t.Fatal(err)
			}
			// Windows may release a child process's listening socket a few
			// scheduler ticks after the parent exits. Still require a real bind.
			deadline = time.Now().Add(3 * time.Second)
			for {
				ln, err = net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
				if err == nil {
					ln.Close()
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("fixture not stopped", err)
				}
				time.Sleep(50 * time.Millisecond)
			}
		})
	}
}
