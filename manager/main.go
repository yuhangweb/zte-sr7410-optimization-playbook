package main

import (
	"bytes"
	"context"
	"crypto/subtle"
	"crypto/x509"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"gopkg.in/yaml.v3"
)

//go:embed static/*
var assets embed.FS

type settings struct {
	Control         string   `json:"control"`
	State           string   `json:"state"`
	Runtime         string   `json:"runtime"`
	MihomoRuntime   string   `json:"mihomo_runtime"`
	InstallID       string   `json:"install_id"`
	Plugins         []string `json:"plugins"`
	LANInterface    string   `json:"lan_interface"`
	LANIP           string   `json:"lan_ip"`
	LANNetwork      string   `json:"lan_network"`
	WebPort         int      `json:"web_port"`
	RoutedMode      bool     `json:"routed_mode"`
	ZeroTierNetwork string   `json:"zerotier_network"`
}
type route struct {
	Target string  `json:"target"`
	Via    *string `json:"via"`
}
type ztNetwork struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Type      string   `json:"type"`
	Status    string   `json:"status"`
	Device    string   `json:"portDeviceName"`
	Addresses []string `json:"assignedAddresses"`
	Routes    []route  `json:"routes"`
}
type server struct {
	cfg          settings
	token        string
	client       *http.Client
	mu           sync.Mutex
	run          func(context.Context, string, ...string) error
	free         func(string) int64
	demo         bool
	selection    atomic.Value
	routed       func(context.Context) bool
	probeGateway func(context.Context) error
}

var idPattern = regexp.MustCompile(`^[0-9a-fA-F]{16}$`)
var interfacePattern = regexp.MustCompile(`^zt[a-z0-9]{1,13}$`)
var safePath = regexp.MustCompile(`^/[A-Za-z0-9_./-]+$`)

