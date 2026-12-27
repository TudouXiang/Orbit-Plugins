package orbit

import (
	"path/filepath"
)

func init() {
	registerPlugin(appPlugin{
		local: &toolSpec{
			rank:   4,
			binary: "backrest",
			port:   9898,
			hint:   "独立备份配置。首次启动可能下载 restic，需在工具内建立仓库和计划。",
			env: func(env []string, dir, address, helper string) []string {
				env = append(env, "BACKREST_PORT="+address, "BACKREST_DATA="+filepath.Join(dir, "data"), "BACKREST_CONFIG="+filepath.Join(dir, "config", "config.json"))
				if helper != "" {
					env = append(env, "BACKREST_RESTIC_COMMAND="+helper)
				}
				return env
			},
			dirs:   []string{"data", "config"},
			helper: "restic"},
		appType:     appType{"backrest", "Backrest", "数据", 9898, "history", "执行已有备份计划。历史快照、校验和恢复在 Backrest 中管理。", "https://garethgeorge.github.io/backrest/docs/api", "", "basic", "计划 ID", "运行备份"},
		order:       40,
		recommended: true,
		jsonReply:   true,
		validate:    validActionID,
		build: func(param, text string) (pluginRequest, error) {
			return pluginRequest{"/v1.Backrest/Backup", map[string]string{"value": param}}, nil
		},
	})
}
