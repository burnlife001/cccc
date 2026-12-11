// Package scheduler —— 确定性调度:按"后端 + 账户 + 模型"选路,
// 额度/刷新时间人工维护在 <exeDir>/scheduler.json,运行时覆盖写
// runs/quota-state.json(永不修改 scheduler.json)。时间全部经 Clock 接口。
package scheduler

// scheduler.go —— 配置加载与候选选路。

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"ccc/src/backend"
	"ccc/src/paths"
)

// RouteQuota —— 路线的人工维护额度。Remaining 缺省(nil)= 未知;0 = 当前窗口不可用。
type RouteQuota struct {
	Remaining *int      `json:"remaining"`
	ResetAt   time.Time `json:"reset_at,omitempty"`
}

// 优先级量纲:共 16 级,0 最高、15 最低。省略 priority 时按 15 处理,
// 因此必须用指针区分"未设置"与"显式 0(最高)"。
const (
	PriorityMin     = 0  // 0 = 最高
	PriorityMax     = 15 // 15 = 最低
	PriorityDefault = 15 // 省略时按最低处理
)

// RouteConfig —— scheduler.json 里的一条路线。
type RouteConfig struct {
	Name          string      `json:"name"`
	Backend       string      `json:"backend"`
	Account       string      `json:"account"`
	ClaudeProfile string      `json:"claude_profile,omitempty"`
	Model         string      `json:"model"`
	Priority      *int        `json:"priority,omitempty"`
	Quota         *RouteQuota `json:"quota,omitempty"`
}

// PriorityLevel —— 路由的有效优先级级别(0 最高)。未设置按 PriorityDefault。
func (rc RouteConfig) PriorityLevel() int {
	if rc.Priority == nil {
		return PriorityDefault
	}
	return *rc.Priority
}

// Route —— 转成 backend 路线。
func (rc RouteConfig) Route() backend.Route {
	return backend.Route{
		Name:    rc.Name,
		Backend: rc.Backend,
		Account: rc.Account,
		Profile: rc.ClaudeProfile,
		Model:   rc.Model,
	}
}

// NotifyConfig —— 可选外部通知(不是 agent 唤醒机制;唤醒靠常驻命令本身)。
type NotifyConfig struct {
	Enabled bool     `json:"enabled"`
	Argv    []string `json:"argv"`
}

// Config —— scheduler.json 的全部内容。
type Config struct {
	Routes []RouteConfig `json:"routes"`
	Notify NotifyConfig  `json:"notify"`
}

// ConfigPathFn —— scheduler.json 路径(默认 <exeDir>/scheduler.json;测试覆盖)。
var ConfigPathFn = func() string {
	return filepath.Join(paths.ExeDir(), "scheduler.json")
}

// QuotaStatePathFn —— 运行时覆盖文件路径(默认 <exeDir>/runs/quota-state.json)。
var QuotaStatePathFn = func() string {
	return filepath.Join(paths.ExeDir(), "runs", "quota-state.json")
}

// inferBackend —— 按路由名前缀推导 backend：cc- → claude，cb- → codebuddy，cur- → cursor。
func inferBackend(name string) (string, bool) {
	l := strings.ToLower(name)
	switch {
	case strings.HasPrefix(l, "cc-"):
		return "claude", true
	case strings.HasPrefix(l, "cb-"):
		return "codebuddy", true
	case strings.HasPrefix(l, "cur-"):
		return "cursor", true
	}
	return "", false
}

