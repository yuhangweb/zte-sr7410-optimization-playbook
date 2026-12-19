package main

// 本文件参考 clash-verge-rev 的 config-render/merge.rs 实现，
// 提供独立的 merge.yaml 机制：用户编辑 merge 片段，全量导入订阅时
// 深度合并到配置上，实现增删规则/代理组/节点而不修改订阅源。

import (
	"errors"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

func mergePath(s *server) string { return filepath.Join(s.cfg.Control, "merge.yaml") }

// loadMerge 读取 merge.yaml（不存在时返回空 map）。
func loadMerge(s *server) (map[string]any, error) {
	raw, err := os.ReadFile(mergePath(s))
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, nil
		}
		return nil, err
	}
	if len(raw) == 0 {
		return map[string]any{}, nil
	}
	var m map[string]any
	if yaml.Unmarshal(raw, &m) != nil {
		return nil, errors.New("merge.yaml 不是有效的 YAML")
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

// deepMerge 递归合并：map 递归，其余覆盖。
func deepMerge(dst map[string]any, src map[string]any) {
	for k, v := range src {
		if vm, ok := v.(map[string]any); ok {
			if dm, exists := dst[k].(map[string]any); exists {
				deepMerge(dm, vm)
				continue
			}
		}
		dst[k] = v
	}
}

// toAnySlice 把任意切片值转成 []any。
func toAnySlice(v any) []any {
	switch s := v.(type) {
	case []any:
		return s
	case nil:
		return []any{}
	default:
		return []any{v}
	}
}

// applyMerge 把 merge 片段应用到配置（参照 clash-verge 语义）：
//   - rules / proxies / proxy-groups: 整体替换
//   - prepend-rules / append-rules: 在 rules 头/尾插入
//   - prepend-proxies / append-proxies: 在 proxies 头/尾插入
//   - prepend-proxy-groups / append-proxy-groups: 在 proxy-groups 头/尾插入
//   - rule-providers / dns / 其它 map: 深度合并
//   - 任何键设为空数组 [] 或 null 可用于清空
func applyMerge(cfg map[string]any, merge map[string]any) {
	// 先处理列表语义键（从 merge 中取出，避免被 deepMerge 当成普通键）
	prependRules := toAnySlice(merge["prepend-rules"])
	appendRules := toAnySlice(merge["append-rules"])
	prependProxies := toAnySlice(merge["prepend-proxies"])
	appendProxies := toAnySlice(merge["append-proxies"])
	prependGroups := toAnySlice(merge["prepend-proxy-groups"])
	appendGroups := toAnySlice(merge["append-proxy-groups"])

	// 普通键深度合并（跳过特殊语义键）
	plain := map[string]any{}
	for k, v := range merge {
		switch k {
		case "prepend-rules", "append-rules", "prepend-proxies", "append-proxies",
			"prepend-proxy-groups", "append-proxy-groups":
			continue
		}
		plain[k] = v
	}
	deepMerge(cfg, plain)

	// 列表头尾插入（基于 deepMerge 后的结果）
	if len(prependRules) > 0 || len(appendRules) > 0 {
		rules := toAnySlice(cfg["rules"])
		out := append([]any{}, prependRules...)
		out = append(out, rules...)
		out = append(out, appendRules...)
		cfg["rules"] = out
	}
	if len(prependProxies) > 0 || len(appendProxies) > 0 {
		proxies := toAnySlice(cfg["proxies"])
		out := append([]any{}, prependProxies...)
		out = append(out, proxies...)
		out = append(out, appendProxies...)
		cfg["proxies"] = out
	}
	if len(prependGroups) > 0 || len(appendGroups) > 0 {
		groups := toAnySlice(cfg["proxy-groups"])
		out := append([]any{}, prependGroups...)
		out = append(out, groups...)
		out = append(out, appendGroups...)
		cfg["proxy-groups"] = out
	}
}

// mergeDefaultExample 返回带注释的默认 merge.yaml 模板。
func mergeDefaultExample() string {
	return `# SR7410 Toolkit - 配置合并片段
# 全量导入订阅后自动应用；也可在 UI 点“重新应用 Merge”立即生效。
# 语法兼容 clash-verge-rev：
#   rules:              整体替换规则列表（危险，谨慎）
#   prepend-rules:      在规则列表开头插入（优先级最高）
#   append-rules:       在规则列表末尾插入
#   proxies / prepend-proxies / append-proxies      同理
#   proxy-groups / prepend-proxy-groups / append-proxy-groups
#   rule-providers / dns / tun 等 map 会深度合并

# 示例：追加自定义规则（按需取消注释）
# append-rules:
#   - DOMAIN,example.com,DIRECT
#   - DOMAIN-SUFFIX,mycorp.local,DIRECT

# 示例：修改 DNS（深度合并，不影响其它 DNS 项）
# dns:
#   enable: true
#   fake-ip-range: 198.18.0.1/16

# 示例：追加代理组
# append-proxy-groups:
#   - name: 我的选择
#     type: select
#     proxies: [DIRECT, AUTO]
`
}
