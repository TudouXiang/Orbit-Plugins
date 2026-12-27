package orbit

import (
	"context"
	"errors"
	"log"
	"maps"
	"net"
	"net/http"
	"slices"
	"strconv"
)

type toolRegistration struct {
	ID         string `json:"id"`
	Port       int    `json:"port"`
	Confirm    bool   `json:"confirm"`
	Executable string `json:"executable"`
}

func (s *Server) toolServicesAPI(w http.ResponseWriter, r *http.Request) {
	if !s.operatorOnly(w, r) {
		return
	}
	if r.Method == http.MethodGet {
		cfg := s.currentConfig()
		ports := make(map[string][]int)
		auto := map[int]bool{}
		for _, svc := range cfg.Services {
			if svc.Managed == "" {
				continue
			}
			if id := managedToolID(cfg.Programs[svc.Managed]); id != "" {
				ports[id] = append(ports[id], svc.Port)
				auto[svc.Port] = cfg.Programs[svc.Managed].WithOrbit
			}
		}
		orbitReply(w, map[string]any{"runtimes": s.toolRuntimes(r.URL.Query().Get("fresh") == "1"), "links": ports, "auto": auto}, nil)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "不支持的操作", 405)
		return
	}
	if r.URL.Path == "/api/tool-services/startup" {
		var req toolStartup
		if !orbitBody(w, r, &req) {
			return
		}
		orbitReply(w, struct{}{}, s.setToolStartup(req))
		return
	}
	var a toolRegistration
	if !orbitBody(w, r, &a) {
		return
	}
	svc, err := s.registerTool(a)
	orbitReply(w, svc, err)
}

// Installing a template creates one normal, stopped service. Starting it,
// sharing its port and sending any credentials are separate explicit actions.
func (s *Server) registerTool(a toolRegistration) (Service, error) {
	var svc Service
	plugin, ok := builtinPlugins[a.ID]
	if !ok || !a.Confirm || a.Executable == "" || a.Port < 1024 || !validPort(a.Port) || a.Port == s.port {
		return svc, errors.New("请确认工具及空闲端口")
	}
	if !s.hub.pinPlugin(a.ID) {
		return svc, errors.New("请先启用该插件")
	}
	defer s.hub.unpinPlugin(a.ID)
	if slices.ContainsFunc(s.currentConfig().Services, func(v Service) bool { return v.Port == a.Port }) {
		return svc, errors.New("本机端口已登记，请直接管理已有服务")
	}
	ln, err := net.Listen("tcp4", serveLoopback(a.Port))
	if err != nil {
		return svc, errors.New("端口已被占用或无法使用，请更换端口")
	}
	defer ln.Close()
	spec, ok := launchSpec(a.ID)
	if !ok || spec.binary == "" || findInstalledTool(s.toolsRoot(), spec) != a.Executable {
		return svc, errors.New("工具程序已变化，请重新检测")
	}
	p, err := s.toolProgram(a.ID, a.Port)
	if err != nil {
		return svc, err
	}
	if p.Executable != a.Executable || managedToolID(p) != a.ID {
		return svc, errors.New("启动模板已变化，请重新检测")
	}
	svc = Service{Name: plugin.Name, Port: a.Port, Remote: a.Port, Protocol: "http", Icon: plugin.Mark, Path: spec.page}
	if err = s.mutate(Action{Action: "save", Service: svc, Program: &p, Privileged: true}); err != nil {
		return Service{}, err
	}
	for _, v := range s.currentConfig().Services {
		if v.Port == a.Port {
			return v, nil
		}
	}
	return Service{}, errors.New("服务已变化，请刷新端口 " + strconv.Itoa(a.Port))
}

// Startup is per managed instance, independent of the connector's enabled
// state. It can only refer to an already registered, verified template.
type toolStartup struct {
	Port    int    `json:"port"`
	Managed string `json:"managed"`
	Enabled *bool  `json:"enabled"`
}

func (s *Server) setToolStartup(req toolStartup) error {
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	cfg := s.currentConfig()
	p, ok := cfg.Programs[req.Managed]
	id := managedToolID(p)
	if req.Enabled == nil || !ok || id == "" || req.Managed == "" || !slices.ContainsFunc(cfg.Services, func(v Service) bool { return v.Port == req.Port && v.Managed == req.Managed }) {
		return errors.New("实例已变化，请刷新")
	}
	if *req.Enabled {
		if !s.hub.pinPlugin(id) {
			return errors.New("请先启用插件")
		}
		defer s.hub.unpinPlugin(id)
		if _, err := managedToolEnv(p); err != nil {
			return err
		}
	}
	if p.WithOrbit == *req.Enabled {
		return nil
	}
	p.WithOrbit = *req.Enabled
	cfg.Programs = maps.Clone(cfg.Programs)
	cfg.Programs[req.Managed] = p
	if err := s.save(cfg); err != nil {
		return errors.New("保存启动设置失败")
	}
	s.configMu.Lock()
	s.config = cfg
	s.configMu.Unlock()
	return nil
}

// Reuse the normal permission, identity, conflict, logging and launch path.
// The saved configuration is rechecked after acquiring the write lock.
func (s *Server) startConfiguredTools(ctx context.Context) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		cfg := s.currentConfig()
		skipped := s.updateSkipped()
		for _, svc := range cfg.Services {
			if skipped[svc.Managed] {
				continue
			}
			if ctx.Err() != nil {
				return
			}
			p, ok := cfg.Programs[svc.Managed]
			if !ok || !p.WithOrbit || svc.Managed == "" {
				continue
			}
			id := managedToolID(p)
			if id == "" || !s.hub.pluginEnabled(id) {
				continue
			}
			if err := s.mutate(Action{Action: "start", Service: svc, Port: svc.Port, Privileged: true, ToolStartup: true}); err != nil {
				log.Printf("启动本机工具 %s :%d 失败，请检查服务记录", id, svc.Port)
			}
		}
	}()
	return func() { cancel(); <-done }
}