// LoadConfig 读取并校验 scheduler.json。
func LoadConfig(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("scheduler config: read %s: %w", path, err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("scheduler config: parse %s: %w", path, err)
	}
	seen := map[string]bool{}
	for i, r := range cfg.Routes {
		if r.Name == "" {
			return Config{}, fmt.Errorf("scheduler config: route #%d: name is required", i)
		}
		// backend 可省略:按路由名前缀推导(显式值永远优先)。
		if r.Backend == "" {
			b, ok := inferBackend(r.Name)
			if !ok {
				return Config{}, fmt.Errorf("scheduler config: route %q: backend is required (or use a cc-/cb-/cur- name prefix)", r.Name)
			}
			r.Backend = b
		}
		// account 可省略:默认与 backend 同名。
		if r.Account == "" {
			r.Account = r.Backend
		}
		if r.Model == "" {
			return Config{}, fmt.Errorf("scheduler config: route %q: model is required", r.Name)
		}
		if r.Priority != nil && (*r.Priority < PriorityMin || *r.Priority > PriorityMax) {
			return Config{}, fmt.Errorf("scheduler config: route %q: priority must be 0..15 (0 = highest, 15 = lowest), got %d", r.Name, *r.Priority)
		}
		cfg.Routes[i] = r
		if seen[r.Name] {
			return Config{}, fmt.Errorf("scheduler config: duplicate route name %q", r.Name)
		}
		seen[r.Name] = true
		if _, err := backend.Factory(r.Backend); err != nil {
			return Config{}, fmt.Errorf("scheduler config: route %q: %w", r.Name, err)
		}
		if r.Backend == "claude" && r.ClaudeProfile == "" {
			return Config{}, fmt.Errorf("scheduler config: claude route %q requires claude_profile", r.Name)
		}
	}
	return cfg, nil
}

// Scheduler —— 确定性调度器。
type Scheduler struct {
	cfg     Config
	overlay *QuotaOverlay
	clock   Clock
}

// New 组装调度器。overlay 为运行时额度覆盖,clock 为时间源。
func New(cfg Config, overlay *QuotaOverlay, clock Clock) *Scheduler {
	return &Scheduler{cfg: cfg, overlay: overlay, clock: clock}
}

// Clock 暴露时间源(resume --wait 的到点睡眠用)。
func (s *Scheduler) Clock() Clock { return s.clock }

// Overlay 暴露覆盖句柄(测试与人工检查用)。
func (s *Scheduler) Overlay() *QuotaOverlay { return s.overlay }

// effectiveRemaining —— 路线的有效额度:运行时覆盖优先于人工配置;
// reset_at 到期自动失效(覆盖失效 / 配置 remaining=0 恢复为未知)。
func (s *Scheduler) effectiveRemaining(rc RouteConfig, now time.Time) (remaining int, known bool) {
	if e, ok := s.overlay.Get(rc.Account, now); ok {
		if e.Remaining != nil {
			return *e.Remaining, true
		}
		return 0, false
	}
	if rc.Quota != nil && rc.Quota.Remaining != nil {
		// 配置 remaining=0 且 reset 已过 → 视为未知(自动恢复)
		if *rc.Quota.Remaining == 0 && !rc.Quota.ResetAt.IsZero() && !now.Before(rc.Quota.ResetAt) {
			return 0, false
		}
		return *rc.Quota.Remaining, true
	}
	return 0, false
}

// normalizeFilter —— filter 去空、转小写、去重(保序)。
func normalizeFilter(filter []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, t := range filter {
		t = strings.ToLower(strings.TrimSpace(t))
		if t == "" || seen[t] {
			continue
		}
		seen[t] = true
		out = append(out, t)
	}
	return out
}

// filterAllow —— 过滤集合(小写);空集合 = 不过滤。
func filterAllow(filter []string) map[string]bool {
	allow := map[string]bool{}
	for _, t := range normalizeFilter(filter) {
		allow[t] = true
	}
	return allow
}

// matchesFilter —— 过滤命中判定:backend 类型或路由名命中其一即保留
// (大小写不敏感);空 allow = 全部保留。
func matchesFilter(rc RouteConfig, allow map[string]bool) bool {
	if len(allow) == 0 {
		return true
	}
	return allow[strings.ToLower(rc.Backend)] || allow[strings.ToLower(rc.Name)]
}

