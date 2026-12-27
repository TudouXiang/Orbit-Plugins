package orbit

import (
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	ntfyUsersFile    = "orbit-users.db"
	ntfyAccessConfig = "auth-file: \"" + ntfyUsersFile + "\"\nauth-default-access: \"deny-all\"\n"
)

var (
	ntfyUserLine   = regexp.MustCompile(`^user ([^ ]+) \(role: (admin|user|anonymous)(?:, [^)]*)?\)$`)
	ntfyAccessLine = regexp.MustCompile(`^- (?:(read-only|write-only|read-write) access|no access) to topic ([^ ]+)$`)
)

func parseNtfyAccounts(output string) ([]pluginAccount, error) {
	var users []pluginAccount
	anonymous := false
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if parts := ntfyUserLine.FindStringSubmatch(line); parts != nil {
			name := parts[1]
			if parts[2] == "anonymous" {
				if name != "*" || anonymous {
					return nil, accountStoreError
				}
				anonymous = true
				name = "everyone"
			} else if name == "everyone" || name == "*" {
				return nil, accountStoreError
			}
			users = append(users, pluginAccount{Username: name, Admin: parts[2] == "admin", Rules: []topicRule{}})
			continue
		}
		if len(users) == 0 {
			return nil, accountStoreError
		}
		switch line {
		case "- no topic-specific permissions", "- read-write access to all topics (admin role)", "- no access to any (other) topics (server config)":
			continue
		}
		parts := ntfyAccessLine.FindStringSubmatch(line)
		if parts == nil {
			return nil, accountStoreError
		}
		access := parts[1]
		if access == "" {
			access = "deny"
		}
		u := &users[len(users)-1]
		u.Rules = append(u.Rules, topicRule{Topic: parts[2], Access: access})
	}
	if !anonymous {
		return nil, accountStoreError
	}
	return users, nil
}

func (c accountCLI) ntfyAccounts(req pluginAccountRequest, view *pluginAccountView) error {
	dir := c.program.Dir
	config := filepath.Join(dir, "server.yml")
	db := filepath.Join(dir, ntfyUsersFile)
	_, seed := toolSeed("ntfy", req.Port, 0)
	// Only edit the exact local template. Never silently replace a hand-edited
	// file, talk to a remote SQL store, or adopt an existing unknown database.
	fi, err := os.Lstat(config)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4096 {
		return accountStoreError
	}
	raw, err := os.ReadFile(config)
	if err != nil {
		return accountStoreError
	}
	current := strings.ReplaceAll(string(raw), "\r\n", "\n")
	fresh := current == seed
	if !fresh && current != seed+ntfyAccessConfig {
		return errors.New("此 ntfy 实例使用自定义 server.yml，请在原配置中管理账号")
	}
	for _, suffix := range []string{"", "-shm", "-wal", "-journal"} {
		exists, e := accountFile(db + suffix)
		if e != nil || (fresh && exists) || (!fresh && suffix == "" && !exists) {
			return accountStoreError
		}
	}
	run := func(password, command string, args ...string) (string, error) {
		return c.run(password, append([]string{command, "--config", config}, args...)...)
	}
	read := func() error {
		raw, e := run("", "user", "list")
		if e != nil {
			return accountStoreError
		}
		view.Users, e = parseNtfyAccounts(raw)
		return e
	}
	if fresh {
		view.Notice = "首次创建管理员将启用 ntfy 认证，未授权的发布和订阅都会被拒绝。请同步更新已有客户端和通知连接。"
	} else {
		view.Notice = "默认拒绝未授权访问。everyone 代表匿名访问，主题可使用 * 通配符。"
		if err = read(); err != nil {
			return err
		}
	}
	if req.Action == "" {
		return nil
	}
	index, err := req.validate(*view)
	if err != nil || req.unchanged(*view, index) {
		return err
	}
	if fresh {
		if err = c.initNtfyAdmin(config, db, seed, req); err != nil {
			return err
		}
		view.Notice = "已启用认证。请为需要的账号分配主题权限，并更新通知连接的访问令牌。"
		return read()
	}
	switch req.Action {
	case "remove":
		_, err = run("", "user", "remove", req.Username)
	case "access":
		if req.Access == "reset" {
			_, err = run("", "access", "--reset", req.Username, req.Topic)
		} else {
			_, err = run("", "access", req.Username, req.Topic, req.Access)
		}
	case "save":
		role := "user"
		if *req.Admin {
			role = "admin"
		}
		if index < 0 {
			_, err = run(req.Password, "user", "add", "--role="+role, req.Username)
			break
		}
		if req.Password != "" {
			if _, err = run(req.Password, "user", "change-pass", req.Username); err != nil {
				return err
			}
		}
		if *req.Admin != view.Users[index].Admin {
			_, err = run("", "user", "change-role", req.Username, role)
			if err != nil && req.Password != "" {
				return errors.New("密码已保存，角色更改失败，请重新读取账号")
			}
		}
	}
	if err != nil {
		return err
	}
	return read()
}

// ntfy requires an existing database file. Initialize it off to the side
// and switch on auth only after the first administrator can be listed.
func (c accountCLI) initNtfyAdmin(config, db, seed string, req pluginAccountRequest) error {
	dir := c.program.Dir
	tmp, err := os.MkdirTemp(dir, ".orbit-ntfy-")
	if err != nil {
		return accountStoreError
	}
	defer os.RemoveAll(tmp)
	staged := filepath.Join(tmp, ntfyUsersFile)
	if os.WriteFile(staged, nil, 0600) != nil {
		return accountStoreError
	}
	args := []string{"user", "--config", config, "--auth-file", staged, "--auth-default-access", "deny-all"}
	if _, err = c.run(req.Password, append(args, "add", "--role=admin", req.Username)...); err != nil {
		return err
	}
	output, err := c.run("", append(args, "list")...)
	if err != nil {
		return err
	}
	users, err := parseNtfyAccounts(output)
	if err != nil || len(users) != 2 || !((users[0].Username == req.Username && users[0].Admin) || (users[1].Username == req.Username && users[1].Admin)) {
		return accountStoreError
	}
	if wal, e := os.Lstat(staged + "-wal"); e == nil && wal.Size() != 0 || e != nil && !os.IsNotExist(e) {
		return accountStoreError
	}
	next := filepath.Join(tmp, "server.yml")
	if os.WriteFile(next, []byte(seed+ntfyAccessConfig), 0600) != nil {
		return accountStoreError
	}
	current, err := os.ReadFile(config)
	if err != nil || strings.ReplaceAll(string(current), "\r\n", "\n") != seed {
		return accountStoreError
	}
	if _, err = os.Lstat(db); !os.IsNotExist(err) {
		return accountStoreError
	}
	if os.Rename(staged, db) != nil {
		return accountStoreError
	}
	if os.Rename(next, config) != nil {
		os.Remove(db)
		return accountStoreError
	}
	return nil
}
