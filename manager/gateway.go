package main

import (
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func (s *server) routedNow(ctx context.Context) bool {
	raw, err := os.ReadFile("/proc/sys/net/ipv4/conf/" + s.cfg.LANInterface + "/forwarding")
	if err != nil || strings.TrimSpace(string(raw)) != "1" {
		return false
	}
	raw, err = exec.CommandContext(ctx, "ip", "-4", "route", "show", "default").Output()
	if err != nil {
		return false
	}
	fields := strings.Fields(string(raw))
	found := ""
	for i, field := range fields {
		if field == "dev" && i+1 < len(fields) {
			if found != "" && found != fields[i+1] {
				return false
			}
			found = fields[i+1]
		}
	}
	return found != "" && found != s.cfg.LANInterface
}

func (s *server) checkGatewayConnectivity(ctx context.Context) error {
	// Query the prospective DNS listener before attaching LAN traffic to it.
	packet := make([]byte, 12)
	if _, err := rand.Read(packet[:2]); err != nil {
		return err
	}
	packet[2] = 1
	packet[5] = 1
	for _, label := range []string{"www", "example", "com"} {
		packet = append(packet, byte(len(label)))
		packet = append(packet, []byte(label)...)
	}
	packet = append(packet, 0, 0, 1, 0, 1)
	dialer := net.Dialer{Timeout: 2 * time.Second}
	connection, err := dialer.DialContext(ctx, "udp", net.JoinHostPort(s.cfg.LANIP, "1053"))
	if err != nil {
		return errors.New("DNS 监听端口未就绪")
	}
	_ = connection.SetDeadline(time.Now().Add(5 * time.Second))
	_, err = connection.Write(packet)
	answer := make([]byte, 4096)
	n := 0
	if err == nil {
		n, err = connection.Read(answer)
	}
	connection.Close()
	if err != nil || n < 12 || answer[0] != packet[0] || answer[1] != packet[1] || answer[2]&128 == 0 || answer[3]&15 != 0 || binary.BigEndian.Uint16(answer[6:8]) == 0 {
		return errors.New("DNS 测试未通过，未启用 LAN 接管")
	}
	proxy, _ := url.Parse("http://" + net.JoinHostPort(s.cfg.LANIP, "7890"))
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyURL(proxy)
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 12 * time.Second}
	request, _ := http.NewRequestWithContext(ctx, "GET", "https://www.gstatic.com/generate_204", nil)
	response, err := client.Do(request)
	if err != nil {
		return errors.New("代理 HTTPS 测试未通过，请先选择可用节点")
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if response.StatusCode != 200 && response.StatusCode != 204 {
		return errors.New("代理连通性检查未通过")
	}
	return nil
}

func (s *server) setGateway(ctx context.Context, enabled bool) error {
	if enabled && s.probeGateway == nil {
		return errors.New("缺少网络验收功能，未修改配置")
	}
	if enabled && (!s.cfg.RoutedMode || s.routed == nil || !s.routed(ctx)) {
		return errors.New("当前不是已验证的路由转发模式")
	}
	if !s.running("mihomo") {
		return errors.New("请先启动 Mihomo")
	}
	path := filepath.Join(s.cfg.Control, "mihomo.yaml")
	before, err := os.ReadFile(path)
	if err != nil {
		return errors.New("配置不可读")
	}
	var cfg map[string]any
	if json.Unmarshal(before, &cfg) != nil {
		return errors.New("配置格式无效")
	}
	tun, ok := cfg["tun"].(map[string]any)
	if !ok {
		return errors.New("缺少工具箱 TUN 配置")
	}
	dns, ok := cfg["dns"].(map[string]any)
	if !ok {
		return errors.New("缺少工具箱 DNS 配置")
	}
	oldEnabled := fileExists(filepath.Join(s.cfg.Control, "features", "mihomo-gateway"))
	liveMode := ""
	if raw, e := s.call(ctx, "mihomo", "GET", "/configs", nil); e == nil {
		var live map[string]any
		if json.Unmarshal(raw, &live) == nil {
			liveMode, _ = live["mode"].(string)
			if liveMode != "" {
				cfg["mode"] = liveMode
			}
		}
	}
	tun["enable"] = enabled
	dns["enable"] = enabled
	candidate, _ := json.MarshalIndent(cfg, "", "  ")
	if s.free(s.cfg.Control) < int64(len(candidate))*2+256*1024 {
		return errors.New("配置分区空间不足")
	}
	temporary := filepath.Join(s.cfg.Control, "mihomo.gateway-candidate.json")
	defer os.Remove(temporary)
	if atomicWrite(temporary, candidate) != nil {
		return errors.New("无法写入待验证配置")
	}
	check, cancel := context.WithTimeout(ctx, 25*time.Second)
	err = s.run(check, s.executable("mihomo"), "-t", "-d", s.cfg.MihomoRuntime, "-f", temporary)
	cancel()
	if err != nil {
		return errors.New("Mihomo 配置校验失败")
	}
	if !enabled {
		if marker(filepath.Join(s.cfg.Control, "features"), "mihomo-gateway", false) != nil {
			return errors.New("无法关闭接管标记")
		}
		if s.run(ctx, "/bin/sh", filepath.Join(s.cfg.Control, "gateway.sh"), "detach", "mihomo") != nil {
			return errors.New("路由规则清理失败，请检查安装日志")
		}
	}
	restore := func() bool {
		restored := atomicWrite(path, before) == nil
		revertCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_, e := s.call(revertCtx, "mihomo", "PUT", "/configs?force=true", map[string]string{"path": path})
		restored = restored && e == nil
		if liveMode != "" {
			_, e = s.call(revertCtx, "mihomo", "PATCH", "/configs", map[string]string{"mode": liveMode})
			restored = restored && e == nil
		}
		if marker(filepath.Join(s.cfg.Control, "features"), "mihomo-gateway", oldEnabled) != nil {
			restored = false
		}
		return restored
	}
	if atomicWrite(path, candidate) != nil {
		_ = marker(filepath.Join(s.cfg.Control, "features"), "mihomo-gateway", oldEnabled)
		return errors.New("无法保存配置")
	}
	if _, err = s.call(ctx, "mihomo", "PUT", "/configs?force=true", map[string]string{"path": path}); err != nil {
		if !restore() {
			return errors.New("核心重载失败且回退未完成，需要检查设备")
		}
		return errors.New("核心重载失败，已回退")
	}
	if enabled {
		if err = s.probeGateway(ctx); err != nil {
			if !restore() {
				return errors.New("网络检查失败且回退未完成，需要检查设备")
			}
			return err
		}
	}
	if marker(filepath.Join(s.cfg.Control, "features"), "mihomo-gateway", enabled) != nil {
		_ = restore()
		return errors.New("接管状态保存失败，已尝试回退")
	}
	return nil
}

func (s *server) joinInitial() error {
	path := filepath.Join(s.cfg.Control, "initial-network")
	raw, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	network := strings.TrimSpace(string(raw))
	if !idPattern.MatchString(network) {
		return errors.New("invalid initial network")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	body := map[string]bool{"allowManaged": true, "allowGlobal": false, "allowDefault": false, "allowDNS": false}
	for {
		if _, err = s.call(ctx, "zerotier", "POST", "/network/"+strings.ToLower(network), body); err == nil {
			return os.Remove(path)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}
