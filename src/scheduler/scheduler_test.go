package scheduler

// scheduler_test.go —— 候选过滤(账户排除)、排序、失败决策
// (重试/换路/等待/失败)与尝试上限。时间全部走 fake clock。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ccc/src/backend"
)

var testStart = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

func testConfig() Config {
	return Config{Routes: []RouteConfig{
		{Name: "cc-a", Backend: "claude", Account: "acct-a", ClaudeProfile: "p", Model: "m", Priority: intPtr(0)},
		{Name: "cc-b", Backend: "claude", Account: "acct-a", ClaudeProfile: "p2", Model: "m2", Priority: intPtr(1)},
		{Name: "cb-a", Backend: "codebuddy", Account: "acct-b", Model: "glm", Priority: intPtr(2)},
		{Name: "cur-a", Backend: "cursor", Account: "acct-c", Model: "composer", Priority: intPtr(3)},
	}}
}

func newTestScheduler(t *testing.T, cfg Config) (*Scheduler, *FakeClock) {
	t.Helper()
	overlay, err := LoadQuotaOverlay(filepath.Join(t.TempDir(), "quota-state.json"))
	if err != nil {
		t.Fatal(err)
	}
	clock := NewFakeClock(testStart)
	return New(cfg, overlay, clock), clock
}

func routeNames(routes []backend.Route) []string {
	out := make([]string, len(routes))
	for i, r := range routes {
		out[i] = r.Name
	}
	return out
}

func intPtr(v int) *int { return &v }

// TestSchedulerQuotaExcludesAccount —— 同账户任一路线 quota → 整个账户被排除,
// 同账户另一条路线也不得选中。
func TestSchedulerQuotaExcludesAccount(t *testing.T) {
	s, _ := newTestScheduler(t, testConfig())

	// acct-a 被运行时覆盖封禁(quota)
	if err := s.overlay.Set("acct-a", QuotaEntry{Remaining: intPtr(0), Reason: "quota"}); err != nil {
		t.Fatal(err)
	}
	got := routeNames(s.Candidates(nil))
	for _, n := range got {
		if n == "cc-a" || n == "cc-b" {
			t.Fatalf("banned account route %s selected: %v", n, got)
		}
	}
	if len(got) != 2 || got[0] != "cb-a" || got[1] != "cur-a" {
		t.Fatalf("candidates = %v, want [cb-a cur-a]", got)
	}
}

// TestSchedulerBackendWhitelist —— --backend 白名单过滤。
func TestSchedulerBackendWhitelist(t *testing.T) {
	s, _ := newTestScheduler(t, testConfig())
	got := routeNames(s.Candidates([]string{"codebuddy"}))
	if len(got) != 1 || got[0] != "cb-a" {
		t.Fatalf("whitelist candidates = %v, want [cb-a]", got)
	}
}

// namedConfig —— 带真实路由名的配置(后端类型与路由名并存)。
func namedConfig() Config {
	return Config{Routes: []RouteConfig{
		{Name: "cc-minimax", Backend: "claude", Account: "acct-a", ClaudeProfile: "p", Model: "m", Priority: intPtr(0)},
		{Name: "cb-deepseek", Backend: "codebuddy", Account: "acct-b", Model: "glm", Priority: intPtr(1)},
		{Name: "cb-glm", Backend: "codebuddy", Account: "acct-c", Model: "glm", Priority: intPtr(2)},
		{Name: "cur-composer", Backend: "cursor", Account: "acct-d", Model: "composer", Priority: intPtr(3)},
	}}
}

