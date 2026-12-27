package orbit

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// These are native tool accounts, unrelated to Orbit login or the credentials
// used by an outbound connection. The response never includes credential data.
type pluginAccountRequest struct {
	Managed     string           `json:"managed"`
	Port        int              `json:"port"`
	Action      string           `json:"action"`
	Username    string           `json:"username"`
	Password    string           `json:"password"`
	Admin       *bool            `json:"admin"`
	Permissions *filePermissions `json:"permissions"`
	Topic       string           `json:"topic"`
	Access      string           `json:"access"`
	Confirm     bool             `json:"confirm"`
}

type pluginAccountView struct {
	ID      string          `json:"id"`
	Port    int             `json:"port"`
	Running bool            `json:"running"`
	Notice  string          `json:"notice"`
	Users   []pluginAccount `json:"users"`
}

type pluginAccount struct {
	Username    string          `json:"username"`
	Admin       bool            `json:"admin"`
	Permissions filePermissions `json:"permissions"`
	Rules       []topicRule     `json:"rules"`
}

type filePermissions struct {
	Create   bool `json:"create"`
	Delete   bool `json:"delete"`
	Download bool `json:"download"`
	Modify   bool `json:"modify"`
	Rename   bool `json:"rename"`
	Share    bool `json:"share"`
}

type topicRule struct {
	Topic  string `json:"topic"`
	Access string `json:"access"`
}

