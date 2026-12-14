// openrouter_test.go —— OpenRouter 目录的取数与格式化单测(不联网)。

package openrouter

import (
	"strings"
	"testing"
	"time"
)

// TestParseModelsArgs —— `cccc models [list] [--out <path>]` 参数解析。
// 回归点:usage/ps1 都写 `cccc models list`,动作词不能被当成意外位置参数。
func TestParseModelsArgs(t *testing.T) {
	cases := []struct {
		name string
		in   []string
		want string
		err  string
	}{
		{"verb-and-out", []string{"list", "--out", "a.md"}, "a.md", ""},
		{"verb-only", []string{"list"}, DefaultModelListPath, ""},
		{"no-verb", []string{"--out", "b.md"}, "b.md", ""},
		{"equals-form", []string{"list", "--out=c.md"}, "c.md", ""},
		{"missing-value", []string{"list", "--out"}, "", "--out missing value"},
		{"unknown-flag", []string{"list", "--nope"}, "", "unknown flag"},
		{"stray-arg", []string{"list", "extra"}, "", "unexpected argument"},
	}
	for _, c := range cases {
		got, err := parseModelsArgs(c.in)
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: err=%v want contains %q", c.name, err, c.err)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%s: got (%q,%v) want %q", c.name, got, err, c.want)
		}
	}
}

// TestFormatTokens —— token 数 → "1M" / "262K" / "131K"。
func TestFormatTokens(t *testing.T) {
	cases := []struct {
		in   int
		want string
	}{
		{0, "0"},
		{32768, "33K"},
		{131072, "131K"},
		{262144, "262K"},
		{999999, "1M"}, // 四舍五入到 1000K 时升 M,不出现 "1000K"
		{1000000, "1M"},
		{1048575, "1M"},
		{1048576, "1M"},
		{2000000, "2M"},
	}
	for _, c := range cases {
		if got := formatTokens(c.in); got != c.want {
			t.Errorf("formatTokens(%d)=%q want %q", c.in, got, c.want)
		}
	}
}

// TestFormatContextWithoutMaxCompletion —— 目录里缺 max_completion_tokens 的条目
// 只给上下文,不写 "/0"。
func TestFormatContextWithoutMaxCompletion(t *testing.T) {
	var m OpenRouterModel
	m.ContextLength = 1048576
	if got := FormatContext(m); got != "1M" {
		t.Errorf("formatContext=%q want \"1M\"", got)
	}
	m.TopProvider.MaxCompletionTokens = 235929
	if got := FormatContext(m); got != "1M/236K" {
		t.Errorf("formatContext=%q want \"1M/236K\"", got)
	}
}

// TestFormatPrice —— 每 token 美元 → 每百万美元的双栏文案。
func TestFormatPrice(t *testing.T) {
	var m OpenRouterModel
	m.Pricing.Prompt = "0.0000002"
	m.Pricing.Completion = "0.0000005"
	if got := FormatPrice(m); got != "0.2, 0.5" {
		t.Errorf("formatPrice=%q want \"0.2, 0.5\"", got)
	}

	m.Pricing.Prompt = "0.000000018"
	m.Pricing.Completion = "0.00000009"
	if got := FormatPrice(m); got != "0.018, 0.09" {
		t.Errorf("formatPrice=%q want \"0.018, 0.09\"", got)
	}
}

// TestFormatPriceBadInput —— 定价字段坏掉时退化成 "0",不炸。
func TestFormatPriceBadInput(t *testing.T) {
	var m OpenRouterModel
	m.Pricing.Prompt = "n/a"
	m.Pricing.Completion = ""
	if got := FormatPrice(m); got != "0, 0" {
		t.Errorf("formatPrice=%q want \"0, 0\"", got)
	}
}

// TestFormatContext —— 上下文双栏:"1M/236K"。
func TestFormatContext(t *testing.T) {
	var m OpenRouterModel
	m.ContextLength = 1048576
	m.TopProvider.MaxCompletionTokens = 235929
	if got := FormatContext(m); got != "1M/236K" {
		t.Errorf("formatContext=%q want \"1M/236K\"", got)
	}
}

// ---------- cccc models list 单测 ----------

// mkModel —— 造一条目录记录(便于构造不同价格/上下文的测试用例)。
func mkModel(id, prompt, completion string, ctx, maxOut int) OpenRouterModel {
	var m OpenRouterModel
	m.ID = id
	m.Pricing.Prompt = prompt
	m.Pricing.Completion = completion
	m.ContextLength = ctx
	m.TopProvider.MaxCompletionTokens = maxOut
	m.Architecture.OutputModalities = []string{"text"}
	m.SupportedParameters = []string{"tools", "tool_choice"}
	return m
}

