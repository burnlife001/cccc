package runner

// usagelog_test.go —— usagelog.go 的表驱动测试。
// 覆盖:文件名清洗、Mtks 精度、路径拼接、JSONL 行格式与追加、
// CCC_USAGE_LOG 开关、目录重定向(绝不落真实 dst/logs)。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ccc/src/profiles"
)

// withIsolatedUsageLogs —— 把日志根目录重定向到 t.TempDir(),测试结束还原。
func withIsolatedUsageLogs(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	usageLogsDirFn = func() string { return dir }
	t.Cleanup(restoreUsageLogsDirFn)
	return dir
}

func TestSanitizeLogName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"minimax", "minimax"},
		{"glm-5.3-flash", "glm-5.3-flash"},
		{"openrouter/qwen3.7-flash", "openrouter-qwen3.7-flash"}, // / 清洗
		{`a\b`, "a-b"},
		{"a:b*c?d\"e<f>g|h", "a-b-c-d-e-f-g-h"}, // Windows 非法集
		{"  padded  ", "padded"},
		{"-lead-trail-", "lead-trail"},
		{"", "unknown"},
		{"///", "unknown"},
		{"\x01\x02ctrl", "ctrl"},
		{"模型", "模型"}, // 非 ASCII 合法字符保留
	}
	for _, c := range cases {
		if got := sanitizeLogName(c.in); got != c.want {
			t.Errorf("sanitizeLogName(%q) = %q; want %q", c.in, got, c.want)
		}
	}
	long := strings.Repeat("x", 100)
	if got := sanitizeLogName(long); len(got) != 80 {
		t.Errorf("sanitizeLogName(100 x) len = %d; want 80", len(got))
	}
}

func TestMtksOf(t *testing.T) {
	cases := []struct {
		total int
		want  float64
	}{
		{0, 0},
		{1_000_000, 1},
		{1_500_000, 1.5},
		{1234, 0.001}, // 0.001234 → 3 位小数 0.001
		{1_234_567, 1.235},
		{999_999, 1}, // 0.999999 → 四舍五入 1
		{180, 0},     // 0.00018 → 3 位小数为 0
	}
	for _, c := range cases {
		if got := mtksOf(c.total); got != c.want {
			t.Errorf("mtksOf(%d) = %v; want %v", c.total, got, c.want)
		}
	}
}

func TestUsageLogEnabledFrom(t *testing.T) {
	cases := []struct {
		val  string
		want bool
	}{
		{"", true},  // 未设 → 开
		{"1", true}, // 非 0 → 开(fail-open)
		{"false", true},
		{"0", false}, // 仅 "0" 关闭
	}
	for _, c := range cases {
		if got := usageLogEnabledFrom(c.val); got != c.want {
			t.Errorf("usageLogEnabledFrom(%q) = %v; want %v", c.val, got, c.want)
		}
	}
}

func TestUsageLogPath(t *testing.T) {
	now := time.Date(2026, 11, 4, 15, 4, 5, 0, time.Local)
	got := usageLogPath("ROOT", now, "minimax", "MiniMax-M3")
	want := filepath.Join("ROOT", "2026-11-04", "minimax-MiniMax-M3.log")
	if got != want {
		t.Errorf("usageLogPath = %q; want %q", got, want)
	}
	// provider/model 带非法字符 → 清洗后再拼
	got = usageLogPath("ROOT", now, "openrouter", "a/b:c")
	want = filepath.Join("ROOT", "2026-11-04", "openrouter-a-b-c.log")
	if got != want {
		t.Errorf("usageLogPath(sanitized) = %q; want %q", got, want)
	}
}

func TestLogUsageAppendsJSONL(t *testing.T) {
	root := withIsolatedUsageLogs(t)
	now := time.Date(2026, 11, 4, 15, 4, 5, 0, time.Local)
	rec := UsageRecord{
		Time:                now.Format(time.RFC3339),
		Provider:            "minimax",
		Profile:             "minimax-pro",
		Model:               "MiniMax-M3",
		InputTokens:         100,
		OutputTokens:        50,
		CacheReadTokens:     20,
		CacheCreationTokens: 10,
		TotalTokens:         180,
		Mtks:                mtksOf(180),
		DurationMs:          1234,
	}
	if err := logUsage(rec, now); err != nil {
		t.Fatalf("logUsage: %v", err)
	}
	if err := logUsage(rec, now); err != nil {
		t.Fatalf("logUsage (append): %v", err)
	}
	path := usageLogPath(root, now, "minimax", "MiniMax-M3")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read log: %v", err)
	}
	lines := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d lines; want 2 (append 不覆盖)\n%s", len(lines), data)
	}
	var got UsageRecord
	if err := json.Unmarshal([]byte(lines[0]), &got); err != nil {
		t.Fatalf("unmarshal line1: %v\n%s", err, lines[0])
	}
	if got.Provider != "minimax" || got.Profile != "minimax-pro" ||
		got.Model != "MiniMax-M3" || got.InputTokens != 100 ||
		got.OutputTokens != 50 || got.CacheReadTokens != 20 ||
		got.CacheCreationTokens != 10 || got.TotalTokens != 180 ||
		got.Mtks != 0 || got.DurationMs != 1234 {
		t.Errorf("record mismatch: %+v", got)
	}
	// 单行内不含裸换行(JSONL 契约)
	if strings.Contains(lines[0], "\n") {
		t.Error("line1 contains raw newline")
	}
}

