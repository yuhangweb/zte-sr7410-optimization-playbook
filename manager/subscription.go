package main

// 本文件为 SR7410 Toolkit 功能增强：
//   - 多订阅地址管理（保存/删除/一键更新）
//   - 定时刷新订阅（每天 HH:MM）
//   - 直接编辑 mihomo.yaml
//
// 设计原则：不改动原有 subscription() 的单订阅逻辑（保持兼容），
// 新功能用独立的状态文件与函数实现；所有写入走 atomicWrite，
// 刷新复用核心的 mihomo -t 校验 + 回滚机制。

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

type subEntry struct {
	URL      string `json:"url"`
	Name     string `json:"name,omitempty"`
	Enabled  bool   `json:"enabled"`
	AddedAt  string `json:"addedAt,omitempty"`
	LastOK   string `json:"lastOk,omitempty"`
	LastCount int   `json:"lastCount,omitempty"`
	LastErr  string `json:"lastErr,omitempty"`
}

type subState struct {
	Subscriptions []subEntry `json:"subscriptions"`
	Schedule      struct {
		Enabled bool   `json:"enabled"`
		Hour    int    `json:"hour"`
		Minute  int    `json:"minute"`
		LastRun string `json:"lastRun,omitempty"`
		LastResult string `json:"lastResult,omitempty"`
	} `json:"schedule"`
}

func subStatePath(s *server) string { return filepath.Join(s.cfg.State, "subscriptions.json") }

func loadSubState(s *server) subState {
	var st subState
	raw, err := os.ReadFile(subStatePath(s))
	if err == nil {
		_ = json.Unmarshal(raw, &st)
	}
	if st.Subscriptions == nil {
		st.Subscriptions = []subEntry{}
	}
	if st.Schedule.Hour < 0 || st.Schedule.Hour > 23 {
		st.Schedule.Hour = 4
	}
	if st.Schedule.Minute < 0 || st.Schedule.Minute > 59 {
		st.Schedule.Minute = 0
	}
	return st
}

func saveSubState(s *server, st subState) error {
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(subStatePath(s), raw)
}

func validSubURL(address string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" ||
		(u.Scheme != "https" && u.Scheme != "http") || len(address) > 4096 {
		return nil, errors.New("订阅 URL 无效")
	}
	return u, nil
}

// fetchProxies 下载单个订阅并解析出 proxies 列表。
func (s *server) fetchProxies(ctx context.Context, address string) ([]map[string]any, error) {
	u, err := validSubURL(address)
	if err != nil {
		return nil, err
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	req.Header.Set("User-Agent", "Clash.Meta")
	response, err := s.client.Do(req)
	if err != nil {
		return nil, errors.New("订阅下载失败，请检查网络与证书")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 1024*1024+1))
	if err != nil || response.StatusCode != 200 || len(raw) > 1024*1024 {
		return nil, errors.New("订阅下载失败或超过 1 MiB 限制")
	}
	var incoming struct {
		Proxies        []map[string]any `yaml:"proxies"`
		ProxyProviders map[string]struct {
			Type    string           `yaml:"type"`
			Payload []map[string]any `yaml:"payload"`
		} `yaml:"proxy-providers"`
	}
	if yaml.Unmarshal(raw, &incoming) != nil {
		return nil, errors.New("订阅内容不是有效的 Clash/Mihomo YAML")
	}
	// 新版 Clash Meta 订阅：节点常放在 proxy-providers.*.payload (type: inline)，
	// proxies: 为空。兼容两种格式：优先 proxies，为空时从所有 inline provider 提取。
	proxies := incoming.Proxies
	if len(proxies) == 0 {
		for _, provider := range incoming.ProxyProviders {
			if len(provider.Payload) > 0 {
				proxies = append(proxies, provider.Payload...)
			}
		}
	}
	if len(proxies) == 0 {
		return nil, errors.New("需要包含 proxies 或 proxy-providers.payload 节点列表的 Clash/Mihomo YAML")
	}
	return proxies, nil
}

