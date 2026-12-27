package orbit

import (
	"path/filepath"
	"strconv"
)

func init() {
	registerPlugin(appPlugin{
		local: &toolSpec{
			rank:   7,
			binary: "filebrowser",
			port:   18082,
			hint:   "仅开放独立的 files 目录。首次登录密码请在托管日志中查看并及时更换。",
			args: func(dir, address string, port int) []string {
				return []string{"--config", filepath.Join(dir, "filebrowser.json"), "--database", filepath.Join(dir, "filebrowser.db"),
					"--root", filepath.Join(dir, "files"), "--address", "127.0.0.1", "--port", strconv.Itoa(port), "--disableExec"}
			},
			seed:        func(port, dashboard int) (string, string) { return "filebrowser.json", "{}\n" },
			dirs:        []string{"files"},
			accountKind: "files",
			accounts:    (accountCLI).fileAccounts,
		},
		appType:     appType{"filebrowser", "File Browser", "数据", 80, "folder", "检查文件管理器入口，打开已有的文件库。", "https://github.com/filebrowser/filebrowser", "", "", "", ""},
		order:       110,
		recommended: true,
	})
}