// UnknownFilterTokens —— filter 里既不是后端类型、也不是任何路由名的 token
// (小写比较,去重保序)。
func (s *Scheduler) UnknownFilterTokens(filter []string) []string {
	known := map[string]bool{}
	for _, rc := range s.cfg.Routes {
		known[strings.ToLower(rc.Backend)] = true
		known[strings.ToLower(rc.Name)] = true
	}
	var out []string
	for _, t := range normalizeFilter(filter) {
		if !known[t] {
			out = append(out, t)
		}
	}
	return out
}

// FilterFullyUnknown —— filter 非空且没有任何 token 命中(全是拼错的值)。
// 部分命中时返回 false:未知 token 被忽略,按宽松策略继续。
func (s *Scheduler) FilterFullyUnknown(filter []string) bool {
	tokens := normalizeFilter(filter)
	if len(tokens) == 0 {
		return false
	}
	return len(s.UnknownFilterTokens(tokens)) == len(tokens)
}

// Candidates —— 有序候选路线:
//  1. 按 --backend 白名单过滤:backend 类型或路由名命中(大小写不敏感,空 = 全部)
//  2. 排除覆盖中被封账户(quota/auth;reset 到期自动解封)
//  3. 排除已知 remaining == 0 且未到 reset_at 的路线
//  4. 排序:已知可用(remaining>0)优先;同组 priority 升序(0 最高) → remaining 降序
//     (未知视为 -1)→ name 升序;未知额度只在没有已知可用候选时启用
func (s *Scheduler) Candidates(filter []string) []backend.Route {
	now := s.clock.Now()
	allow := filterAllow(filter)

	type cand struct {
		rc        RouteConfig
		remaining int // 未知 = -1
	}
	var knownAvail, unknown []cand
	for _, rc := range s.cfg.Routes {
		if !matchesFilter(rc, allow) {
			continue
		}
		if s.overlay.Banned(rc.Account, now) {
			continue
		}
		rem, known := s.effectiveRemaining(rc, now)
		switch {
		case known && rem > 0:
			knownAvail = append(knownAvail, cand{rc, rem})
		case known && rem == 0:
			continue // 已知不可用(配置 remaining=0 未到 reset;覆盖 remaining=0 已被 Banned 拦截)
		default:
			unknown = append(unknown, cand{rc, -1})
		}
	}

	sortCands := func(cs []cand) {
		sort.SliceStable(cs, func(i, j int) bool {
			if cs[i].rc.PriorityLevel() != cs[j].rc.PriorityLevel() {
				return cs[i].rc.PriorityLevel() < cs[j].rc.PriorityLevel()
			}
			if cs[i].remaining != cs[j].remaining {
				return cs[i].remaining > cs[j].remaining
			}
			return cs[i].rc.Name < cs[j].rc.Name
		})
	}
	sortCands(knownAvail)
	sortCands(unknown)

	pick := knownAvail
	if len(pick) == 0 {
		pick = unknown
	}
	out := make([]backend.Route, len(pick))
	for i, c := range pick {
		out[i] = c.rc.Route()
	}
	return out
}

// WaitingPoint —— 无候选时的最早刷新点:覆盖中未到期的 reset_at 与
// 配置里 remaining==0 未到期的 reset_at,取最早。无刷新点 → ok=false(→ blocked)。
func (s *Scheduler) WaitingPoint(filter []string) (waitUntil time.Time, ok bool) {
	now := s.clock.Now()
	allow := filterAllow(filter)
	consider := func(t time.Time) {
		if t.IsZero() || now.Before(t) == false {
			return
		}
		if !ok || t.Before(waitUntil) {
			waitUntil, ok = t, true
		}
	}
	for _, rc := range s.cfg.Routes {
		if !matchesFilter(rc, allow) {
			continue
		}
		if e, banned := s.overlay.Get(rc.Account, now); banned && !e.ResetAt.IsZero() {
			consider(e.ResetAt)
		}
		if rc.Quota != nil && rc.Quota.Remaining != nil && *rc.Quota.Remaining == 0 {
			consider(rc.Quota.ResetAt)
		}
	}
	return waitUntil, ok
}

// Config 返回调度配置(通知设置等)。
func (s *Scheduler) Config() Config { return s.cfg }
