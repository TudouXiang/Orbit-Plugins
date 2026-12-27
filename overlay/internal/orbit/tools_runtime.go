package orbit

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Launch templates are opt-in. Discovery never runs a binary, reads service
// configurations or probes a port. Only expose these paths to an operator.
type toolRuntime struct {
	ID         string `json:"id"`
	Port       int    `json:"port"`
	Mode       string `json:"mode"`
	Executable string `json:"executable,omitempty"`
	Hint       string `json:"hint"`
	Base       string `json:"base"`
}

// Trusted adapters register these hooks alongside their connection protocol.
// Data-only extensions cannot supply any of these process or account hooks.
type toolSpec struct {
	id, binary, hint, helper, basePath, page string
	port, rank                               int
	nestedBin                                bool
	dirs                                     []string
	reserved                                 []int
	seed                                     func(port, dashboard int) (string, string)
	args                                     func(dir, address string, port int) []string
	env                                      func(env []string, dir, address, helper string) []string
	accountKind                              string
	accounts                                 func(accountCLI, pluginAccountRequest, *pluginAccountView) error
}

var launchTools []toolSpec

func launchSpec(id string) (toolSpec, bool) {
	p := builtinPlugins[id].local
	if p == nil {
		return toolSpec{}, false
	}
	return *p, true
}

func toolFilename(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func (s *Server) toolsRoot() string {
	if s.file == "" {
		return ""
	}
	root, err := filepath.Abs(filepath.Join(filepath.Dir(s.file), "tools"))
	if err != nil || !programPath(root) {
		return ""
	}
	return root
}

func toolPathDirs() []string {
	var dirs []string
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if !programPath(dir) {
			continue
		}
		dir = filepath.Clean(dir)
		if !slices.Contains(dirs, dir) {
			dirs = append(dirs, dir)
		}
		if len(dirs) == 64 {
			break
		}
	}
	return dirs
}

func findInstalledTool(root string, spec toolSpec) string {
	return findToolIn(root, spec, toolPathDirs())
}

// Ignore relative paths, UNC shares, implicit current-directory search and
// shell shims. Never resolve an executable through a user's shell.
func findToolIn(root string, spec toolSpec, pathDirs []string) string {
	if spec.binary == "" || root == "" {
		return ""
	}
	dirs := []string{filepath.Join(root, "bin", spec.id)}
	if spec.nestedBin && runtime.GOOS == "linux" {
		dirs = append([]string{filepath.Join(root, "bin", spec.id, "bin")}, dirs...)
	}
	if runtime.GOOS == "windows" {
		for _, dir := range []string{os.Getenv("ProgramFiles"), filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs")} {
			if programPath(dir) {
				dirs = append(dirs, filepath.Join(dir, spec.binary))
			}
		}
	} else {
		dirs = append(dirs, "/usr/local/bin", "/usr/bin", filepath.Join("/opt", spec.id))
	}
	for _, dir := range append(dirs, pathDirs...) {
		path := filepath.Join(dir, toolFilename(spec.binary))
		if info, err := os.Lstat(path); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			continue
		}
		resolved, err := filepath.EvalSymlinks(path)
		if err == nil && programPath(resolved) && validateProgram(Program{Executable: resolved}) == nil {
			return resolved
		}
	}
	return ""
}

// One installation per process. Cache immutable metadata only. Refreshes
// that overlap a scan share it; registration always rechecks the filesystem.
var toolInventory struct {
	sync.Mutex
	file      string
	completed time.Time
	items     []toolRuntime
}

func (s *Server) toolRuntimes(fresh bool) []toolRuntime {
	start := time.Now()
	c := &toolInventory
	c.Lock()
	defer c.Unlock()
	if c.file != s.file || start.Sub(c.completed) >= 30*time.Second || fresh && !start.Before(c.completed) {
		c.items = scanToolRuntimes(s.toolsRoot())
		c.file, c.completed = s.file, time.Now()
	}
	return slices.Clone(c.items)
}

func scanToolRuntimes(root string) []toolRuntime {
	dirs := toolPathDirs()
	out := make([]toolRuntime, 0, len(launchTools))
	for _, spec := range launchTools {
		base := "http://127.0.0.1:" + strconv.Itoa(spec.port)
		base += spec.basePath
		item := toolRuntime{ID: spec.id, Port: spec.port, Mode: "external", Hint: spec.hint, Base: base}
		if spec.binary != "" {
			item.Executable = findToolIn(root, spec, dirs)
			if item.Executable == "" {
				item.Mode = "missing"
				item.Hint = "将可信的 " + toolFilename(spec.binary) + " 放入配置目录下的 tools/bin/" + spec.id + "，或连接已有服务。"
			} else {
				item.Mode = "ready"
			}
		}
		out = append(out, item)
	}
	return out
}

func toolArgs(id, dir string, port int) []string {
	spec, _ := launchSpec(id)
	if spec.args == nil {
		return []string{}
	}
	return spec.args(dir, serveLoopback(port), port)
}

// Use a separate data directory per tool and port. Do not overwrite an
// existing installation, even when a managed service is removed and readded.
func (s *Server) toolProgram(id string, port int) (Program, error) {
	spec, ok := launchSpec(id)
	if !ok || spec.binary == "" {
		return Program{}, errors.New("该工具需要连接已有服务")
	}
	if !s.hub.pluginEnabled(id) {
		return Program{}, errors.New("工具插件已停用，请先启用")
	}
	if port == 0 {
		port = spec.port
	}
	if port < 1024 || !validPort(port) || port == s.port || slices.Contains(spec.reserved, port) {
		return Program{}, errors.New("请选择空闲的非保留端口（1024 至 65535）")
	}
	root := s.toolsRoot()
	exe := findInstalledTool(root, spec)
	if exe == "" {
		return Program{}, errors.New("未找到可托管的程序，请安装后刷新")
	}
	dir := filepath.Join(root, "data", id, strconv.Itoa(port))
	p := Program{Executable: exe, Args: toolArgs(id, dir, port), Dir: dir}
	if err := prepareToolData(root, p, id, port, s.port); err != nil {
		return Program{}, err
	}
	return p, validateProgram(p)
}

func executableNameMatches(name, expected string) bool {
	return name == expected || runtime.GOOS == "windows" && strings.EqualFold(name, expected)
}