var (
	accountName       = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_-]{0,63}$`)
	accountTopic      = regexp.MustCompile(`^[a-zA-Z0-9_*][a-zA-Z0-9_*-]{0,63}$`)
	accountStoreError = errors.New("账号库不可用，请核对插件版本、配置及文件权限")
	accountWriteError = errors.New("插件未能完成更改，请检查账号与权限并重新读取")
)

func (s *Server) pluginAccountsAPI(w http.ResponseWriter, r *http.Request) {
	if !s.operatorOnly(w, r) {
		return
	}
	var req pluginAccountRequest
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		req.Port, _ = strconv.Atoi(q.Get("port"))
		req.Managed = q.Get("managed")
	case http.MethodPost:
		if !orbitBody(w, r, &req) {
			return
		}
		if req.Action != "save" && req.Action != "remove" && req.Action != "access" {
			http.Error(w, "不支持的账号操作", 400)
			return
		}
	default:
		http.Error(w, "不支持的操作", 405)
		return
	}
	view, err := s.pluginAccounts(r.Context(), req)
	orbitReply(w, view, err)
}

// Hold the same lock as /api/action so the service cannot start or be
// replaced between validating the specific instance and closing its database.
func (s *Server) pluginAccounts(ctx context.Context, req pluginAccountRequest) (pluginAccountView, error) {
	view := pluginAccountView{Port: req.Port, Users: []pluginAccount{}}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	cfg := s.currentConfig()
	p := cfg.Programs[req.Managed]
	id := managedToolID(p)
	spec, _ := launchSpec(id)
	root := s.toolsRoot()
	if req.Managed == "" || root == "" || !validPort(req.Port) || req.Port == s.port ||
		spec.accounts == nil ||
		p.Dir != filepath.Join(root, "data", id, strconv.Itoa(req.Port)) ||
		!slices.ContainsFunc(cfg.Services, func(v Service) bool { return v.Port == req.Port && v.Managed == req.Managed }) {
		return view, errors.New("请选择支持账号管理的托管实例并刷新")
	}
	if !s.hub.pinPlugin(id) {
		return view, errors.New("请先启用插件")
	}
	defer s.hub.unpinPlugin(id)
	view.ID = id
	if s.processes.Busy(req.Port) {
		view.Running = true
		view.Notice = "请先停止此实例再管理账号，完成后重新启动。"
		if req.Action != "" {
			return view, errors.New(view.Notice)
		}
		return view, nil
	}
	if err := ctx.Err(); err != nil {
		return view, err
	}
	for path := p.Dir; path != filepath.Dir(root); path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return view, accountStoreError
		}
	}
	env, err := managedToolEnv(p)
	if err != nil {
		return view, errors.New("插件程序或独立目录与登记记录不符，请核对后再试")
	}
	if err := ctx.Err(); err != nil {
		return view, err
	}
	ln, err := net.Listen("tcp4", serveLoopback(req.Port))
	if err != nil {
		return view, errors.New("端口已占用，请核对并停止工具实例后再试")
	}
	defer ln.Close()
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cli := accountCLI{ctx: ctx, program: p, env: env}
	err = spec.accounts(cli, req, &view)
	return view, err
}

func accountKind(id string) string {
	if rt := builtinPlugins[id].local; rt != nil {
		return rt.accountKind
	}
	return ""
}

// Validate against the live native listing, including on every write.
func (req pluginAccountRequest) validate(view pluginAccountView) (int, error) {
	index, admins := -1, 0
	for i, u := range view.Users {
		if u.Admin {
			admins++
		}
		if u.Username == req.Username {
			index = i
		}
	}
	if !accountName.MatchString(req.Username) {
		return -1, errors.New("用户名限 1 至 64 个英文字母、数字、下划线或短横线，不能以短横线开头")
	}
	if req.Action == "access" {
		if accountKind(view.ID) != "topics" || index < 0 || view.Users[index].Admin || !accountTopic.MatchString(req.Topic) ||
			!slices.Contains([]string{"read-write", "read-only", "write-only", "deny", "reset"}, req.Access) {
			return -1, errors.New("请选择普通用户或 everyone，填写有效的主题和权限")
		}
		return index, nil
	}
	if accountKind(view.ID) == "topics" && req.Username == "everyone" {
		return -1, errors.New("everyone 代表匿名访问，只能调整主题权限")
	}
	switch req.Action {
	case "save":
		if req.Admin == nil {
			return -1, errors.New("请指定账号角色")
		}
		if index < 0 || req.Password != "" {
			if len(req.Password) < 12 || len(req.Password) > 72 || strings.TrimSpace(req.Password) == "" || strings.IndexFunc(req.Password, unicode.IsControl) >= 0 {
				return -1, errors.New("密码需为 12 至 72 字节，不能包含控制字符或全部为空格")
			}
		}
		if admins == 0 && !*req.Admin {
			return -1, errors.New("请先创建一个管理员")
		}
	case "remove":
		if index < 0 || !req.Confirm {
			return -1, errors.New("请确认要删除的账号")
		}
	default:
		return -1, errors.New("不支持的操作")
	}
	if index >= 0 && view.Users[index].Admin && admins == 1 && (req.Action == "remove" || !*req.Admin) {
		return -1, errors.New("至少保留一位管理员")
	}
	return index, nil
}

// A no-op save should neither rewrite a native database nor force another
// account export. Existing password hashes are never compared or returned.
func (req pluginAccountRequest) unchanged(view pluginAccountView, index int) bool {
	if req.Action != "save" || index < 0 || req.Password != "" || req.Admin == nil {
		return false
	}
	u := view.Users[index]
	return *req.Admin == u.Admin && (accountKind(view.ID) != "files" || req.Permissions == nil || *req.Permissions == u.Permissions)
}

type accountCLI struct {
	ctx     context.Context
	program Program
	env     []string
}

// Never run a shell. The ntfy CLI supports a dedicated password environment
// variable; File Browser receives only a bcrypt hash in a private import file.
// Neither tool's stderr nor raw output is forwarded to the panel or logs.
func (c accountCLI) run(password string, args ...string) (string, error) {
	cmd := exec.CommandContext(c.ctx, c.program.Executable, args...)
	cmd.Dir = c.program.Dir
	cmd.Env = c.env
	if password != "" {
		cmd.Env = append(slices.Clone(c.env), "NTFY_PASSWORD="+password)
	}
	cmd.WaitDelay = time.Second
	hideWindow(cmd)
	var out accountOutput
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", accountWriteError
	}
	return out.String(), nil
}

type accountOutput struct{ buf bytes.Buffer }

func (out *accountOutput) Write(data []byte) (int, error) {
	if out.buf.Len()+len(data) > 2<<20 {
		return 0, accountStoreError
	}
	return out.buf.Write(data)
}
func (out *accountOutput) String() string { return out.buf.String() }

// Never follow an instance symlink to another user's database.
func accountFile(path string) (bool, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil || !fi.Mode().IsRegular() {
		return false, accountStoreError
	}
	return true, nil
}