func atomicWrite(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".stk-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = f.Chmod(0600); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
func fileExists(path string) bool { _, err := os.Stat(path); return err == nil }
func marker(root, name string, enabled bool) error {
	path := filepath.Join(root, name)
	if enabled {
		return atomicWrite(path, []byte{})
	}
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
func readSettings(root string) (settings, error) {
	var cfg settings
	raw, err := os.ReadFile(filepath.Join(root, "settings.json"))
	if err != nil {
		return cfg, err
	}
	if json.Unmarshal(raw, &cfg) != nil {
		return cfg, errors.New("invalid settings")
	}
	for _, path := range []string{cfg.Control, cfg.State, cfg.Runtime, cfg.MihomoRuntime} {
		if !safePath.MatchString(path) || filepath.Clean(path) != path || path == "/" {
			return cfg, errors.New("unsafe configured path")
		}
	}
	if cfg.Control != root || cfg.WebPort < 1024 || cfg.WebPort > 65535 {
		return cfg, errors.New("invalid management endpoint")
	}
	owner, err := os.ReadFile(filepath.Join(root, ".owner"))
	if err != nil || strings.TrimSpace(string(owner)) != cfg.InstallID {
		return cfg, errors.New("installation owner mismatch")
	}
	return cfg, nil
}
func (s *server) installed(plugin string) bool {
	for _, p := range s.cfg.Plugins {
		if p == plugin {
			return true
		}
	}
	return false
}
func (s *server) executable(plugin string) string {
	if plugin == "mihomo" {
		return filepath.Join(s.cfg.MihomoRuntime, "mihomo")
	}
	return filepath.Join(s.cfg.Runtime, "zerotier", "zerotier-one")
}
func (s *server) running(plugin string) bool {
	if s.demo {
		return s.installed(plugin)
	}
	raw, err := os.ReadFile(filepath.Join(s.cfg.Runtime, "pids", plugin))
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid < 2 {
		return false
	}
	target, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", pid))
	return err == nil && target == s.executable(plugin)
}
func (s *server) call(ctx context.Context, plugin, method, path string, body any) (json.RawMessage, error) {
	host, port, header, token := s.cfg.LANIP, 9090, "Authorization", "Bearer "+s.token
	if plugin == "zerotier" {
		host, port, header = "127.0.0.1", 9993, "X-ZT1-Auth"
		raw, err := os.ReadFile(filepath.Join(s.cfg.State, "zerotier", "authtoken.secret"))
		if err != nil {
			return nil, errors.New("service not ready")
		}
		token = strings.TrimSpace(string(raw))
	}
	var input io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		input = bytes.NewReader(raw)
	}
	target := "http://" + net.JoinHostPort(host, strconv.Itoa(port)) + path
	req, err := http.NewRequestWithContext(ctx, method, target, input)
	if err != nil {
		return nil, err
	}
	req.Header.Set(header, token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	response, err := s.client.Do(req)
	if err != nil {
		return nil, errors.New("service not reachable")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1024*1024+1))
	if err != nil || len(raw) > 1024*1024 {
		return nil, errors.New("service response too large")
	}
	if response.StatusCode != 200 && response.StatusCode != 204 {
		return nil, errors.New("service rejected request")
	}
	if len(raw) == 0 {
		return json.RawMessage(`{}`), nil
	}
	if !json.Valid(raw) {
		return nil, errors.New("invalid service response")
	}
	return raw, nil
}
func (s *server) networks(ctx context.Context) ([]ztNetwork, error) {
	if s.demo {
		return []ztNetwork{{ID: "0123456789abcdef", Name: "示例网络", Type: "PRIVATE", Status: "OK", Device: "ztdemo", Addresses: []string{"10.23.0.2/24"}}}, nil
	}
	if !s.running("zerotier") {
		return []ztNetwork{}, nil
	}
	raw, err := s.call(ctx, "zerotier", "GET", "/network", nil)
	if err != nil {
		return nil, err
	}
	var result []ztNetwork
	err = json.Unmarshal(raw, &result)
	return result, err
}
func lanBinding(network ztNetwork, lan string) (string, error) {
	if network.Status != "OK" || network.Type != "PRIVATE" || !interfacePattern.MatchString(network.Device) {
		return "", errors.New("LAN gateway requires an authorized private network")
	}
	local, err := netip.ParsePrefix(lan)
	if err != nil || !local.Addr().Is4() {
		return "", errors.New("invalid LAN prefix")
	}
	for _, address := range network.Addresses {
		overlay, err := netip.ParsePrefix(address)
		if err != nil || !overlay.Addr().Is4() {
			continue
		}
		if overlay.Bits() < 8 || overlay.Bits() > 30 || overlay.Overlaps(local) {
			return "", errors.New("virtual subnet overlaps the physical LAN or is unsupported")
		}
		return "ZT_IF='" + network.Device + "'\nZT_NETWORK='" + overlay.Masked().String() + "'\n", nil
	}
	return "", errors.New("the network has no assigned IPv4 address")
}
func (s *server) refreshBinding(ctx context.Context) error {
	target := filepath.Join(s.cfg.Runtime, "zt-lan.env")
	if !fileExists(filepath.Join(s.cfg.Control, "features", "zerotier-lan")) {
		_ = os.Remove(target)
		return nil
	}
	networks, err := s.networks(ctx)
	if err != nil {
		_ = os.Remove(target)
		return err
	}
	for _, network := range networks {
		if network.ID == s.cfg.ZeroTierNetwork {
			binding, err := lanBinding(network, s.cfg.LANNetwork)
			if err != nil {
				_ = os.Remove(target)
				return err
			}
			old, _ := os.ReadFile(target)
			if string(old) != binding {
				return atomicWrite(target, []byte(binding))
			}
			return nil
		}
	}
	_ = os.Remove(target)
	return errors.New("selected network is not joined")
}
func reply(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func failure(w http.ResponseWriter, status int, text string) {
	reply(w, status, map[string]any{"ok": false, "message": text})
}
func (s *server) authorized(r *http.Request) bool {
	expected := "Bearer " + s.token
	return len(s.token) >= 24 && subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte(expected)) == 1
}
func (s *server) sysinfo(w http.ResponseWriter, r *http.Request) {
	path := filepath.Join(s.cfg.Control, "sysinfo.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		failure(w, 503, "系统信息尚未采集")
		return
	}
	var value any
	if json.Unmarshal(raw, &value) != nil || len(raw) > 256*1024 {
		failure(w, 502, "系统信息格式无效")
		return
	}
	reply(w, 200, map[string]any{"ok": true, "sysinfo": value})
}
func (s *server) status(w http.ResponseWriter, r *http.Request) {
	result := map[string]any{"ok": true, "model": "SR7410", "version": "0.1.0", "demo": s.demo, "lanNetwork": s.cfg.LANNetwork, "webPort": s.cfg.WebPort, "routedMode": s.cfg.RoutedMode}
	// 增强:订阅列表与定时配置(URL 明文仅在管理页面展示,需密钥)
	st := loadSubState(s)
	masked := make([]subEntry, len(st.Subscriptions))
	copy(masked, st.Subscriptions)
	for i := range masked { masked[i].URL = shortURL(masked[i].URL) }
	result["subscriptions"] = masked
	result["subscriptionSchedule"] = st.Schedule
	// YAML 编辑:读取当前配置
	if raw, e := os.ReadFile(filepath.Join(s.cfg.Control, "mihomo.yaml")); e == nil {
		result["mihomoYaml"] = string(raw)
	}
	for _, plugin := range []string{"mihomo", "zerotier"} {
		state := map[string]any{"installed": s.installed(plugin), "running": s.running(plugin), "autostart": fileExists(filepath.Join(s.cfg.Control, "autostart", plugin))}
		if s.demo {
			state["autostart"] = true
		}
		if plugin == "mihomo" {
			state["cnRoutes"] = fileExists(filepath.Join(s.cfg.Control, "cn-ipv4.txt"))
			state["dashboard"] = "http://" + net.JoinHostPort(s.cfg.LANIP, "9090") + "/ui/"
			state["gatewayRequested"] = fileExists(filepath.Join(s.cfg.Control, "features", "mihomo-gateway"))
			state["gatewayActive"] = fileExists(filepath.Join(s.cfg.Runtime, "gateway", "mihomo.active"))
			if s.demo {
				state["version"] = "demo"
				state["mode"] = "rule"
			} else if s.running(plugin) {
				if raw, err := s.call(r.Context(), plugin, "GET", "/version", nil); err == nil {
					var v map[string]any
					_ = json.Unmarshal(raw, &v)
					state["version"] = v["version"]
				}
				if raw, err := s.call(r.Context(), plugin, "GET", "/configs", nil); err == nil {
					var v map[string]any
					_ = json.Unmarshal(raw, &v)
					state["mode"] = v["mode"]
				}
			}
		} else {
			selected, _ := s.selection.Load().(string)
			state["gatewayNetworkId"] = selected
			state["lanRequested"] = fileExists(filepath.Join(s.cfg.Control, "features", "zerotier-lan"))
			state["lanActive"] = fileExists(filepath.Join(s.cfg.Runtime, "gateway", "zerotier.active"))
			if s.demo {
				state["nodeId"] = "0123456789"
				state["online"] = true
				state["version"] = "demo"
			} else {
				if raw, err := os.ReadFile(filepath.Join(s.cfg.State, "zerotier", "identity.public")); err == nil && len(raw) >= 10 {
					state["nodeId"] = string(raw[:10])
				}
				if s.running(plugin) {
					if raw, err := s.call(r.Context(), plugin, "GET", "/status", nil); err == nil {
						var v map[string]any
						_ = json.Unmarshal(raw, &v)
						for _, key := range []string{"online", "version", "tcpFallbackActive"} {
							state[key] = v[key]
						}
					}
				}
			}
			networks, err := s.networks(r.Context())
			if err == nil {
				state["networks"] = networks
			} else {
				state["networks"] = []ztNetwork{}
				state["message"] = "ZeroTier 暂未就绪"
			}
		}
		result[plugin] = state
	}
	reply(w, 200, result)
}
func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; frame-src http://"+s.cfg.LANIP+":9090; script-src 'self'; style-src 'self'; object-src 'none'")
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		sub, _ := fs.Sub(assets, "static")
		http.FileServer(http.FS(sub)).ServeHTTP(w, r)
		return
	}
	expectedOrigin := "http://" + net.JoinHostPort(s.cfg.LANIP, strconv.Itoa(s.cfg.WebPort))
	if origin := r.Header.Get("Origin"); origin != "" && origin != expectedOrigin {
		failure(w, 403, "网页来源不允许")
		return
	}
	if !s.authorized(r) {
		failure(w, 401, "请填写本机工具箱管理密钥")
		return
	}
	if r.Method == "GET" && r.URL.Path == "/api/status" {
		s.status(w, r)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/api/config/yaml" {
		raw, e := os.ReadFile(filepath.Join(s.cfg.Control, "mihomo.yaml"))
		if e != nil { failure(w, 404, "配置文件不可读"); return }
		reply(w, 200, map[string]any{"ok": true, "yaml": string(raw)})
		return
	}
	if r.Method == "GET" && r.URL.Path == "/api/merge" {
		raw, e := os.ReadFile(mergePath(s))
		content := string(raw)
		if e != nil || strings.TrimSpace(content) == "" { content = mergeDefaultExample() }
		reply(w, 200, map[string]any{"ok": true, "merge": content})
		return
	}
	if r.Method == "GET" && r.URL.Path == "/api/sysinfo" {
		s.sysinfo(w, r)
		return
	}
	if r.Method != "POST" {
		failure(w, 405, "不支持的请求方法")
		return
	}
	if s.demo {
		failure(w, 409, "这是演示页面，不会修改设备")
		return
	}
	if !s.mu.TryLock() {
		failure(w, 409, "另一个操作正在进行")
		return
	}
	defer s.mu.Unlock()
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	var input struct {
		Plugin    string   `json:"plugin"`
		Action    string   `json:"action"`
		Enabled   *bool    `json:"enabled"`
		NetworkID string   `json:"networkId"`
		URL       string   `json:"url"`
		URLs      []string `json:"urls"`
		Index     *int     `json:"index"`
		Time      string   `json:"time"`
		Payload   string   `json:"payload"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil {
		failure(w, 400, "请求格式无效")
		return
	}
	var extra any
	if decoder.Decode(&extra) != io.EOF {
		failure(w, 400, "请求包含多余内容")
		return
	}
	switch r.URL.Path {
	case "/api/service":
		if !s.installed(input.Plugin) || (input.Action != "start" && input.Action != "stop" && input.Action != "restart") {
			failure(w, 400, "插件或操作无效")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
		defer cancel()
		if s.run(ctx, "/bin/sh", filepath.Join(s.cfg.Control, "service.sh"), input.Action, input.Plugin) != nil {
			failure(w, 503, "服务操作未完成，请刷新检查")
			return
		}
	case "/api/autostart":
		if input.Enabled == nil {
			failure(w, 400, "需要明确的 enabled 参数")
			return
		}
		if !s.installed(input.Plugin) {
			failure(w, 400, "插件无效")
			return
		}
		if marker(filepath.Join(s.cfg.Control, "autostart"), input.Plugin, *input.Enabled) != nil {
			failure(w, 507, "无法保存自启设置")
			return
		}
	case "/api/zerotier/network":
		if !s.installed("zerotier") || !idPattern.MatchString(input.NetworkID) || (input.Action != "join" && input.Action != "leave") {
			failure(w, 400, "请输入有效的 16 位 Network ID")
			return
		}
		method := "POST"
		if input.Action == "leave" {
			method = "DELETE"
		}
		body := map[string]bool{"allowManaged": true, "allowGlobal": false, "allowDefault": false, "allowDNS": false}
		if _, err := s.call(r.Context(), "zerotier", method, "/network/"+strings.ToLower(input.NetworkID), body); err != nil {
			failure(w, 503, "ZeroTier 未就绪或拒绝请求")
			return
		}
	case "/api/zerotier/lan":
		if input.Enabled == nil {
			failure(w, 400, "需要明确的 enabled 参数")
			return
		}
		if !s.installed("zerotier") {
			failure(w, 400, "ZeroTier 未安装")
			return
		}
		if *input.Enabled && (!s.cfg.RoutedMode || s.routed == nil || !s.routed(r.Context())) {
			failure(w, 409, "局域网网关仅支持已验证的路由模式")
			return
		}
		if *input.Enabled {
			if !idPattern.MatchString(input.NetworkID) {
				failure(w, 400, "Network ID 无效")
				return
			}
			networks, err := s.networks(r.Context())
			if err != nil {
				failure(w, 503, "ZeroTier 未就绪")
				return
			}
			found := false
			for _, n := range networks {
				if n.ID == strings.ToLower(input.NetworkID) {
					if _, err = lanBinding(n, s.cfg.LANNetwork); err != nil {
						failure(w, 409, "需要已授权的私有网络，且虚拟网段不能与 LAN 重叠")
						return
					}
					found = true
				}
			}
			if !found {
				failure(w, 409, "请先加入此网络")
				return
			}
			next := s.cfg
			next.ZeroTierNetwork = strings.ToLower(input.NetworkID)
			raw, _ := json.MarshalIndent(next, "", "  ")
			if atomicWrite(filepath.Join(s.cfg.Control, "settings.json"), raw) != nil {
				failure(w, 507, "无法保存网关设置")
				return
			}
			s.selection.Store(next.ZeroTierNetwork)
		}
		if marker(filepath.Join(s.cfg.Control, "features"), "zerotier-lan", *input.Enabled) != nil {
			failure(w, 507, "无法保存网关设置")
			return
		}
		_ = s.refreshBinding(r.Context())
	case "/api/mihomo/gateway":
		if input.Enabled == nil {
			failure(w, 400, "需要明确的 enabled 参数")
			return
		}
		if !s.installed("mihomo") {
			failure(w, 400, "Mihomo 未安装")
			return
		}
		if err := s.setGateway(r.Context(), *input.Enabled); err != nil {
			failure(w, 409, err.Error())
			return
		}
	case "/api/subscription":
		// 单订阅导入统一走全量导入逻辑：老的 subscription() 只提取节点会覆盖
		// TUN/DNS/fake-ip 等 app-owned 字段，导致网关模式和 DNS 失效（google 打不开）。
		if !s.installed("mihomo") {
			failure(w, 400, "Mihomo 未安装")
			return
		}
		if _, e := validSubURL(input.URL); e != nil {
			failure(w, 400, "订阅 URL 无效"); return
		}
		st := loadSubState(s)
		found := false
		for _, e := range st.Subscriptions { if e.URL == input.URL { found = true } }
		if !found {
			st.Subscriptions = []subEntry{{URL: input.URL, Enabled: true, AddedAt: beijingTime(time.Now())}}
		} else {
			// 已存在则只保留这一个，作为单订阅导入
			for _, e := range st.Subscriptions {
				if e.URL == input.URL { st.Subscriptions = []subEntry{e}; break }
			}
		}
		if e := saveSubState(s, st); e != nil { failure(w, 507, "无法保存订阅"); return }
		refreshCtx, refreshCancel := context.WithTimeout(r.Context(), 4*time.Minute)
		defer refreshCancel()
		count, _, err := s.refreshSubscriptions(refreshCtx)
		if err != nil { failure(w, 400, err.Error()); return }
		reply(w, 200, map[string]any{"ok": true, "count": count})
		return
	case "/api/subscriptions":
		// 保存多个订阅地址(覆盖列表)
		st := loadSubState(s)
		entries := []subEntry{}
		for _, raw := range input.URLs {
			u, e := validSubURL(raw)
			if e != nil { failure(w, 400, "订阅 URL 无效: "+shortURL(raw)); return }
			entries = append(entries, subEntry{URL: u.String(), Enabled: true, AddedAt: beijingTime(time.Now())})
		}
		sortSubEntries(entries)
		st.Subscriptions = entries
		if e := saveSubState(s, st); e != nil { failure(w, 507, "无法保存订阅列表"); return }
		reply(w, 200, map[string]any{"ok": true, "count": len(entries)})
		return
	case "/api/subscription/refresh":
		if !s.installed("mihomo") { failure(w, 400, "Mihomo 未安装"); return }
		ctx, cancel := context.WithTimeout(r.Context(), 4*time.Minute)
		defer cancel()
		count, warns, err := s.refreshSubscriptions(ctx)
		if err != nil { failure(w, 400, err.Error()); return }
		reply(w, 200, map[string]any{"ok": true, "count": count, "warnings": warns})
		return
	case "/api/subscription/schedule":
		if input.Enabled == nil { failure(w, 400, "需要 enabled 参数"); return }
		st := loadSubState(s)
		if input.Enabled != nil && *input.Enabled {
			h, m, e := parseHourMinute(input.Time)
			if e != nil { failure(w, 400, e.Error()); return }
			st.Schedule.Hour, st.Schedule.Minute = h, m
		}
		st.Schedule.Enabled = *input.Enabled
		if e := saveSubState(s, st); e != nil { failure(w, 507, "无法保存定时设置"); return }
		reply(w, 200, map[string]any{"ok": true})
		return
	case "/api/config/yaml":
		// GET 在下面单独处理; 这里处理 PUT 保存
		if input.Payload == "" { failure(w, 400, "配置内容不能为空"); return }
		if len(input.Payload) > 2*1024*1024 { failure(w, 400, "配置超过 2 MiB"); return }
		var probe map[string]any
		if json.Unmarshal([]byte(input.Payload), &probe) != nil { failure(w, 400, "配置必须是有效 JSON"); return }
		path := filepath.Join(s.cfg.Control, "mihomo.yaml")
		if err := s.applyConfigSafely(r.Context(), path, []byte(input.Payload)); err != nil {
			failure(w, 409, err.Error()); return
		}
		reply(w, 200, map[string]any{"ok": true})
		return
	case "/api/config/merge":
		// 保存 merge.yaml（YAML 文本，允许注释）
		if len(input.Payload) > 512*1024 { failure(w, 400, "merge 内容过大"); return }
		var probe map[string]any
		if yaml.Unmarshal([]byte(input.Payload), &probe) != nil { failure(w, 400, "merge 不是有效的 YAML"); return }
		if atomicWrite(mergePath(s), []byte(input.Payload)) != nil { failure(w, 507, "无法保存 merge.yaml"); return }
		reply(w, 200, map[string]any{"ok": true})
		return
	case "/api/merge/apply":
		// 重新应用 merge 到当前配置（不重新下载订阅），校验+重载+回滚
		if !s.installed("mihomo") { failure(w, 400, "Mihomo 未安装"); return }
		mm, e := loadMerge(s)
		if e != nil { failure(w, 400, e.Error()); return }
		path := filepath.Join(s.cfg.Control, "mihomo.yaml")
		before, er := os.ReadFile(path)
		if er != nil { failure(w, 404, "配置不可读"); return }
		_ = before
		var cfg map[string]any
		if json.Unmarshal(before, &cfg) != nil { failure(w, 400, "当前配置不是有效 JSON"); return }
		applyMerge(cfg, mm)
		merged, _ := json.MarshalIndent(cfg, "", "  ")
		if err := s.applyConfigSafely(r.Context(), path, merged); err != nil {
			failure(w, 400, err.Error()); return
		}
		reply(w, 200, map[string]any{"ok": true})
		return
	default:
		failure(w, 404, "接口不存在")
		return
	}
	reply(w, 200, map[string]any{"ok": true})
}

// applyConfigSafely 安全地应用配置：file版校验结构 -> 写盘 -> 重启核心 -> 失败回滚。
// 用进程重启代替 reload API：当前配置含 http rule-provider，reload 会阻塞等待
// 规则下载（外网不通时超时），而重启是后台异步下载不阻塞。
func (s *server) applyConfigSafely(ctx context.Context, path string, payload []byte) error {
	var cfg map[string]any
	if json.Unmarshal(payload, &cfg) != nil {
		return errors.New("配置不是有效 JSON")
	}
	before, err := os.ReadFile(path)
	if err != nil {
		return errors.New("原配置不可读")
	}
	// 校验版：http rule-provider 临时改 file，只验结构不下载
	validateCfg := deepCopyMap(cfg)
	if rps, ok := validateCfg["rule-providers"].(map[string]any); ok {
		for name, rp := range rps {
			if rm, ok := rp.(map[string]any); ok && rm["type"] == "http" {
				rm["type"] = "file"
				rm["path"] = filepath.Join(s.cfg.MihomoRuntime, "ruleset", name+".yaml")
				delete(rm, "url"); delete(rm, "proxy"); delete(rm, "interval")
				rps[name] = rm
			}
		}
	}
	validateJSON, _ := json.MarshalIndent(validateCfg, "", "  ")
	candidate := filepath.Join(s.cfg.Control, "mihomo.safe.candidate.json")
	defer os.Remove(candidate)
	if atomicWrite(candidate, validateJSON) != nil {
		return errors.New("无法写入候选配置")
	}
	check, cancel := context.WithTimeout(ctx, 40*time.Second)
	out, verr := exec.CommandContext(check, s.executable("mihomo"), "-t", "-d", s.cfg.MihomoRuntime, "-f", candidate).CombinedOutput()
	cancel()
	if verr != nil {
		detail := strings.TrimSpace(string(out))
		if len(detail) > 200 { detail = detail[len(detail)-200:] }
		return errors.New("配置校验失败：" + detail)
	}
	if atomicWrite(path, payload) != nil {
		return errors.New("无法写入配置")
	}
	rollback := func() {
		_ = atomicWrite(path, before)
		if s.running("mihomo") {
			restartCtx, restartCancel := context.WithTimeout(context.Background(), 90*time.Second)
			_ = s.run(restartCtx, "/bin/sh", filepath.Join(s.cfg.Control, "service.sh"), "restart", "mihomo")
			restartCancel()
		}
	}
	if s.running("mihomo") {
		restartCtx, restartCancel := context.WithTimeout(ctx, 90*time.Second)
		rerr := s.run(restartCtx, "/bin/sh", filepath.Join(s.cfg.Control, "service.sh"), "restart", "mihomo")
		restartCancel()
		if rerr != nil {
			rollback()
			return errors.New("核心重启失败，已尝试回滚：" + rerr.Error())
		}
		go s.refreshAllRuleProviders()
	}
	return nil
}

func (s *server) subscription(ctx context.Context, address string) (int, error) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || (u.Scheme != "https" && u.Scheme != "http") || len(address) > 4096 {
		return 0, errors.New("订阅 URL 无效")
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	req.Header.Set("User-Agent", "Clash.Meta")
	response, err := s.client.Do(req)
	if err != nil {
		return 0, errors.New("订阅下载失败，请检查网络与证书")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 256*1024+1))
	if err != nil || response.StatusCode != 200 || len(raw) > 256*1024 {
		return 0, errors.New("订阅下载失败或超过 256 KiB 限制")
	}
	var incoming struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if yaml.Unmarshal(raw, &incoming) != nil || len(incoming.Proxies) == 0 || len(incoming.Proxies) > 2000 {
		return 0, errors.New("需要包含 proxies 列表的 Clash/Mihomo YAML")
	}
	names := map[string]bool{}
	for _, p := range incoming.Proxies {
		name, nok := p["name"].(string)
		kind, kok := p["type"].(string)
		if !nok || !kok || name == "" || kind == "" || names[name] {
			return 0, errors.New("订阅节点名称或类型无效")
		}
		names[name] = true
	}
	cache, err := yaml.Marshal(map[string]any{"proxies": incoming.Proxies})
	if err != nil {
		return 0, errors.New("无法转换订阅")
	}
	if s.free(s.cfg.State) < int64(len(cache))*2+192*1024 {
		return 0, errors.New("持久存储空间不足，未修改现有配置")
	}
	path := filepath.Join(s.cfg.Control, "mihomo.yaml")
	before, err := os.ReadFile(path)
	if err != nil {
		return 0, errors.New("本机配置不可读")
	}
	var cfg map[string]any
	if json.Unmarshal(before, &cfg) != nil {
		return 0, errors.New("需要由工具箱管理的 JSON/YAML 配置")
	}
	candidateCache := filepath.Join(s.cfg.State, "subscription.candidate.yaml")
	cachePath := filepath.Join(s.cfg.State, "subscription.yaml")
	candidatePath := filepath.Join(s.cfg.Control, "mihomo.candidate.json")
	defer os.Remove(candidateCache)
	defer os.Remove(candidatePath)
	providers, _ := cfg["proxy-providers"].(map[string]any)
	if providers == nil {
		providers = map[string]any{}
	}
	providers["subscription"] = map[string]any{"type": "file", "path": candidateCache, "interval": 300}
	cfg["proxy-providers"] = providers
	groups, _ := cfg["proxy-groups"].([]any)
	found := false
	for _, g := range groups {
		group, ok := g.(map[string]any)
		if !ok {
			continue
		}
		if group["name"] == "PROXY" {
			group["use"] = []any{"subscription"}
			found = true
		}
	}
	if !found {
		groups = append(groups, map[string]any{"name": "PROXY", "type": "select", "use": []any{"subscription"}})
	}
	cfg["proxy-groups"] = groups
	candidate, _ := json.MarshalIndent(cfg, "", "  ")
	if s.free(s.cfg.Control) < int64(len(candidate))*2+256*1024 {
		return 0, errors.New("启动配置分区空间不足，原配置保持不变")
	}
	if atomicWrite(candidateCache, cache) != nil || atomicWrite(candidatePath, candidate) != nil {
		return 0, errors.New("无法写入待验证配置")
	}
	check, cancel := context.WithTimeout(ctx, 30*time.Second)
	err = s.run(check, s.executable("mihomo"), "-t", "-d", s.cfg.MihomoRuntime, "-f", candidatePath)
	cancel()
	if err != nil {
		return 0, errors.New("Mihomo 校验失败，原配置保持不变")
	}
	oldCache, _ := os.ReadFile(cachePath)
	oldCacheExists := fileExists(cachePath)
	providers["subscription"].(map[string]any)["path"] = cachePath
	committed, _ := json.MarshalIndent(cfg, "", "  ")
	rollback := func() {
		_ = atomicWrite(path, before)
		if oldCacheExists {
			_ = atomicWrite(cachePath, oldCache)
		} else {
			_ = os.Remove(cachePath)
		}
		if s.running("mihomo") {
			_, _ = s.call(context.Background(), "mihomo", "PUT", "/configs?force=true", map[string]string{"path": path})
		}
	}
	if atomicWrite(cachePath, cache) != nil || atomicWrite(path, committed) != nil {
		rollback()
		return 0, errors.New("保存失败，已尝试恢复原配置")
	}
	if s.running("mihomo") {
		if _, err = s.call(ctx, "mihomo", "PUT", "/configs?force=true", map[string]string{"path": path}); err != nil {
			rollback()
			return 0, errors.New("核心重载失败，已尝试恢复原配置")
		}
	}
	// Store the URL privately for an explicit future refresh, never return it in status.
	_ = atomicWrite(filepath.Join(s.cfg.State, "subscription.url"), []byte(u.String()))
	return len(incoming.Proxies), nil
}

func (s *server) prepare(plugin, lan string) error {
	prefix, err := netip.ParsePrefix(lan)
	if err != nil || !prefix.Addr().Is4() {
		return errors.New("invalid LAN address")
	}
	s.cfg.LANIP = prefix.Addr().String()
	s.cfg.LANNetwork = prefix.Masked().String()
	if err = os.MkdirAll(s.cfg.Runtime, 0700); err != nil {
		return err
	}
	env := "LAN_IP='" + s.cfg.LANIP + "'\nLAN_NETWORK='" + s.cfg.LANNetwork + "'\nLAN_CIDR='" + prefix.String() + "'\n"
	if err = atomicWrite(filepath.Join(s.cfg.Runtime, "lan.env"), []byte(env)); err != nil {
		return err
	}
	if plugin == "manager" {
		return nil
	}
	if !s.installed(plugin) {
		return errors.New("plugin not installed")
	}
	if plugin == "zerotier" {
		home := filepath.Join(s.cfg.State, "zerotier")
		peers := filepath.Join(s.cfg.Runtime, "cache", "zerotier-peers")
		if err = os.MkdirAll(peers, 0700); err != nil {
			return err
		}
		if err = os.MkdirAll(home, 0700); err != nil {
			return err
		}
		link := filepath.Join(home, "peers.d")
		if existing, e := os.Readlink(link); e == nil {
			if existing != peers {
				return errors.New("unexpected peers cache link")
			}
		} else {
			if _, e = os.Lstat(link); !os.IsNotExist(e) {
				return errors.New("existing peers cache requires review")
			}
			if err = os.Symlink(peers, link); err != nil {
				return err
			}
		}
		config := map[string]any{"settings": map[string]any{"portMappingEnabled": false, "allowManagementFrom": []string{"127.0.0.1/32", "::1/128"}, "interfacePrefixBlacklist": []string{"stk-tun"}, "cpuPinningEnabled": false, "enableMetrics": false}}
		raw, _ := json.Marshal(config)
		return atomicWrite(filepath.Join(home, "local.conf"), raw)
	}
	path := filepath.Join(s.cfg.Control, "mihomo.yaml")
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var cfg map[string]any
	if json.Unmarshal(raw, &cfg) != nil {
		return errors.New("invalid managed Mihomo config")
	}
	cfg["bind-address"] = s.cfg.LANIP
	cfg["external-controller"] = s.cfg.LANIP + ":9090"
	data, _ := json.MarshalIndent(cfg, "", "  ")
	if err = atomicWrite(path, data); err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Join(s.cfg.MihomoRuntime, "providers"), 0700); err != nil {
		return err
	}
	for _, name := range []string{"GeoSite.dat", "geoip.metadb", "Country.mmdb", "ASN.mmdb"} {
		target := filepath.Join(s.cfg.Runtime, "geodata", name)
		if !fileExists(target) {
			continue
		}
		link := filepath.Join(s.cfg.MihomoRuntime, name)
		if old, e := os.Readlink(link); e == nil {
			if old != target {
				return errors.New("unexpected geodata link")
			}
		} else {
			if _, e = os.Lstat(link); !os.IsNotExist(e) {
				return errors.New("geodata path already exists")
			}
			if e = os.Symlink(target, link); e != nil {
				return e
			}
		}
	}
	cache := filepath.Join(s.cfg.State, "mihomo.cache.db")
	if !fileExists(cache) {
		if err = atomicWrite(cache, []byte{}); err != nil {
			return err
		}
	}
	link := filepath.Join(s.cfg.MihomoRuntime, "cache.db")
	if destination, e := os.Readlink(link); e == nil {
		if destination != cache {
			return errors.New("unexpected core cache link")
		}
	} else {
		if _, e = os.Lstat(link); !os.IsNotExist(e) {
			return errors.New("unexpected core cache file")
		}
		if err = os.Symlink(cache, link); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return s.run(ctx, s.executable("mihomo"), "-t", "-d", s.cfg.MihomoRuntime, "-f", path)
}
func freeSpace(path string) int64 {
	out, err := exec.Command("df", "-k", path).Output()
	if err != nil {
		return 0
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 6 {
		return 0
	}
	n, err := strconv.ParseInt(fields[len(fields)-3], 10, 64)
	if err != nil {
		return 0
	}
	return n * 1024
}
func main() {
	root := flag.String("root", "", "control directory")
	lan := flag.String("lan", "", "current LAN address/prefix")
	prepare := flag.String("prepare", "", "prepare one service")
	joinConfigured := flag.Bool("join-configured", false, "join the explicitly configured initial ZeroTier network once")
	demo := flag.Bool("demo", false, "serve synthetic read-only demo on loopback")
	demoPort := flag.Int("demo-port", 18080, "demo port")
	version := flag.Bool("version", false, "print version")
	flag.Parse()
	if *version {
		fmt.Println("0.1.0")
		return
	}
	var cfg settings
	var err error
	token := ""
	if *demo {
		cfg = settings{LANIP: "127.0.0.1", LANNetwork: "192.0.2.0/24", WebPort: *demoPort, Plugins: []string{"mihomo", "zerotier"}}
		token = "TEST_ONLY_DEMO_TOKEN_CHANGE_ME"
	} else {
		cfg, err = readSettings(*root)
		if err != nil {
			fmt.Fprintln(os.Stderr, "cannot read owned toolkit settings")
			os.Exit(1)
		}
		raw, e := os.ReadFile(filepath.Join(cfg.Control, "manager.token"))
		if e != nil {
			fmt.Fprintln(os.Stderr, "management token unavailable")
			os.Exit(1)
		}
		token = strings.TrimSpace(string(raw))
		prefix, e := netip.ParsePrefix(*lan)
		if e != nil || !prefix.Addr().Is4() {
			fmt.Fprintln(os.Stderr, "valid LAN address is required")
			os.Exit(1)
		}
		cfg.LANIP = prefix.Addr().String()
		cfg.LANNetwork = prefix.Masked().String()
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	if !*demo {
		if raw, e := os.ReadFile(filepath.Join(cfg.Runtime, "manager", "ca.pem")); e == nil {
			roots := x509.NewCertPool()
			if roots.AppendCertsFromPEM(raw) {
				x509.SetFallbackRoots(roots)
			}
		}
	}
	s := &server{cfg: cfg, token: token, demo: *demo, free: freeSpace, client: &http.Client{Transport: transport, Timeout: 20 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 5 || (r.URL.Scheme != "http" && r.URL.Scheme != "https") {
			return errors.New("redirect rejected")
		}
		return nil
	}}}
	s.run = func(ctx context.Context, program string, args ...string) error {
		command := exec.CommandContext(ctx, program, args...)
		command.Env = append(os.Environ(), "SAFE_PATHS="+cfg.Control+":"+cfg.State+":"+cfg.Runtime+":"+cfg.MihomoRuntime, "SSL_CERT_FILE="+filepath.Join(cfg.Runtime, "manager", "ca.pem"))
		return command.Run()
	}
	s.selection.Store(cfg.ZeroTierNetwork)
	s.routed = s.routedNow
	s.probeGateway = s.checkGatewayConnectivity
	if *prepare != "" {
		if err = s.prepare(*prepare, *lan); err != nil {
			fmt.Fprintln(os.Stderr, "service preparation failed")
			os.Exit(1)
		}
		return
	}
	if *joinConfigured {
		if err = s.joinInitial(); err != nil {
			fmt.Fprintln(os.Stderr, "initial network request failed")
			os.Exit(1)
		}
		return
	}
	if !*demo {
		go func() {
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			for range ticker.C {
				func() {
					s.mu.Lock()
					defer s.mu.Unlock()
					ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
					defer cancel()
					_ = s.refreshBinding(ctx)
				}()
			}
		}()
		// 增强:定时刷新订阅
		go func() {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s.scheduleLoop(ctx)
		}()
	}
	listener, err := net.Listen("tcp4", net.JoinHostPort(cfg.LANIP, strconv.Itoa(cfg.WebPort)))
	if err != nil {
		fmt.Fprintln(os.Stderr, "management listener unavailable")
		os.Exit(1)
	}
	httpServer := &http.Server{Handler: s, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 75 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	if err = httpServer.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
		fmt.Fprintln(os.Stderr, "management service stopped")
		os.Exit(1)
	}
}