// fetchSubscriptionDoc 下载单个订阅并返回完整 YAML 对象（全量导入用）。
func (s *server) fetchSubscriptionDoc(ctx context.Context, address string) (map[string]any, error) {
	u, err := validSubURL(address)
	if err != nil {
		return nil, err
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", u.String(), nil)
	req.Header.Set("User-Agent", "Clash.Meta")
	response, err := s.client.Do(req)
	if err != nil {
		return nil, errors.New("订阅下载失败，请检查网络与证书")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, 4*1024*1024+1))
	if err != nil || response.StatusCode != 200 || len(raw) > 4*1024*1024 {
		return nil, errors.New("订阅下载失败或超过 4 MiB 限制")
	}
	var doc map[string]any
	if yaml.Unmarshal(raw, &doc) != nil {
		return nil, errors.New("订阅内容不是有效的 Clash/Mihomo YAML")
	}
	return doc, nil
}

// localizeDoc 把订阅源配置本地化：
//   - 收集所有节点（proxies + proxy-providers.*.payload）写入本地缓存，
//     并把 proxy-providers 统一改为 file 类型指向缓存（保留原 provider 名，
//     这样订阅源的 proxy-groups 里 use: xxx 无需修改）。
//   - rule-providers 的 path 改到本地 ruleset 目录，保留 url 供更新。
//   - 注入本机运行必需项（控制器/端口/密钥/UI/TUN/bind）。
func (s *server) localizeDoc(src map[string]any, cachePath string) (map[string]any, []string, error) {
	cfg := map[string]any{}
	for k, v := range src {
		cfg[k] = v
	}

	// 1. 收集节点
	all := []map[string]any{}
	seen := map[string]bool{}
	if proxies, ok := src["proxies"].([]any); ok {
		for _, item := range proxies {
			if p, ok := item.(map[string]any); ok {
				name, _ := p["name"].(string)
				kind, _ := p["type"].(string)
				if name != "" && kind != "" && !seen[name+"|"+kind] {
					seen[name+"|"+kind] = true
					all = append(all, p)
				}
			}
		}
	}
	// 2. 收集 proxy-providers 里的 inline payload，并把所有 provider 改为 file 指向缓存
	newProviders := map[string]any{}
	if providers, ok := src["proxy-providers"].(map[string]any); ok {
		for name, pv := range providers {
			pmap, ok := pv.(map[string]any)
			if !ok {
				continue
			}
			if payload, ok := pmap["payload"].([]any); ok {
				for _, item := range payload {
					if p, ok := item.(map[string]any); ok {
						n, _ := p["name"].(string)
						k, _ := p["type"].(string)
						if n != "" && k != "" && !seen[n+"|"+k] {
							seen[n+"|"+k] = true
							all = append(all, p)
						}
					}
				}
			}
			np := map[string]any{"type": "file", "path": cachePath, "interval": 300}
			if h, ok := pmap["health-check"]; ok {
				np["health-check"] = h
			}
			newProviders[name] = np
		}
	}
	if len(all) == 0 {
		return nil, nil, errors.New("订阅中未找到有效节点（proxies 或 proxy-providers.payload）")
	}
	if len(all) > 4000 {
		return nil, nil, errors.New("合并后节点超过 4000，已中止")
	}
	cfg["proxy-providers"] = newProviders
	// 主 provider 名：确定性地从 proxy-groups 的第一个 use 引用中取，
	// 避免 Go map 遍历随机导致多 provider 时 mainProvider 不稳定。
	mainProvider := "subscription"
	if groups, ok := cfg["proxy-groups"].([]any); ok {
		for _, g := range groups {
			gm, ok := g.(map[string]any)
			if !ok { continue }
			if uses, ok := gm["use"].([]any); ok {
				for _, u := range uses {
					if un, ok := u.(string); ok {
						if _, exists := newProviders[un]; exists {
							mainProvider = un
							break
						}
					}
				}
			}
			if mainProvider != "subscription" { break }
		}
	}
	if _, exists := newProviders[mainProvider]; !exists {
		// fallback：确定性取排序后第一个
		names := []string{}
		for name := range newProviders { names = append(names, name) }
		sort.Strings(names)
		if len(names) > 0 { mainProvider = names[0] }
	}

	// 3. 只有当订阅源/配置里确实引用了 "subscription" 这个名字时，才补该 provider。
	//    避免订阅源已用 "sub" 时重复生成两个指向同一文件的 provider。
	needSubscription := false
	if groups, ok := cfg["proxy-groups"].([]any); ok {
		for _, g := range groups {
			gm, ok := g.(map[string]any)
			if !ok { continue }
			if uses, ok := gm["use"].([]any); ok {
				for _, u := range uses {
					if u == "subscription" { needSubscription = true }
				}
			}
		}
	}
	if _, exists := newProviders["subscription"]; !exists && needSubscription {
		newProviders["subscription"] = map[string]any{"type": "file", "path": cachePath, "interval": 300}
	}

	// 4. 规则全部按订阅链接提供：保留订阅源的 http rule-provider，
	//    不做本地 file 替代（删除本地规则依赖）。国内 github raw 不可达，
	//    自动替换为 jsdelivr CDN 镜像（同一份 Loyalsoldier 规则）。
	//    path 指向 SAFE_PATHS 内的 ruleset 目录供 mihomo 缓存。
	if rps, ok := cfg["rule-providers"].(map[string]any); ok {
		for name, rp := range rps {
			rpmap, ok := rp.(map[string]any)
			if !ok {
				continue
			}
			if urlStr, ok := rpmap["url"].(string); ok {
				urlStr = strings.Replace(urlStr,
					"raw.githubusercontent.com/Loyalsoldier/clash-rules/release/",
					"cdn.jsdelivr.net/gh/Loyalsoldier/clash-rules@release/", 1)
				urlStr = strings.Replace(urlStr,
					"raw.githubusercontent.com/Loyalsoldier/clash-rules/master/",
					"cdn.jsdelivr.net/gh/Loyalsoldier/clash-rules@master/", 1)
				rpmap["url"] = urlStr
			}
			rpmap["path"] = filepath.Join(s.cfg.MihomoRuntime, "ruleset", name+".yaml")
			// 通过代理节点下载规则（路由器直连外网不通，但 PROXY 组可访问外网）
			rpmap["proxy"] = "PROXY"
			if _, has := rpmap["interval"]; !has {
				rpmap["interval"] = 86400
			}
			rps[name] = rpmap
		}
		cfg["rule-providers"] = rps
	}

	// 5. 注入本机运行必需项
	cfg["allow-lan"] = true
	cfg["bind-address"] = s.cfg.LANIP
	cfg["external-controller"] = net.JoinHostPort(s.cfg.LANIP, "9090")
	cfg["external-ui"] = filepath.Join(s.cfg.MihomoRuntime, "ui")
	cfg["secret"] = s.token
	cfg["port"] = 0
	cfg["socks-port"] = 0
	cfg["mixed-port"] = 7890
	cfg["redir-port"] = 0
	cfg["tproxy-port"] = 0
	cfg["log-level"] = "warning"
	cfg["profile"] = map[string]any{"store-fake-ip": false, "store-selected": true}
	// TUN 是 toolkit 网关模式的基础，必须启用（device=stk-tun 由 gateway.sh 接管）。
	// 订阅源通常不含 tun 段，不能强制关闭，否则流量接管/DNS劫持失效。
	tun := map[string]any{"enable": true, "device": "stk-tun", "stack": "gvisor", "mtu": 1400,
		"auto-detect-interface": false, "auto-redirect": false, "auto-route": false,
		"dns-hijack": []any{"any:53"}, "inet4-address": []any{"198.18.0.1/30"}, "inet6-address": []any{}}
	cfg["tun"] = tun
	// DNS 是 app-owned 字段：订阅源的 dns 段常被国内直连 DNS 污染。
	// 强制 fake-ip 模式，避免客户端拿到被污染的假 IP（如 google.com→Facebook IP）。
	// 保留订阅源的 DoH nameserver（如果有），只覆盖 enhanced-mode / fake-ip-range / listen。
	dns, _ := cfg["dns"].(map[string]any)
	if dns == nil {
		dns = map[string]any{}
	}
	dns["enhanced-mode"] = "fake-ip"
	dns["fake-ip-range"] = "198.18.0.1/16"
	dns["listen"] = "0.0.0.0:1053"
	dns["enable"] = true
	// 确保有可信的 DoH nameserver（防污染），订阅源没有则补上
	if _, has := dns["nameserver"]; !has {
		dns["nameserver"] = []any{"https://doh.pub/dns-query", "https://dns.alidns.com/dns-query"}
	}
	cfg["dns"] = dns

	// 6. 确保 PROXY 组存在（订阅源一般有），且其 use 指向存在的 provider
	groups, _ := cfg["proxy-groups"].([]any)
	hasProxy := false
	for _, g := range groups {
		gm, ok := g.(map[string]any)
		if !ok {
			continue
		}
		if gm["name"] == "PROXY" {
			hasProxy = true
		}
		// 修正 use：只保留存在的 provider
		if uses, ok := gm["use"].([]any); ok {
			valid := []any{}
			for _, u := range uses {
				if un, ok := u.(string); ok {
					if _, exists := newProviders[un]; exists {
						valid = append(valid, un)
					}
				}
			}
			if len(valid) > 0 {
				gm["use"] = valid
			} else if gm["type"] == "url-test" || gm["type"] == "fallback" || gm["type"] == "load-balance" {
				gm["use"] = []any{mainProvider}
			}
		}
	}
	if !hasProxy {
		groups = append(groups, map[string]any{
			"name": "PROXY", "type": "select", "proxies": []any{"DIRECT", "AUTO"}, "use": []any{mainProvider},
		})
	}
	cfg["proxy-groups"] = groups

	cache, err := yaml.Marshal(map[string]any{"proxies": all})
	if err != nil {
		return nil, nil, errors.New("无法转换订阅节点")
	}
	return cfg, []string{string(cache)}, nil
}