func TestLogUsageCreatesDateDir(t *testing.T) {
	root := withIsolatedUsageLogs(t)
	now := time.Date(2026, 3, 9, 8, 0, 0, 0, time.Local)
	rec := UsageRecord{Provider: "p", Model: "m", TotalTokens: 1, Mtks: 0}
	if err := logUsage(rec, now); err != nil {
		t.Fatalf("logUsage: %v", err)
	}
	info, err := os.Stat(filepath.Join(root, "2026-03-09"))
	if err != nil || !info.IsDir() {
		t.Fatalf("date dir not created: %v", err)
	}
}

func TestLogUsageBestEffortDisabled(t *testing.T) {
	root := withIsolatedUsageLogs(t)
	t.Setenv("CCC_USAGE_LOG", "0")
	now := time.Date(2026, 11, 4, 15, 4, 5, 0, time.Local)
	logUsageBestEffort(UsageRecord{Provider: "p", Model: "m"}, now)
	// 关闭时日期目录都不该建出来(root 是 TempDir,本身存在)
	if _, err := os.Stat(filepath.Join(root, "2026-11-04")); !os.IsNotExist(err) {
		t.Errorf("date dir should not exist when disabled; stat err = %v", err)
	}
}

func TestLogUsageBestEffortNoPanicOnBadPath(t *testing.T) {
	// 根目录指向一个文件 → MkdirAll 必失败 → 只 warn 不 panic 不返回错误
	file := filepath.Join(t.TempDir(), "blocker")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatalf("setup: %v", err)
	}
	usageLogsDirFn = func() string { return file }
	t.Cleanup(restoreUsageLogsDirFn)
	now := time.Date(2026, 11, 4, 15, 4, 5, 0, time.Local)
	logUsageBestEffort(UsageRecord{Provider: "p", Model: "m"}, now) // 不得 panic
}

func TestLogHeadlessUsage(t *testing.T) {
	root := withIsolatedUsageLogs(t)
	now := time.Date(2026, 11, 4, 15, 4, 5, 0, time.Local)

	// model 优先 profiles.json;duration 优先 claude 上报
	LogHeadlessUsage("minimax-pro", profiles.ProfileMeta{Provider: "minimax", Model: "MiniMax-M3"},
		UsageInfo{
			Known: true, InputTokens: 100, OutputTokens: 50,
			CacheReadTokens: 30, CacheCreationTokens: 20,
			TotalTokens: 200, DurationMs: 4321, ModelID: "stream/model",
		}, now)
	path := usageLogPath(root, now, "minimax", "MiniMax-M3")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	var rec UsageRecord
	if err := json.Unmarshal(data[:len(data)-1], &rec); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if rec.Profile != "minimax-pro" || rec.Model != "MiniMax-M3" ||
		rec.TotalTokens != 200 || rec.Mtks != 0 || rec.DurationMs != 4321 {
		t.Errorf("record = %+v", rec)
	}

	// profiles.json 无 model → 回退 stream modelID;duration 0 → 本地计时兜底(>0)
	startReal := time.Now() // 本地计时兜底要求 start 是真实时钟,固定日期会算出负值
	time.Sleep(2 * time.Millisecond)
	LogHeadlessUsage("p2", profiles.ProfileMeta{Provider: "prov"},
		UsageInfo{Known: true, TotalTokens: 1_000_000, ModelID: "fallback-model"}, startReal)
	path = usageLogPath(root, startReal, "prov", "fallback-model")
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatalf("read fallback: %v", err)
	}
	rec = UsageRecord{}
	if err := json.Unmarshal(data[:len(data)-1], &rec); err != nil {
		t.Fatalf("unmarshal fallback: %v", err)
	}
	if rec.Model != "fallback-model" {
		t.Errorf("Model = %q; want fallback-model (profiles.json 缺 model 时回退 stream)", rec.Model)
	}
	if rec.Mtks != 1 {
		t.Errorf("Mtks = %v; want 1", rec.Mtks)
	}
	if rec.DurationMs <= 0 {
		t.Errorf("DurationMs = %d; want > 0 (本地计时兜底)", rec.DurationMs)
	}
}
