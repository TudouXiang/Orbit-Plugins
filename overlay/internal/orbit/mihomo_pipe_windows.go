package orbit

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unsafe"
)

// Only the local Clash Verge installation chooses the pipe. Never accept a
// pipe name (or secret) from an API caller or return it to the browser.
var vergePipeName = regexp.MustCompile(`^\\\\\.\\pipe\\verge-mihomo-sidecar-(release|debug)-[a-fA-F0-9]{16,128}$`)

func vergePipe() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	f, err := os.Open(filepath.Join(dir, "io.github.clash-verge-rev.clash-verge-rev", "clash-verge.yaml"))
	if err != nil {
		return ""
	}
	defer f.Close()
	lines := bufio.NewScanner(io.LimitReader(f, 256<<10))
	for lines.Scan() {
		if raw, ok := strings.CutPrefix(lines.Text(), "external-controller-pipe:"); ok {
			p := strings.Trim(strings.TrimSpace(raw), "'")
			if vergePipeName.MatchString(p) {
				return p
			}
			return ""
		}
	}
	return ""
}

func dialVerge(ctx context.Context) (*os.File, error) {
	name := vergePipe()
	if name == "" {
		return nil, errors.New("未检测到 Clash Verge 本机管道")
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	p, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return nil, err
	}
	// SECURITY_SQOS_PRESENT | SECURITY_ANONYMOUS disallow impersonation.
	h, err := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OVERLAPPED|0x100000, 0)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		// The service uses the production prefix with the same instance ID.
		alt := strings.Replace(name, "-sidecar-release-", "-production-", 1)
		if alt != name {
			p, _ = syscall.UTF16PtrFromString(alt)
			h, err = syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OVERLAPPED|0x100000, 0)
		}
	}
	if err != nil {
		return nil, err
	}
	var pid uint32
	ok, _, _ := kernel.NewProc("GetNamedPipeServerProcessId").Call(uintptr(h), uintptr(unsafe.Pointer(&pid)))
	if ok == 0 || pid == 0 || !strings.EqualFold(processNames()[pid], "verge-mihomo.exe") {
		syscall.CloseHandle(h)
		return nil, errors.New("控制管道与运行程序不匹配")
	}
	return os.NewFile(uintptr(h), "mihomo-local"), nil
}

// A Windows file handle uses a single internal offset. Use one pipe per
// exchange and finish writing before reading, including during cancellation.
// Bound the entire response and release the handle without draining a peer.
type vergeBody struct {
	io.Reader
	close func()
}

func (v *vergeBody) Close() error { v.close(); return nil }

func vergeRequest(r *http.Request) (*http.Response, error) {
	pipe, err := dialVerge(r.Context())
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(r.Context(), func() { pipe.Close() })
	cleanup := func() { stop(); pipe.Close() }
	if until, ok := r.Context().Deadline(); ok {
		if err = pipe.SetDeadline(until); err != nil {
			cleanup()
			return nil, err
		}
	}
	r.Close = true
	if err = r.Write(pipe); err != nil {
		cleanup()
		return nil, err
	}
	lim := &io.LimitedReader{R: pipe, N: 32 << 10}
	resp, err := http.ReadResponse(bufio.NewReader(lim), r)
	if err != nil {
		cleanup()
		return nil, err
	}
	lim.N = 12 << 20
	resp.Body = &vergeBody{resp.Body, cleanup}
	return resp, nil
}