// refreshSubscriptions 全量导入：以订阅源配置为基础，本地化后写入 mihomo.yaml。
func (s *server) refreshSubscriptions(ctx context.Context) (int, string, error) {
	st := loadSubState(s)
	if len(st.Subscriptions) == 0 {
		return 0, "", errors.New("没有订阅地址，请先导入")
	}

	var baseDoc map[string]any
	var problems []string
	got := false
	for _, sub := range st.Subscriptions {
		if !sub.Enabled {
			continue
		}
		doc, err := s.fetchSubscriptionDoc(ctx, sub.URL)
		if err != nil {
			problems = append(problems, shortURL(sub.URL)+": "+err.Error())
			continue
		}
		baseDoc = doc
		got = true
		break // 全量导入以第一个成功订阅为基础
	}
	if !got || baseDoc == nil {
		return 0, strings.Join(problems, "; "), errors.New("所有订阅均下载失败")
	}

	cachePath := filepath.Join(s.cfg.State, "subscription.yaml")
	candidateCache := filepath.Join(s.cfg.State, "subscription.candidate.yaml")
	cfg, cacheTexts, err := s.localizeDoc(baseDoc, candidateCache)
	if err != nil {
		return 0, "", err
	}
	// 应用独立 merge.yaml（clash-verge 风格），让用户增删规则/组不被订阅更新覆盖
	if mergeMap, merr := loadMerge(s); merr == nil && len(mergeMap) > 0 {
		applyMerge(cfg, mergeMap)
	}
	cache := []byte(cacheTexts[0])
	// 统计节点数
	nodeCount := 0
	var tmp map[string]any
	_ = yaml.Unmarshal(cache, &tmp)
	if ps, ok := tmp["proxies"].([]any); ok {
		nodeCount = len(ps)
	}

	path := filepath.Join(s.cfg.Control, "mihomo.yaml")
	before, err := os.ReadFile(path)
	if err != nil {
		return 0, "", errors.New("本机配置不可读")
	}
	candidatePath := filepath.Join(s.cfg.Control, "mihomo.candidate.json")
	defer os.Remove(candidateCache)
	defer os.Remove(candidatePath)
	committed, _ := json.MarshalIndent(cfg, "", "  ")

	if s.free(s.cfg.State) < int64(len(cache))*2+192*1024 {
		return 0, "", errors.New("持久存储空间不足，未修改现有配置")
	}
	if s.free(s.cfg.Control) < int64(len(committed))*2+256*1024 {
		return 0, "", errors.New("启动配置分区空间不足，原配置保持不变")
	}
	// 校验用配置：把 http rule-provider 临时改为 file（只验证结构，避免 -t 阻塞在下载）。
	validateCfg := deepCopyMap(cfg)
	if rps, ok := validateCfg["rule-providers"].(map[string]any); ok {
		for name, rp := range rps {
			if rm, ok := rp.(map[string]any); ok {
				if rm["type"] == "http" {
					rm["type"] = "file"
					rm["path"] = filepath.Join(s.cfg.MihomoRuntime, "ruleset", name+".yaml")
					delete(rm, "url")
					delete(rm, "proxy")
					delete(rm, "interval")
					rps[name] = rm
				}
			}
		}
		validateCfg["rule-providers"] = rps
	}
	validateJSON, _ := json.MarshalIndent(validateCfg, "", "  ")
	if atomicWrite(candidateCache, cache) != nil || atomicWrite(candidatePath, validateJSON) != nil {
		return 0, "", errors.New("无法写入待验证配置")
	}
	check, cancel := context.WithTimeout(ctx, 40*time.Second)
	validateOut, verr := exec.CommandContext(check, s.executable("mihomo"), "-t", "-d", s.cfg.MihomoRuntime, "-f", candidatePath).CombinedOutput()
	cancel()
	if verr != nil {
		detail := strings.TrimSpace(string(validateOut))
		if len(detail) > 240 {
			detail = detail[len(detail)-240:]
		}
		return 0, "", errors.New("Mihomo 校验失败：" + detail)
	}

	oldCache, _ := os.ReadFile(cachePath)
	oldCacheExists := fileExists(cachePath)
	// 把 provider 路径从 candidate 改为正式 cache
	if providers, ok := cfg["proxy-providers"].(map[string]any); ok {
		for name, pv := range providers {
			if pm, ok := pv.(map[string]any); ok && pm["type"] == "file" {
				pm["path"] = cachePath
				providers[name] = pm
			}
		}
		cfg["proxy-providers"] = providers
	}
	finalCfg, _ := json.MarshalIndent(cfg, "", "  ")
	rollback := func() {
		_ = atomicWrite(path, before)
		if oldCacheExists {
			_ = atomicWrite(cachePath, oldCache)
		} else {
			_ = os.Remove(cachePath)
		}
		// 回滚也用重启（reload 会因 http rule-provider 阻塞超时）
		if s.running("mihomo") {
			rbCtx, rbCancel := context.WithTimeout(context.Background(), 90*time.Second)
			_ = s.run(rbCtx, "/bin/sh", filepath.Join(s.cfg.Control, "service.sh"), "restart", "mihomo")
			rbCancel()
		}
	}
	if atomicWrite(cachePath, cache) != nil || atomicWrite(path, finalCfg) != nil {
		rollback()
		return 0, "", errors.New("保存失败，已尝试恢复原配置")
	}
	// 用进程重启代替 reload API：mihomo 的 reload 会阻塞等待 http rule-provider
	// 下载完成（外网不通时超时），而进程重启是后台异步下载，不阻塞主流程。
	if s.running("mihomo") {
		restartCtx, restartCancel := context.WithTimeout(ctx, 90*time.Second)
		rerr := s.run(restartCtx, "/bin/sh", filepath.Join(s.cfg.Control, "service.sh"), "restart", "mihomo")
		restartCancel()
		if rerr != nil {
			rollback()
			return 0, "", errors.New("核心重启失败，已尝试恢复原配置：" + rerr.Error())
		}
		// 异步触发所有 http rule-provider 通过代理从订阅链接更新规则，
		// 不阻塞导入 API。等几秒让代理节点就绪后再逐个更新。
		go s.refreshAllRuleProviders()
	}

	now := beijingTime(time.Now())
	for i := range st.Subscriptions {
		if st.Subscriptions[i].Enabled {
			st.Subscriptions[i].LastOK = now
			st.Subscriptions[i].LastErr = ""
			st.Subscriptions[i].LastCount = nodeCount
		}
	}
	st.Schedule.LastRun = now
	st.Schedule.LastResult = fmt.Sprintf("全量导入成功：%d 个节点", nodeCount)
	if len(problems) > 0 {
		st.Schedule.LastResult += "（部分失败：" + strings.Join(problems, "; ") + "）"
	}
	_ = saveSubState(s, st)
	return nodeCount, strings.Join(problems, "; "), nil
}

