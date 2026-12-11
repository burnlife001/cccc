package runner

// usagelog.go —— headless 调用统计日志(2026-11-04)。
//
// 每次 headless 调用(cccc <profile> -p "...")结束后,把供应商/模型ID/
// token 消耗(含 Mtks 折算)/调用时间追加写入(含 claude 非零退出但上报了
// usage 的情况 —— 日志记的是消耗,不是成败):
//
//	<exeDir>/logs/yyyy-mm-dd/provider-modelID.log
//
// paths.ExeDir() 即 dst/,所以实际路径是 dst/logs/...。按日期分目录、按
// 供应商-模型 分文件,单行 JSONL,一行一次调用。
//
// 设计约束:
//   - **best-effort**:任何失败只 stderr warn,绝不影响 claude 调用主流程
//     与退出码;
//   - 零网络请求、零新依赖(纯标准库);
//   - CCC_USAGE_LOG=0 整体关闭(灰度/退路),其它取值(含未设)均开启;
//   - 不记录 IP、不记录 prompt 内容 —— 只统计量,无敏感出口。
//
// 文件名里的 provider / modelID 来自 profiles.json,可能含路径非法字符
// (\/:*?"<>| 空格等),一律清洗成 '-' 再拼文件名;空值落 "unknown"。

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ccc/src/paths"
	"ccc/src/profiles"
)

// UsageRecord —— 日志文件的单行 JSONL 记录。
// 字段顺序即序列化顺序(结构体声明序),保持稳定便于下游按行解析。
type UsageRecord struct {
	Time                string  `json:"time"`                  // 调用开始时间,本地时区 RFC3339
	Provider            string  `json:"provider"`              // profiles.json provider title(供应商)
	Profile             string  `json:"profile"`               // cccc 调用名(profiles[].name)
	Model               string  `json:"model"`                 // 供应商模型 id(profiles[].model)
	InputTokens         int     `json:"input_tokens"`          // 输入 token(不含 cache)
	OutputTokens        int     `json:"output_tokens"`         // 输出 token
	CacheReadTokens     int     `json:"cache_read_tokens"`     // cache 读 token
	CacheCreationTokens int     `json:"cache_creation_tokens"` // cache 写 token
	TotalTokens         int     `json:"total_tokens"`          // 四项之和
	Mtks                float64 `json:"mtks"`                  // TotalTokens / 1e6,3 位小数
	DurationMs          int64   `json:"duration_ms"`           // 调用耗时(claude 上报;缺省用本地计时)
}

// usageLogsDirFn —— 日志根目录;测试可覆盖(对齐 claudeAllowDirsFn 范式)。
// 生产实现锚定 paths.ExeDir()(即 dst/),所以落 dst/logs/。
var usageLogsDirFn = func() string {
	return filepath.Join(paths.ExeDir(), "logs")
}

// restoreUsageLogsDirFn —— 测试 helper:还原生产实现(t.Cleanup 用)。
func restoreUsageLogsDirFn() {
	usageLogsDirFn = func() string { return filepath.Join(paths.ExeDir(), "logs") }
}

// usageLogEnabled —— CCC_USAGE_LOG=0 → 关闭;其余(含未设)开启。
// 用 Getenv==\"0\" 判断而非布尔解析:任何非 0 值都视为开启,fail-open。
func usageLogEnabled() bool {
	return os.Getenv("CCC_USAGE_LOG") != "0"
}

// usageLogEnabledFrom —— 可测版本(接受 env 值输入,纯函数)。
func usageLogEnabledFrom(val string) bool {
	return val != "0"
}

