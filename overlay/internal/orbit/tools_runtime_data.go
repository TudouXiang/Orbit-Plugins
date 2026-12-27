package orbit

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const toolMarker = ".orbit-tool-v1"

var prepareToolMu sync.Mutex

func toolDigest(executable string) ([]byte, error) {
	info, err := os.Lstat(executable)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return nil, errors.New("工具程序缺失或无效")
	}
	f, err := os.Open(executable)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return nil, err
	}
	return h.Sum(nil), nil
}

// A bundled restic is part of the executable selected at registration.
// Reject a newly added, removed or replaced helper rather than adopting it.
func toolSignature(id, executable string) (signature, helper string, err error) {
	digest, err := toolDigest(executable)
	if err != nil {
		return "", "", err
	}
	if spec, ok := launchSpec(id); ok && spec.helper != "" {
		path := filepath.Join(filepath.Dir(executable), toolFilename(spec.helper))
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			if err := validateProgram(Program{Executable: path}); err != nil {
				return "", "", err
			}
			other, err := toolDigest(path)
			if err != nil {
				return "", "", err
			}
			both := sha256.Sum256(append(digest, other...))
			digest, helper = both[:], path
		}
	}
	return fmt.Sprintf("%x\n%s", digest, executable), helper, nil
}

func toolSeed(id string, port, dashboard int) (string, string) {
	spec, _ := launchSpec(id)
	if spec.seed == nil {
		return "", ""
	}
	return spec.seed(port, dashboard)
}

func realToolDir(root *os.Root, name string) bool {
	info, err := root.Lstat(name)
	return err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0
}

func prepareToolData(root string, p Program, id string, port, dashboard int) error {
	prepareToolMu.Lock()
	defer prepareToolMu.Unlock()
	base, err := os.OpenRoot(filepath.Dir(root))
	if err != nil {
		return err
	}
	defer base.Close()
	refuse := errors.New("工具数据目录已存在或不是独立目录，请检查后重新登记")
	path := ""
	for _, name := range []string{"tools", "data", id} {
		path = filepath.Join(path, name)
		if err := base.Mkdir(path, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		if !realToolDir(base, path) {
			return refuse
		}
	}
	path = filepath.Join(path, strconv.Itoa(port))
	if err := base.Mkdir(path, 0700); err != nil {
		if !errors.Is(err, os.ErrExist) || !realToolDir(base, path) {
			return refuse
		}
		_, err = managedToolEnv(p)
		return err
	}
	data, err := base.OpenRoot(path)
	if err != nil {
		return err
	}
	defer data.Close()
	spec, _ := launchSpec(id)
	for _, subdir := range spec.dirs {
		if err := data.Mkdir(subdir, 0700); err != nil {
			return err
		}
	}
	write := func(name, text string) error {
		f, err := data.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return err
		}
		_, err = f.WriteString(text)
		return errors.Join(err, f.Close())
	}
	if name, text := toolSeed(id, port, dashboard); name != "" {
		if err := write(name, text); err != nil {
			return err
		}
	}
	signature, _, err := toolSignature(id, p.Executable)
	if err != nil {
		return err
	}
	return write(toolMarker, signature)
}

// Identify the reserved data namespace even if a plugin has been removed or
// its binary/argument list changed. Authorization must precede invocation.
func managedToolID(p Program) string {
	dir := filepath.Clean(p.Dir)
	plugin := filepath.Dir(dir)
	data := filepath.Dir(plugin)
	if !executableNameMatches(filepath.Base(data), "data") || !executableNameMatches(filepath.Base(filepath.Dir(data)), "tools") {
		return ""
	}
	port, err := strconv.Atoi(filepath.Base(dir))
	if err != nil || !validPort(port) {
		return ""
	}
	return strings.ToLower(filepath.Base(plugin))
}

// Only an exact generated template may run in an Orbit-managed data
// directory. Ordinary Program definitions continue to inherit the parent
// environment. Never let an edited template fall back to e.g. the operator's
// default Backrest database or a system-wide ntfy configuration.
func managedToolEnv(p Program) ([]string, error) {
	id := managedToolID(p)
	if id == "" {
		return nil, nil
	}
	spec, ok := launchSpec(id)
	dir := filepath.Clean(p.Dir)
	port, _ := strconv.Atoi(filepath.Base(dir))
	refuse := errors.New("工具模板或独立配置已变化，请重新登记或使用其他工作目录")
	if !ok || spec.binary == "" || !executableNameMatches(filepath.Base(p.Executable), toolFilename(spec.binary)) ||
		!slices.Equal(p.Args, toolArgs(spec.id, dir, port)) {
		return nil, refuse
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	marker, err := root.Lstat(toolMarker)
	if err != nil || !marker.Mode().IsRegular() || marker.Size() != int64(65+len(p.Executable)) {
		return nil, refuse
	}
	signature, helper, err := toolSignature(id, p.Executable)
	if err != nil {
		return nil, err
	}
	if b, err := root.ReadFile(toolMarker); err != nil || string(b) != signature {
		return nil, errors.New("工具程序与登记时不符，请核对程序来源及数据目录后重新登记")
	}
	if name, _ := toolSeed(spec.id, port, 0); name != "" {
		if info, err := root.Lstat(name); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return nil, refuse
		}
	}
	for _, subdir := range spec.dirs {
		if !realToolDir(root, subdir) {
			return nil, refuse
		}
	}
	// Inherit platform settings only. User-defined FB_*, OLLAMA_HOST,
	// BACKREST_*, proxy credentials and API keys must not silently leak in.
	env := make([]string, 0, 30)
	keys := []string{"PATH", "HOME", "TMP", "TEMP", "LANG", "USER", "TZ"}
	if runtime.GOOS == "windows" {
		keys = append(keys, "SystemRoot", "SystemDrive", "ComSpec", "PATHEXT", "ProgramFiles", "ProgramData", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "USERNAME", "WINDIR")
	} else {
		keys = append(keys, "TMPDIR", "LC_ALL", "XDG_RUNTIME_DIR")
	}
	for _, key := range keys {
		if v, ok := os.LookupEnv(key); ok {
			env = append(env, key+"="+v)
		}
	}
	if spec.env != nil {
		env = spec.env(env, dir, serveLoopback(port), helper)
	}
	return env, nil
}