// deepCopyMap 用 JSON roundtrip 深拷贝配置 map（避免校验时修改原配置）。
func deepCopyMap(src map[string]any) map[string]any {
	raw, err := json.Marshal(src)
	if err != nil {
		return map[string]any{}
	}
	var dst map[string]any
	if json.Unmarshal(raw, &dst) != nil {
		return map[string]any{}
	}
	return dst
}

// refreshAllRuleProviders 通过 mihomo API 触发所有规则 provider 更新
// （http 类型会走配置的 proxy 从订阅链接重新下载）。
func (s *server) refreshAllRuleProviders() {
	time.Sleep(6 * time.Second) // 等代理节点就绪
	if !s.running("mihomo") {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	raw, err := s.call(ctx, "mihomo", "GET", "/providers/rules", nil)
	if err != nil {
		return
	}
	var resp struct {
		Providers map[string]any `json:"providers"`
	}
	if json.Unmarshal(raw, &resp) != nil {
		return
	}
	for name := range resp.Providers {
		_, _ = s.call(ctx, "mihomo", "PUT", "/providers/rules/"+name, map[string]any{})
	}
}

// beijingTime 把时间转成北京时间(UTC+8)，输出 "2006-01-02 15:04:05"。
func beijingTime(t time.Time) string {
	return t.In(time.FixedZone("CST", 8*3600)).Format("2006-01-02 15:04:05")
}

func shortURL(u string) string {
	if len(u) > 48 {
		return u[:48] + "…"
	}
	return u
}

// scheduleLoop 在 manager 常驻进程里跑，每分钟检查是否到点刷新。
func (s *server) scheduleLoop(ctx context.Context) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	lastDay := ""
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if s.demo {
				continue
			}
			st := loadSubState(s)
			if !st.Schedule.Enabled || len(st.Subscriptions) == 0 {
				continue
			}
			// 用户设置的时间是北京时间，路由器系统时区是 UTC，必须用北京时间判断
			now := time.Now()
			bj := now.In(time.FixedZone("CST", 8*3600))
			key := bj.Format("2006-01-02")
			if key == lastDay {
				continue
			}
			if bj.Hour() != st.Schedule.Hour || bj.Minute() < st.Schedule.Minute || bj.Minute() >= st.Schedule.Minute+2 {
				continue
			}
			lastDay = key
			c, cancel := context.WithTimeout(ctx, 3*time.Minute)
			count, _, err := s.refreshSubscriptions(c)
			cancel()
			if err != nil {
				st2 := loadSubState(s)
				st2.Schedule.LastRun = beijingTime(now)
				st2.Schedule.LastResult = "定时刷新失败：" + err.Error()
				_ = saveSubState(s, st2)
			} else {
				_ = count
			}
		}
	}
}

// parseHour 支持 "HH:MM" 或 "H" 格式。
func parseHourMinute(v string) (int, int, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0, 0, errors.New("时间不能为空")
	}
	parts := strings.Split(v, ":")
	h, err := strconv.Atoi(parts[0])
	if err != nil || h < 0 || h > 23 {
		return 0, 0, errors.New("小时需为 0-23")
	}
	m := 0
	if len(parts) > 1 {
		m, err = strconv.Atoi(parts[1])
		if err != nil || m < 0 || m > 59 {
			return 0, 0, errors.New("分钟需为 0-59")
		}
	}
	return h, m, nil
}

// sortSubEntries 让列表稳定。
func sortSubEntries(entries []subEntry) {
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].URL < entries[j].URL })
}
