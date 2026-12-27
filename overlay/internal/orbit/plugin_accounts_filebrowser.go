package orbit

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"

	"golang.org/x/crypto/bcrypt"
)

// Preserve fields owned by the native UI, including the account's scope,
// language and existing password hash, without exposing them in the API.
type fileUser map[string]json.RawMessage
type nativeFilePermissions struct {
	filePermissions
	Admin   bool `json:"admin"`
	Execute bool `json:"execute"`
}

func (c accountCLI) fileAccounts(req pluginAccountRequest, view *pluginAccountView) error {
	dir := c.program.Dir
	db := filepath.Join(dir, "filebrowser.db")
	found, err := accountFile(db)
	if err != nil {
		return err
	}
	if !found {
		view.Notice = "请先启动一次 File Browser 完成初始化，再停止实例管理账号。"
		if req.Action != "" {
			return errors.New(view.Notice)
		}
		return nil
	}
	// The CLI writes the export file itself. Keep both export and import
	// outside the served files directory, beneath a private temporary dir.
	tmp, err := os.MkdirTemp(dir, ".orbit-account-")
	if err != nil {
		return accountStoreError
	}
	defer os.RemoveAll(tmp)
	invoke := func(args ...string) error {
		flags := []string{"--config", filepath.Join(dir, "filebrowser.json"), "--database", db, "users"}
		_, e := c.run("", append(flags, args...)...)
		return e
	}
	read := func() ([]fileUser, error) {
		path := filepath.Join(tmp, "users.json")
		defer os.Remove(path)
		if invoke("export", path) != nil {
			return nil, accountStoreError
		}
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() > 8<<20 {
			return nil, accountStoreError
		}
		var users []fileUser
		if readPrivate(path, &users) != nil || len(users) == 0 {
			return nil, accountStoreError
		}
		view.Users = []pluginAccount{}
		for _, u := range users {
			var name string
			var id uint64
			var perms nativeFilePermissions
			if json.Unmarshal(u["id"], &id) != nil || id == 0 || json.Unmarshal(u["username"], &name) != nil || name == "" || json.Unmarshal(u["perm"], &perms) != nil {
				return nil, accountStoreError
			}
			view.Users = append(view.Users, pluginAccount{Username: name, Admin: perms.Admin, Permissions: perms.filePermissions, Rules: []topicRule{}})
		}
		return users, nil
	}
	users, err := read()
	if err != nil || req.Action == "" {
		return err
	}
	index, err := req.validate(*view)
	if err != nil || req.unchanged(*view, index) {
		return err
	}
	if req.Action == "remove" {
		var id uint64
		if json.Unmarshal(users[index]["id"], &id) != nil || id == 0 {
			return accountStoreError
		}
		err = invoke("rm", strconv.FormatUint(id, 10))
	} else {
		user := fileUser{"scope": json.RawMessage(`"/"`), "locale": json.RawMessage(`"zh-cn"`), "viewMode": json.RawMessage(`"list"`)}
		perms := nativeFilePermissions{Admin: *req.Admin}
		perms.Download = true
		if index >= 0 {
			user = users[index]
			perms.filePermissions = view.Users[index].Permissions
		}
		if req.Permissions != nil {
			perms.filePermissions = *req.Permissions
		}
		user["perm"], _ = json.Marshal(perms)
		user["username"], _ = json.Marshal(req.Username)
		if req.Password != "" {
			hash, e := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
			if e != nil {
				return accountWriteError
			}
			user["password"], _ = json.Marshal(string(hash))
		}
		path := filepath.Join(tmp, "account.json")
		if storePrivate(path, []fileUser{user}) != nil {
			return accountStoreError
		}
		args := []string{"import", path}
		if index >= 0 {
			args = append(args, "--overwrite")
		}
		err = invoke(args...)
	}
	if err != nil {
		return err
	}
	_, err = read()
	return err
}