// TestFilterAndSortModels —— D6 排除规则 + 按输入价 in 升序(同 in 再按 out、name)。
func TestFilterAndSortModels(t *testing.T) {
	const ctx = 262144 // 上下文达标(≥ 256K),否则会被上下文门槛先滤掉
	catalog := map[string]OpenRouterModel{
		"m/free":    mkModel("m/free", "0", "0", ctx, 100),                         // 全 0 → 排除
		"m/neg":     mkModel("m/neg", "-0.1", "0.2", ctx, 100),                     // 负定价 → 排除
		"m/freevar": mkModel("m/freevar", "0", "0", ctx, 100),                      // 全 0 → 排除
		"m/nonzero": mkModel("m/nonzero:free", "0.0000001", "0.0000001", ctx, 100), // :free 后缀即使有价 → 排除
		"m/zeta":    mkModel("m/zeta", "0.0000002", "0.0000002", ctx, 100),
		"m/alpha":   mkModel("m/alpha", "0.0000001", "0.0000003", ctx, 100), // 总价同 zeta → name 序在前
		"m/dear":    mkModel("m/dear", "0.000001", "0.000002", ctx, 100),
	}
	// 非纯文本输出(图像/音频)→ 排除,哪怕价格再低
	img := mkModel("m/img", "0.0000001", "0.0000001", ctx, 100)
	img.Architecture.OutputModalities = []string{"text", "image"}
	catalog["m/img"] = img
	// vision 输入但文本输出 → 保留
	vision := mkModel("m/vision", "0.0000001", "0.0000001", ctx, 100)
	vision.Architecture.InputModalities = []string{"text", "image"}
	catalog["m/vision"] = vision
	// 不支持 tools(function calling)→ 排除:Claude Code 用不了(如 scaledown/extract)
	noTools := mkModel("m/extract", "0.0000001", "0.0000001", ctx, 100)
	noTools.SupportedParameters = []string{"max_tokens"}
	catalog["m/extract"] = noTools
	// 上下文不足 256K 的小模型 → 排除(哪怕价格最低)
	catalog["m/small"] = mkModel("m/small", "0.00000001", "0.00000001", 131072, 100)
	kept := filterAndSortModels(catalog)
	if len(kept) != 4 {
		t.Fatalf("kept=%d want 4 (free/neg/image-out/small-ctx excluded)", len(kept))
	}
	// vision(in 0.1) 最低;alpha(in 0.1) 与 vision 同输入价 → out 小的 vision 在前;
	// zeta(in 0.2) 次之;dear(in 1.0) 最后
	want := []string{"m/vision", "m/alpha", "m/zeta", "m/dear"}
	for i, w := range want {
		if kept[i].ID != w {
			t.Errorf("kept[%d]=%s want %s", i, kept[i].ID, w)
		}
	}
}

// TestFilterAndSortModelsContextThreshold —— 上下文门槛边界:raw 256000(展示 "256K")保留,
// 略小的排除;context_length 缺失(0)也排除。
func TestFilterAndSortModelsContextThreshold(t *testing.T) {
	catalog := map[string]OpenRouterModel{
		"m/at":      mkModel("m/at", "0.0000001", "0.0000001", minContextTokens, 100),
		"m/below":   mkModel("m/below", "0.0000002", "0.0000002", minContextTokens-1, 100),
		"m/missing": mkModel("m/missing", "0.0000003", "0.0000003", 0, 100),
	}
	kept := filterAndSortModels(catalog)
	if len(kept) != 1 || kept[0].ID != "m/at" {
		t.Fatalf("kept=%v want only m/at", kept)
	}
}

// TestFilterAndSortModelsByInputPrice —— 排序只看输入价(in),不是 in+out 总价。
//
// 两条能区分两种口径的条目:
//   - m/cheap_in : in 0.5, out 0.5(总价 1.0)
//   - m/cheap_sum: in 0.6, out 0.0(总价 0.6)
//
// 按总价排 cheap_sum 在前;按输入价排 cheap_in 在前 —— 清单必须按输入价排
// (与 profiles.json 的组内排序同一口径)。
func TestFilterAndSortModelsByInputPrice(t *testing.T) {
	const ctx = 262144
	catalog := map[string]OpenRouterModel{
		"m/cheap_in":  mkModel("m/cheap_in", "0.0000005", "0.0000005", ctx, 100),
		"m/cheap_sum": mkModel("m/cheap_sum", "0.0000006", "0", ctx, 100),
	}
	kept := filterAndSortModels(catalog)
	if len(kept) != 2 {
		t.Fatalf("kept=%d want 2", len(kept))
	}
	want := []string{"m/cheap_in", "m/cheap_sum"}
	for i, w := range want {
		if kept[i].ID != w {
			t.Errorf("kept[%d]=%s want %s (sorted by input price, not in+out)", i, kept[i].ID, w)
		}
	}
}

// TestBuildModelListMD —— 生成 .md:表头固定 / index 连续 / 两栏口径 / 元信息。
func TestBuildModelListMD(t *testing.T) {
	catalog := map[string]OpenRouterModel{
		"m/dear":  mkModel("m/dear", "0.000001", "0.000002", 1048576, 235929),
		"m/noout": mkModel("m/noout", "0.0000002", "0.0000005", 1048576, 0), // 无 max_completion_tokens
	}
	md, kept, excluded, err := buildModelListMD(catalog, time.Now())
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if kept != 2 || excluded != 0 {
		t.Fatalf("kept=%d excluded=%d", kept, excluded)
	}
	// 表头契约(菜单 3 解析依赖)
	if !strings.Contains(md, "| index | name | in | out | context | context_out |") {
		t.Errorf("missing header:\n%s", md)
	}
	// 排序:输入价 in 0.2(noout) < 1(dear)
	if !strings.Contains(md, "| 1 | m/noout | 0.2 | 0.5 | 1M |  |") {
		t.Errorf("missing row noout:\n%s", md)
	}
	if !strings.Contains(md, "| 2 | m/dear | 1 | 2 | 1M | 236K |") {
		t.Errorf("missing row dear:\n%s", md)
	}
	// 元信息
	if !strings.Contains(md, openRouterModelsURL) {
		t.Errorf("missing source url:\n%s", md)
	}
}
