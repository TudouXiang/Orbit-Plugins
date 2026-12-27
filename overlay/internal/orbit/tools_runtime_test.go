package orbit

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func runtimeFixture(t testing.TB) *Server {
	t.Helper()
	s := &Server{file: filepath.Join(t.TempDir(), "services.json"), port: 9780}
	for _, spec := range launchTools {
		if spec.binary == "" {
			continue
		}
		dir := filepath.Join(s.toolsRoot(), "bin", spec.id)
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, toolFilename(spec.binary)), []byte("test binary fixture"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestToolRuntimeTemplates(t *testing.T) {
	t.Setenv("OLLAMA_HOST", "0.0.0.0:9999")
	t.Setenv("BACKREST_DATA", "outside")
	t.Setenv("FB_NOAUTH", "true")
	t.Setenv("ORBIT_TEST_SECRET", "secret")
	s := runtimeFixture(t)
	inventory := s.toolRuntimes(true)
	if len(inventory) != 10 {
		t.Fatal("recommended tools missing")
	}
	if _, err := os.Stat(filepath.Join(s.toolsRoot(), "data")); !os.IsNotExist(err) {
		t.Fatal("read-only inventory created runtime files")
	}
	for _, item := range inventory {
		t.Run(item.ID, func(t *testing.T) {
			if item.ID == "healthchecks" || item.ID == "mihomo" {
				if item.Mode != "external" || item.Executable != "" {
					t.Fatal(item)
				}
				if _, err := s.toolProgram(item.ID, item.Port); err == nil {
					t.Fatal("external connector became executable")
				}
				return
			}
			if item.Mode != "ready" || !strings.HasPrefix(item.Base, "http://127.0.0.1:") {
				t.Fatal(item)
			}
			p, err := s.toolProgram(item.ID, 0)
			if err != nil || p.Executable != item.Executable || managedToolID(p) != item.ID || p.Restart {
				t.Fatal(err, p)
			}
			env, err := managedToolEnv(p)
			if err != nil || len(env) == 0 {
				t.Fatal(err)
			}
			spec := strings.Join(append(slices.Clone(env), p.Args...), "\n")
			for _, item := range []string{"OLLAMA_HOST=0.0.0.0", "BACKREST_DATA=outside", "FB_NOAUTH=", "ORBIT_TEST_SECRET="} {
				if strings.Contains(spec, item) {
					t.Fatal("inherited unsafe configuration", item)
				}
			}
			if name, _ := toolSeed(item.ID, item.Port, s.port); name != "" {
				b, err := os.ReadFile(filepath.Join(p.Dir, name))
				if err != nil {
					t.Fatal(err)
				}
				spec += string(b)
			}
			if !strings.Contains(spec, "127.0.0.1") || !strings.Contains(spec, strconv.Itoa(item.Port)) {
				t.Fatal("missing loopback binding")
			}
			if item.ID == "filebrowser" && !slices.Contains(p.Args, filepath.Join(p.Dir, "files")) {
				t.Fatal("file browser must not serve its own config")
			}
			if item.ID == "backrest" && (!strings.Contains(spec, "BACKREST_CONFIG="+filepath.Join(p.Dir, "config", "config.json")) ||
				!strings.Contains(spec, "BACKREST_DATA="+filepath.Join(p.Dir, "data"))) {
				t.Fatal("backrest user profile not isolated")
			}
			if item.ID == "syncthing" && !strings.Contains(spec, "<globalAnnounceEnabled>false</globalAnnounceEnabled>") {
				t.Fatal("discovery enabled")
			}
			if _, err := s.toolProgram(item.ID, item.Port); err != nil {
				t.Fatal("template not reusable", err)
			}
			p.Args = append(p.Args, "--unsafe")
			if _, err := managedToolEnv(p); err == nil || managedToolID(p) != item.ID {
				t.Fatal("edited template accepted")
			}
		})
	}
}

func TestToolRuntimeGuardrails(t *testing.T) {
	s := runtimeFixture(t)
	if env, err := managedToolEnv(Program{Dir: t.TempDir()}); err != nil || env != nil {
		t.Fatal("normal program environment changed")
	}
	for _, port := range []int{-1, 80, s.port, 65536} {
		if _, err := s.toolProgram("ntfy", port); err == nil {
			t.Fatal("accepted reserved port")
		}
	}
	if _, err := s.toolProgram("../ntfy", 1234); err == nil {
		t.Fatal("unknown tools cannot name a path")
	}
	s.hub.plugins.config.Disabled = map[string]bool{"backrest": true}
	if _, err := s.toolProgram("backrest", 0); err == nil {
		t.Fatal("disabled plugin was prepared")
	}
	existing := filepath.Join(s.toolsRoot(), "data", "ntfy", "19999")
	if err := os.MkdirAll(existing, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.toolProgram("ntfy", 19999); err == nil {
		t.Fatal("adopted an existing user directory")
	}
	p, err := s.toolProgram("ntfy", 19998)
	if err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(p.Dir, "server.yml")
	if err := os.WriteFile(cfg, []byte("# custom\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.toolProgram("ntfy", 19998); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(cfg); err != nil || string(b) != "# custom\n" {
		t.Fatal("overwrote custom config", err)
	}
	if err := os.WriteFile(p.Executable, []byte("changed binary"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := managedToolEnv(p); err == nil {
		t.Fatal("binary substitution accepted")
	}
	if _, err := s.toolProgram("ntfy", 19998); err == nil {
		t.Fatal("binary substitution accepted on re-registration")
	}
}

func TestToolRuntimeDiscovery(t *testing.T) {
	root := t.TempDir()
	spec := toolSpec{id: "test-folder", binary: "orbit-test-fake-binary", port: 9123}
	dir := filepath.Join(root, "path with spaces")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", strings.Join([]string{".", "relative", dir}, string(os.PathListSeparator)))
	target := filepath.Join(dir, toolFilename(spec.binary))
	if err := os.WriteFile(target, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && findInstalledTool(root, spec) != "" {
		t.Fatal("non-executable file accepted")
	}
	if err := os.Chmod(target, 0700); err != nil {
		t.Fatal(err)
	}
	// Windows runners can spell TEMP as a short or differently cased
	// path. Compare to the same canonical absolute path the runtime stores.
	resolved, err := filepath.EvalSymlinks(target)
	if err != nil {
		t.Fatal(err)
	}
	if got := findInstalledTool(root, spec); got != resolved {
		t.Fatal("did not discover absolute PATH entry", got)
	}
	t.Setenv("PATH", ".")
	if got := findInstalledTool(root, spec); got != "" {
		t.Fatal("relative PATH entry accepted", got)
	}
}

func TestToolRuntimeRefresh(t *testing.T) {
	s := runtimeFixture(t)
	t.Setenv("PATH", "")
	t.Setenv("ProgramFiles", "")
	t.Setenv("LOCALAPPDATA", "")
	items := s.toolRuntimes(true)
	before := items[0]
	if before.Mode != "ready" {
		t.Fatal(before)
	}
	if err := os.Remove(before.Executable); err != nil {
		t.Fatal(err)
	}
	if s.toolRuntimes(false)[0] != before {
		t.Fatal("unnecessary rescan")
	}
	if after := s.toolRuntimes(true)[0]; after.Executable == before.Executable {
		t.Fatal("manual refresh kept a stale executable")
	}
}

func TestToolRuntimeBundledRestic(t *testing.T) {
	s := runtimeFixture(t)
	restic := filepath.Join(s.toolsRoot(), "bin", "backrest", toolFilename("restic"))
	if err := os.WriteFile(restic, []byte("restic fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	p, err := s.toolProgram("backrest", 0)
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(restic)
	if err != nil {
		t.Fatal(err)
	}
	if env, err := managedToolEnv(p); err != nil || !slices.Contains(env, "BACKREST_RESTIC_COMMAND="+resolved) {
		t.Fatal("companion not bound", err)
	}
	if err := os.WriteFile(restic, []byte("new executable"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := managedToolEnv(p); err == nil {
		t.Fatal("changed companion accepted")
	}
	if err := os.Remove(restic); err != nil {
		t.Fatal(err)
	}
	if _, err := managedToolEnv(p); err == nil {
		t.Fatal("missing companion accepted")
	}
}

func TestToolRuntimeConcurrent(t *testing.T) {
	s := runtimeFixture(t)
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() {
			items := s.toolRuntimes(i == 0)
			if len(items) == 0 {
				t.Error("empty list")
				return
			}
			items[0].Mode = "mutated"
			if _, err := s.toolProgram("gatus", 18080); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if s.toolRuntimes(false)[0].Mode == "mutated" {
		t.Fatal("catalog objects shared between callers")
	}
}

func BenchmarkToolRuntimeInventory(b *testing.B) {
	s := runtimeFixture(b)
	s.toolRuntimes(true)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if len(s.toolRuntimes(false)) != len(launchTools) {
			b.Fatal("incomplete inventory")
		}
	}
}