// TestSchedulerFilterMatchesRouteName —— --backend 同时匹配后端类型与路由名
// (大小写不敏感);空 filter 保持原有排序。
func TestSchedulerFilterMatchesRouteName(t *testing.T) {
	tests := []struct {
		name   string
		filter []string
		want   []string
	}{
		{"backend type keeps all of that backend", []string{"codebuddy"}, []string{"cb-deepseek", "cb-glm"}},
		{"route name", []string{"cb-deepseek"}, []string{"cb-deepseek"}},
		{"route name mixed case", []string{"CB-DeepSeek"}, []string{"cb-deepseek"}},
		{"backend type mixed case", []string{"CLAUDE"}, []string{"cc-minimax"}},
		{"mixed backend + route name", []string{"claude", "cur-composer"}, []string{"cc-minimax", "cur-composer"}},
		{"empty filter keeps all in priority order", nil,
			[]string{"cc-minimax", "cb-deepseek", "cb-glm", "cur-composer"}},
		{"partial unknown ignores unknown token", []string{"cb-glm", "nope"}, []string{"cb-glm"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s, _ := newTestScheduler(t, namedConfig())
			got := routeNames(s.Candidates(tc.filter))
			if len(got) != len(tc.want) {
				t.Fatalf("candidates = %v, want %v", got, tc.want)
			}
			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Fatalf("candidates = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

// TestSchedulerUnknownFilterTokens —— 既非后端类型也非路由名的 token 被收集;
// 全未知与部分未知的判定分开(部分未知不阻断)。
func TestSchedulerUnknownFilterTokens(t *testing.T) {
	s, _ := newTestScheduler(t, namedConfig())

	if got := s.UnknownFilterTokens([]string{"nope"}); len(got) != 1 || got[0] != "nope" {
		t.Fatalf("UnknownFilterTokens(nope) = %v, want [nope]", got)
	}
	if got := s.UnknownFilterTokens([]string{"cb-glm", "nope"}); len(got) != 1 || got[0] != "nope" {
		t.Fatalf("UnknownFilterTokens(cb-glm,nope) = %v, want [nope]", got)
	}
	if got := s.UnknownFilterTokens([]string{"codebuddy", "CB-DeepSeek"}); len(got) != 0 {
		t.Fatalf("UnknownFilterTokens(known) = %v, want empty", got)
	}
	if got := s.UnknownFilterTokens(nil); len(got) != 0 {
		t.Fatalf("UnknownFilterTokens(nil) = %v, want empty", got)
	}

	if !s.FilterFullyUnknown([]string{"nope", "NOPE-2"}) {
		t.Fatal("FilterFullyUnknown(all unknown) = false, want true")
	}
	if s.FilterFullyUnknown([]string{"cb-glm", "nope"}) {
		t.Fatal("FilterFullyUnknown(partial) = true, want false")
	}
	if s.FilterFullyUnknown(nil) {
		t.Fatal("FilterFullyUnknown(nil) = true, want false")
	}
}

// TestSchedulerSortOrder —— 已知可用(remaining>0)优先;同组 priority 升序(0 最高),
// 再 remaining 降序,最后 name 升序;未知额度只在没有已知可用候选时启用。
func TestSchedulerSortOrder(t *testing.T) {
	cfg := Config{Routes: []RouteConfig{
		{Name: "r-unknown", Backend: "claude", Account: "a1", Model: "m", Priority: intPtr(0)},
		{Name: "r-low", Backend: "claude", Account: "a2", Model: "m", Priority: intPtr(3),
			Quota: &RouteQuota{Remaining: intPtr(5)}},
		{Name: "r-mid", Backend: "claude", Account: "a3", Model: "m", Priority: intPtr(2),
			Quota: &RouteQuota{Remaining: intPtr(100)}},
		{Name: "r-high-b", Backend: "claude", Account: "a4", Model: "m", Priority: intPtr(2),
			Quota: &RouteQuota{Remaining: intPtr(200)}},
		{Name: "r-high-a", Backend: "claude", Account: "a5", Model: "m", Priority: intPtr(2),
			Quota: &RouteQuota{Remaining: intPtr(200)}},
	}}
	s, _ := newTestScheduler(t, cfg)

	got := routeNames(s.Candidates(nil))
	want := []string{"r-high-a", "r-high-b", "r-mid", "r-low"}
	if len(got) != len(want) {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("candidates = %v, want %v", got, want)
		}
	}

	// 已知可用候选全部耗尽(remaining=0 且未到 reset)→ 未知额度候选启用,
	// 按 priority 升序(0 最高)+ name 升序
	cfg2 := Config{Routes: []RouteConfig{
		{Name: "r-unknown-b", Backend: "claude", Account: "a1", Model: "m", Priority: intPtr(5)},
		{Name: "r-unknown-a", Backend: "claude", Account: "a2", Model: "m", Priority: intPtr(5)},
		{Name: "r-known-zero", Backend: "claude", Account: "a3", Model: "m", Priority: intPtr(0),
			Quota: &RouteQuota{Remaining: intPtr(0), ResetAt: testStart.Add(time.Hour)}},
	}}
	s2, _ := newTestScheduler(t, cfg2)
	got2 := routeNames(s2.Candidates(nil))
	if len(got2) != 2 || got2[0] != "r-unknown-a" || got2[1] != "r-unknown-b" {
		t.Fatalf("unknown-only candidates = %v", got2)
	}
}

// TestConfigZeroRemainingExcludedUntilReset —— 配置 remaining=0 且未到 reset_at
// 的路线被排除;reset 到期自动恢复(视为未知额度候选)。
func TestConfigZeroRemainingExcludedUntilReset(t *testing.T) {
	cfg := Config{Routes: []RouteConfig{
		{Name: "r-zero", Backend: "claude", Account: "a1", Model: "m", Priority: intPtr(0),
			Quota: &RouteQuota{Remaining: intPtr(0), ResetAt: testStart.Add(time.Hour)}},
		{Name: "r-ok", Backend: "codebuddy", Account: "a2", Model: "m", Priority: intPtr(1)},
	}}
	s, clock := newTestScheduler(t, cfg)

	got := routeNames(s.Candidates(nil))
	if len(got) != 1 || got[0] != "r-ok" {
		t.Fatalf("before reset: %v, want [r-ok]", got)
	}

	// 推进 fake clock 过 reset 点 → 自动恢复
	clock.Advance(2 * time.Hour)
	got = routeNames(s.Candidates(nil))
	if len(got) != 2 {
		t.Fatalf("after reset: %v, want both routes", got)
	}
}

// TestOverlayResetExpiryAutoRecovers —— 运行时覆盖的 reset_at 到期自动失效。
func TestOverlayResetExpiryAutoRecovers(t *testing.T) {
	s, clock := newTestScheduler(t, testConfig())
	if err := s.overlay.Set("acct-b", QuotaEntry{
		Remaining: intPtr(0),
		ResetAt:   testStart.Add(30 * time.Minute),
		Reason:    "quota",
	}); err != nil {
		t.Fatal(err)
	}

	got := routeNames(s.Candidates(nil))
	for _, n := range got {
		if n == "cb-a" {
			t.Fatalf("banned route selected before reset: %v", got)
		}
	}

	clock.Advance(31 * time.Minute)
	got = routeNames(s.Candidates(nil))
	if len(got) != 4 {
		t.Fatalf("after reset candidates = %v, want all 4 routes back", got)
	}
	// 恢复后按常规排序(priority 升序,0 最高):cc-a(0)/cc-b(1) 在 cb-a(2) 之前、cur-a(3) 之后
	if got[2] != "cb-a" {
		t.Fatalf("after reset candidates = %v, want cb-a at priority position", got)
	}
}

// TestDecideFailureRetryBackoffAndCap —— transient 同路线退避 5s、20s,
// 第三次失败 → failed;退避经 fake clock,不真睡。
func TestDecideFailureRetryBackoffAndCap(t *testing.T) {
	s, clock := newTestScheduler(t, testConfig())
	route := backend.Route{Name: "cb-a", Backend: "codebuddy", Account: "acct-b", Model: "glm"}

	// attempt 1 失败 → 退避 5s 重试
	d := s.DecideFailure(backend.Transient, route, 1, nil)
	if d.Action != ActionRetry || d.Backoff != 5*time.Second {
		t.Fatalf("attempt1: %+v, want retry 5s", d)
	}
	clock.Sleep(d.Backoff)

	// attempt 2 失败 → 退避 20s 重试
	d = s.DecideFailure(backend.Transient, route, 2, nil)
	if d.Action != ActionRetry || d.Backoff != 20*time.Second {
		t.Fatalf("attempt2: %+v, want retry 20s", d)
	}
	clock.Sleep(d.Backoff)

	// attempt 3 失败 → 达上限,failed
	d = s.DecideFailure(backend.Transient, route, 3, nil)
	if d.Action != ActionFailed {
		t.Fatalf("attempt3: %+v, want failed", d)
	}

	sleeps := clock.Sleeps()
	if len(sleeps) != 2 || sleeps[0] != 5*time.Second || sleeps[1] != 20*time.Second {
		t.Fatalf("backoff sleeps = %v, want [5s 20s]", sleeps)
	}
}

// TestDecideFailureOtherIsFailed —— other 直接失败,不重试。
func TestDecideFailureOtherIsFailed(t *testing.T) {
	s, _ := newTestScheduler(t, testConfig())
	d := s.DecideFailure(backend.Other, backend.Route{Name: "cb-a", Account: "acct-b"}, 1, nil)
	if d.Action != ActionFailed {
		t.Fatalf("%+v, want failed", d)
	}
}

// TestDecideFailureQuotaSwitchesRoute —— quota 排除账户并立即选下一路线;
// 换路本身不增加尝试次数(尝试只在 spawn 时计)。
func TestDecideFailureQuotaSwitchesRoute(t *testing.T) {
	s, _ := newTestScheduler(t, testConfig())
	d := s.DecideFailure(backend.Quota, backend.Route{Name: "cc-a", Backend: "claude", Account: "acct-a"}, 1, nil)
	if d.Action != ActionSwitch {
		t.Fatalf("%+v, want switch", d)
	}
	if d.Next.Name != "cb-a" {
		t.Fatalf("next = %s, want cb-a", d.Next.Name)
	}
	// 整个 acct-a 被封:候选里不再有 cc-a/cc-b
	for _, r := range s.Candidates(nil) {
		if r.Account == "acct-a" {
			t.Fatalf("banned account still in candidates: %v", r)
		}
	}
}

// TestDecideFailureWaitingQuotaAndBlocked —— 无候选且有 reset_at → waiting_quota
// (取最早刷新点);无候选且无刷新时间 → blocked。等待不消耗尝试次数。
func TestDecideFailureWaitingQuotaAndBlocked(t *testing.T) {
	// 场景 1:唯一路线配置额度 0,reset 在一小时后
	cfg := Config{Routes: []RouteConfig{
		{Name: "cb-a", Backend: "codebuddy", Account: "acct-b", Model: "glm", Priority: intPtr(0),
			Quota: &RouteQuota{Remaining: intPtr(0), ResetAt: testStart.Add(time.Hour)}},
	}}
	s, clock := newTestScheduler(t, cfg)
	d := s.DecideFailure(backend.Quota, backend.Route{Name: "cb-a", Backend: "codebuddy", Account: "acct-b"}, 1, nil)
	if d.Action != ActionWaitingQuota {
		t.Fatalf("%+v, want waiting_quota", d)
	}
	if !d.WaitUntil.Equal(testStart.Add(time.Hour)) {
		t.Fatalf("WaitUntil = %v, want %v", d.WaitUntil, testStart.Add(time.Hour))
	}
	// 等待期间 clock 前进,尝试次数不由 waiting 决策改变(没有 spawn 发生)
	clock.Advance(time.Hour)
	if got := s.Candidates(nil); len(got) != 1 {
		t.Fatalf("after reset candidates = %v", routeNames(got))
	}

	// 场景 2:无候选且没有任何刷新时间(auth 封禁无 reset_at)→ blocked
	s2, _ := newTestScheduler(t, testConfig())
	d2 := s2.DecideFailure(backend.Auth, backend.Route{Name: "cc-a", Backend: "claude", Account: "acct-a"}, 1, nil)
	// acct-a 被封后还有 cb-a/cur-a → switch;再把它们也封掉
	if d2.Action != ActionSwitch {
		t.Fatalf("setup: %+v, want switch", d2)
	}
	s2.DecideFailure(backend.Auth, backend.Route{Name: "cb-a", Backend: "codebuddy", Account: "acct-b"}, 1, nil)
	d3 := s2.DecideFailure(backend.Auth, backend.Route{Name: "cur-a", Backend: "cursor", Account: "acct-c"}, 1, nil)
	if d3.Action != ActionBlocked {
		t.Fatalf("%+v, want blocked", d3)
	}
}

// TestDecideFailureFromRealFixtures —— 分类(fixture 来自 backend)→ 决策映射。
func TestDecideFailureFromRealFixtures(t *testing.T) {
	s, _ := newTestScheduler(t, testConfig())
	route := backend.Route{Name: "cb-a", Backend: "codebuddy", Account: "acct-b", Model: "glm"}

	// 临时 429 → retry
	o := backend.OutcomeFromStream(1, []byte(
		`{"type":"result","is_error":true,"result":"API Error: 429 rate_limit_error"}`+"\n"), nil)
	if kind := backend.ClassifyOutcome(o); kind != backend.Transient {
		t.Fatalf("fixture classify = %v, want Transient", kind)
	}
	if d := s.DecideFailure(backend.Transient, route, 1, nil); d.Action != ActionRetry {
		t.Fatalf("transient → %+v, want retry", d)
	}

	// 402 → quota → switch(cb-a 被封,acct-a/acct-c 还在)
	o = backend.OutcomeFromStream(1, []byte(
		`{"type":"result","is_error":true,"result":"402 Payment Required: insufficient balance"}`+"\n"), nil)
	if kind := backend.ClassifyOutcome(o); kind != backend.Quota {
		t.Fatalf("fixture classify = %v, want Quota", kind)
	}
	d := s.DecideFailure(backend.Quota, route, 1, nil)
	if d.Action != ActionSwitch {
		t.Fatalf("quota → %+v, want switch", d)
	}
}

// TestLoadConfigRouteDefaults —— backend/account 可省略:按路由名前缀推导;
// 显式值永远优先;推导不出前缀时给出可执行的错误提示。
func TestLoadConfigRouteDefaults(t *testing.T) {
	tests := []struct {
		name        string
		routes      string // routes 数组的 JSON 字面量
		wantErr     []string
		wantBackend string
		wantAccount string
	}{
		{
			name:        "cb prefix defaults",
			routes:      `[{"name":"cb-glm","model":"m","priority":10}]`,
			wantBackend: "codebuddy",
			wantAccount: "codebuddy",
		},
		{
			name:        "cur prefix defaults",
			routes:      `[{"name":"cur-x","model":"m","priority":12}]`,
			wantBackend: "cursor",
			wantAccount: "cursor",
		},
		{
			name:    "cc prefix without claude_profile",
			routes:  `[{"name":"cc-x","model":"m","priority":0}]`,
			wantErr: []string{"claude_profile"},
		},
		{
			name:        "cc prefix with claude_profile",
			routes:      `[{"name":"cc-x","model":"m","priority":0,"claude_profile":"p"}]`,
			wantBackend: "claude",
			wantAccount: "claude",
		},
		{
			name:        "explicit backend wins over prefix",
			routes:      `[{"name":"cb-x","backend":"claude","claude_profile":"p","model":"m"}]`,
			wantBackend: "claude",
			wantAccount: "claude",
		},
		{
			name:    "unknown prefix is an error",
			routes:  `[{"name":"weird-x","model":"m"}]`,
			wantErr: []string{"backend is required", "cc-/cb-/cur-"},
		},
		{
			name:    "missing name is an error",
			routes:  `[{"name":"","backend":"claude","claude_profile":"p","model":"m"}]`,
			wantErr: []string{"name is required"},
		},
		{
			name:        "explicit account is preserved",
			routes:      `[{"name":"cb-x","account":"acct-b","model":"m"}]`,
			wantBackend: "codebuddy",
			wantAccount: "acct-b",
		},
		{
			name:        "prefix match is case insensitive",
			routes:      `[{"name":"CB-GLM","model":"m"}]`,
			wantBackend: "codebuddy",
			wantAccount: "codebuddy",
		},
		{
			name:    "duplicate route name",
			routes:  `[{"name":"cb-x","model":"m"},{"name":"cb-x","model":"m2"}]`,
			wantErr: []string{"duplicate route name"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "scheduler.json")
			body := `{"routes":` + tc.routes + `,"notify":{"enabled":false}}`
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}

			cfg, err := LoadConfig(path)
			if len(tc.wantErr) > 0 {
				if err == nil {
					t.Fatalf("LoadConfig = nil error, want error containing %v", tc.wantErr)
				}
				for _, want := range tc.wantErr {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("error = %q, want containing %q", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("LoadConfig: %v", err)
			}
			if len(cfg.Routes) != 1 {
				t.Fatalf("routes = %d, want 1", len(cfg.Routes))
			}
			r := cfg.Routes[0]
			if r.Backend != tc.wantBackend {
				t.Fatalf("Backend = %q, want %q", r.Backend, tc.wantBackend)
			}
			if r.Account != tc.wantAccount {
				t.Fatalf("Account = %q, want %q", r.Account, tc.wantAccount)
			}
		})
	}
}

// TestPriorityAscending —— 0 是最高级:priority 0 排在 15 之前。
func TestPriorityAscending(t *testing.T) {
	cfg := Config{Routes: []RouteConfig{
		{Name: "r-last", Backend: "codebuddy", Account: "a1", Model: "m", Priority: intPtr(15)},
		{Name: "r-first", Backend: "codebuddy", Account: "a2", Model: "m", Priority: intPtr(0)},
	}}
	s, _ := newTestScheduler(t, cfg)
	got := routeNames(s.Candidates(nil))
	if len(got) != 2 || got[0] != "r-first" || got[1] != "r-last" {
		t.Fatalf("candidates = %v, want [r-first r-last]", got)
	}
}

// TestPriorityOmittedIsLowest —— 省略 priority 等价 15;与显式 15 同级时按 name 升序。
func TestPriorityOmittedIsLowest(t *testing.T) {
	cfg := Config{Routes: []RouteConfig{
		{Name: "r-omitted", Backend: "codebuddy", Account: "a1", Model: "m"},
		{Name: "r-explicit", Backend: "codebuddy", Account: "a2", Model: "m", Priority: intPtr(15)},
		{Name: "r-top", Backend: "codebuddy", Account: "a3", Model: "m", Priority: intPtr(14)},
	}}
	if got := cfg.Routes[0].PriorityLevel(); got != PriorityDefault {
		t.Fatalf("omitted PriorityLevel = %d, want %d", got, PriorityDefault)
	}
	s, _ := newTestScheduler(t, cfg)
	got := routeNames(s.Candidates(nil))
	// r-top(14) 先;r-explicit 与 r-omitted 同为 15 → name 升序
	want := []string{"r-top", "r-explicit", "r-omitted"}
	if len(got) != len(want) {
		t.Fatalf("candidates = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("candidates = %v, want %v", got, want)
		}
	}
}

// TestPrioritySameLevelNameOrder —— 同为 priority 3 时按 name 升序。
func TestPrioritySameLevelNameOrder(t *testing.T) {
	cfg := Config{Routes: []RouteConfig{
		{Name: "r-b", Backend: "codebuddy", Account: "a1", Model: "m", Priority: intPtr(3)},
		{Name: "r-a", Backend: "codebuddy", Account: "a2", Model: "m", Priority: intPtr(3)},
	}}
	s, _ := newTestScheduler(t, cfg)
	got := routeNames(s.Candidates(nil))
	if len(got) != 2 || got[0] != "r-a" || got[1] != "r-b" {
		t.Fatalf("candidates = %v, want [r-a r-b]", got)
	}
}

// TestLoadConfigExplicitZeroPriority —— JSON 里显式 priority:0 是最高级,不能当成未设置。
func TestLoadConfigExplicitZeroPriority(t *testing.T) {
	path := filepath.Join(t.TempDir(), "scheduler.json")
	body := `{"routes":[{"name":"cb-glm","model":"m","priority":0}],"notify":{"enabled":false}}`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Routes[0].Priority == nil {
		t.Fatal("priority pointer is nil, want explicit 0")
	}
	if got := cfg.Routes[0].PriorityLevel(); got != 0 {
		t.Fatalf("PriorityLevel = %d, want 0", got)
	}
}

// TestLoadConfigPriorityOutOfRange —— 显式 priority 越界(16/-1)必须报错。
func TestLoadConfigPriorityOutOfRange(t *testing.T) {
	for _, v := range []string{"16", "-1"} {
		t.Run("priority "+v, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "scheduler.json")
			body := `{"routes":[{"name":"cb-glm","model":"m","priority":` + v + `}],"notify":{"enabled":false}}`
			if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := LoadConfig(path)
			if err == nil {
				t.Fatalf("LoadConfig(priority %s) = nil error, want range error", v)
			}
			if !strings.Contains(err.Error(), "priority must be 0..15") {
				t.Fatalf("error = %q, want containing %q", err, "priority must be 0..15")
			}
		})
	}
}

// TestTemplateConfigParses —— dst/scheduler.template.json 必须符合契约。
// 模板随 exe 分发、位于 dst/(被 .gitignore 覆盖),本地被清理时跳过,
// 避免 git clean 之后测试假失败。
func TestTemplateConfigParses(t *testing.T) {
	path := filepath.Join("..", "..", "dst", "scheduler.template.json")
	if _, statErr := os.Stat(path); statErr != nil {
		t.Skipf("template config not present: %s", path)
	}
	cfg, err := LoadConfig(path)
	if err != nil {
		t.Fatalf("LoadConfig template: %v", err)
	}
	if len(cfg.Routes) == 0 {
		t.Fatal("template config has no routes")
	}
	for _, r := range cfg.Routes {
		if r.Name == "" || r.Backend == "" || r.Account == "" || r.Model == "" {
			t.Fatalf("template route incomplete: %+v", r)
		}
	}
}