// sanitizeLogName —— 清洗文件名分量:路径分隔符与 Windows 非法字符
// (\/:*?"<>|)替换为 '-',去首尾空白与首尾 '-',截断到 80 字符
// (模型 id 可能 50+ 字符,与 provider 拼接后仍远低于 255 上限,80 够用)。
// 结果为空 → "unknown"。
func sanitizeLogName(s string) string {
	const repl = "-"
	r := strings.NewReplacer(
		"\\", repl, "/", repl, ":", repl, "*", repl,
		"?", repl, "\"", repl, "<", repl, ">", repl, "|", repl,
	)
	out := strings.TrimSpace(r.Replace(s))
	out = strings.Trim(out, "-")
	// 控制字符一并清掉(防御性:profiles.json 理论上不该有)
	out = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, out)
	if len(out) > 80 {
		// 按 rune 截断,避免切断多字节字符产生非法 UTF-8
		runes := []rune(out)
		if len(runes) > 80 {
			out = string(runes[:80])
		}
	}
	if out == "" {
		return "unknown"
	}
	return out
}

// mtksOf —— token 总量折算 Mtks(百万 token),3 位小数。
// 纯函数,便于单测锁定精度契约。
func mtksOf(totalTokens int) float64 {
	return math.Round(float64(totalTokens)/1e6*1000) / 1000
}

// usageLogPath —— 由时间与 provider/model 拼日志文件路径:
//
//	<root>/yyyy-mm-dd/provider-modelID.log
//
// 纯路径计算(不碰盘),便于单测。
func usageLogPath(root string, now time.Time, provider, model string) string {
	dir := now.Format("2006-01-02")
	name := sanitizeLogName(provider) + "-" + sanitizeLogName(model) + ".log"
	return filepath.Join(root, dir, name)
}

// logUsage —— 追加一条调用记录到 usageLogPath(...)。
// MkdirAll 日期目录 + O_APPEND 追写;调用方保证 best-effort 语义。
func logUsage(rec UsageRecord, now time.Time) error {
	path := usageLogPath(usageLogsDirFn(), now, rec.Provider, rec.Model)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("usage log: mkdir %s: %w", filepath.Dir(path), err)
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("usage log: marshal: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("usage log: open %s: %w", path, err)
	}
	defer f.Close()
	if _, err := f.Write(append(line, '\n')); err != nil {
		return fmt.Errorf("usage log: write %s: %w", path, err)
	}
	return nil
}

// logUsageBestEffort —— cmdProfile headless 分支的落盘入口。
// CCC_USAGE_LOG=0 直接跳过;任何错误只 stderr warn,绝不返回错误
// (调用日志是副产品,不能污染主流程退出码)。
func logUsageBestEffort(rec UsageRecord, now time.Time) {
	if !usageLogEnabled() {
		return
	}
	if err := logUsage(rec, now); err != nil {
		fmt.Fprintf(os.Stderr, "cccc: warn: %v\n", err)
	}
}

// LogHeadlessUsage —— cmdProfile headless 分支的组装入口:
// 把 UsageInfo + profiles.ProfileMeta 拼成 UsageRecord 后 best-effort 落盘。
//
// 取值优先级:
//   - model:profiles.json spec.Model(权威)→ 回退 stream-json 的 message.model;
//   - duration:claude 上报的 duration_ms → 回退本地计时(不可解析流时仍有值)。
func LogHeadlessUsage(profile string, meta profiles.ProfileMeta, u UsageInfo, start time.Time) {
	model := meta.Model
	if model == "" {
		model = u.ModelID
	}
	dur := u.DurationMs
	if dur == 0 {
		dur = time.Since(start).Milliseconds()
	}
	logUsageBestEffort(UsageRecord{
		Time:                start.Format(time.RFC3339),
		Provider:            meta.Provider,
		Profile:             profile,
		Model:               model,
		InputTokens:         u.InputTokens,
		OutputTokens:        u.OutputTokens,
		CacheReadTokens:     u.CacheReadTokens,
		CacheCreationTokens: u.CacheCreationTokens,
		TotalTokens:         u.TotalTokens,
		Mtks:                mtksOf(u.TotalTokens),
		DurationMs:          dur,
	}, start)
}
