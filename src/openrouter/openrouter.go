// openrouter.go —— OpenRouter 公开模型目录(定价 / 上下文)。
//
// 数据源:GET https://openrouter.ai/api/v1/models —— 公开接口,不需要 api key。
// 用途:给 profiles.json 里的模型补 price / context 两栏展示元数据。
//
// 价格单位换算:API 返回的是"每 token 美元"(prompt / completion),
// 展示统一折算成"每百万 token 美元"($/M),即 ×1e6。
package openrouter

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"ccc/src/base"
)

// openRouterModelsURL —— 公开模型目录。
const openRouterModelsURL = "https://openrouter.ai/api/v1/models"

// openRouterCatalog —— 拉一次 OpenRouter 模型目录,按模型 id 索引。
func FetchOpenRouterCatalog() (map[string]OpenRouterModel, error) {
	raw, err := base.HttpsGet(openRouterModelsURL, 20*time.Second)
	if err != nil {
		return nil, fmt.Errorf("fetch openrouter models: %w", err)
	}
	var payload struct {
		Data []OpenRouterModel `json:"data"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("parse openrouter models: %w", err)
	}
	out := make(map[string]OpenRouterModel, len(payload.Data))
	for _, m := range payload.Data {
		out[m.ID] = m
	}
	if len(out) == 0 {
		return nil, errors.New("openrouter catalog is empty (unexpected response)")
	}
	return out, nil
}

// LookupCatalogModel —— 按模型 id 在目录里查对应记录,处理 OpenRouter 的
// "latest" 别名写法。
//
// 目录里"latest"别名的 id 带 '~' 前缀(如 ~deepseek/deepseek-v4-flash-latest),
// 而 profiles.json 里存的常常是裸 id(deepseek/deepseek-v4-flash-latest)——
// 只按精确 id 查会漏掉这些模型,价格永远刷不到(且和 .md 清单对不上:
// 清单里的 '~' 行显示的正是别名记录的价)。
//
// 查找顺序:精确 id → "~"+id(目录里的别名写法)→ 剥掉 '~' 的裸 id。
// 都查不到 → 不存在,调用方跳过该 profile。
func LookupCatalogModel(catalog map[string]OpenRouterModel, id string) (OpenRouterModel, bool) {
	if id == "" {
		return OpenRouterModel{}, false
	}
	if m, ok := catalog[id]; ok {
		return m, true
	}
	if m, ok := catalog["~"+id]; ok {
		return m, true
	}
	if bare := strings.TrimPrefix(id, "~"); bare != id {
		if m, ok := catalog[bare]; ok {
			return m, true
		}
	}
	return OpenRouterModel{}, false
}

// OpenRouterModel —— /api/v1/models 里的一条记录(只取需要的字段)。
type OpenRouterModel struct {
	ID            string `json:"id"`
	ContextLength int    `json:"context_length"`
	Pricing       struct {
		Prompt     string `json:"prompt"`
		Completion string `json:"completion"`
	} `json:"pricing"`
	TopProvider struct {
		MaxCompletionTokens int `json:"max_completion_tokens"`
	} `json:"top_provider"`
	Architecture struct {
		Modality         string   `json:"modality"`
		InputModalities  []string `json:"input_modalities"`
		OutputModalities []string `json:"output_modalities"`
	} `json:"architecture"`
	SupportedParameters []string `json:"supported_parameters"`
}

// supportsTools —— Claude Code 依赖 function calling,模型必须支持 tools 参数
// (如 scaledown/extract 只有 max_tokens,不能直接用)。缺字段时不排除。
func supportsTools(m OpenRouterModel) bool {
	if len(m.SupportedParameters) == 0 {
		return true
	}
	for _, p := range m.SupportedParameters {
		if p == "tools" {
			return true
		}
	}
	return false
}

// isTextModel —— 只保留文本输出模型:output_modalities 非空时必须全是 "text"。
// 缺字段时不排除(目录异常时不误杀),input 侧允许带 image/file 等(vision 模型仍可用)。
func isTextModel(m OpenRouterModel) bool {
	if len(m.Architecture.OutputModalities) == 0 {
		return true
	}
	for _, o := range m.Architecture.OutputModalities {
		if o != "text" {
			return false
		}
	}
	return true
}

// FormatPrice —— 折算成 "$/M" 双栏文案:"0.05, 0.5"(输入, 输出)。
//
// 每 token 美元 ×1e6,保留最多 3 位小数并去掉尾随 0。
func FormatPrice(m OpenRouterModel) string {
	return fmt.Sprintf("%s, %s",
		perMillion(m.Pricing.Prompt),
		perMillion(m.Pricing.Completion))
}

// perMillion 把"每 token 美元"字符串折算成"每百万 token 美元"。
func perMillion(perToken string) string {
	v, err := strconv.ParseFloat(strings.TrimSpace(perToken), 64)
	if err != nil {
		return "0"
	}
	return strconv.FormatFloat(round(v*1e6, 3), 'f', -1, 64)
}

// round —— 四舍五入到 n 位小数(避免 0.018000000000000002 这种浮点尾巴)。
func round(v float64, n int) float64 {
	pow := 1.0
	for i := 0; i < n; i++ {
		pow *= 10
	}
	return float64(int64(v*pow+0.5*sign(v))) / pow
}

func sign(v float64) float64 {
	if v < 0 {
		return -1
	}
	return 1
}

// FormatContext —— 上下文双栏文案:"1M/262K"(上下文 / 最大输出)。
//
// 目录里有些条目(如 openrouter/auto)没有 max_completion_tokens ——
// 这时只给上下文,不写 "/0"(避免看起来像"输出为 0")。
func FormatContext(m OpenRouterModel) string {
	ctx := formatTokens(m.ContextLength)
	if m.TopProvider.MaxCompletionTokens <= 0 {
		return ctx
	}
	return ctx + "/" + formatTokens(m.TopProvider.MaxCompletionTokens)
}

// perMillionFloat 把"每 token 美元"字符串折算成 $/M 数值(排序/排除用)。
// 解析失败 → 0,与 perMillion 的展示口径一致。
func perMillionFloat(perToken string) float64 {
	v, err := strconv.ParseFloat(strings.TrimSpace(perToken), 64)
	if err != nil {
		return 0
	}
	return v * 1e6
}

// ---------- 低价清单生成(cccc models list → scripts/openrouter-models.md) ----------

// DefaultModelListPath —— 清单缺省落点:与 ps1 脚本同目录(相对 CWD;ps1 菜单会传绝对路径)。
const DefaultModelListPath = "scripts/openrouter-models.md"

// minContextTokens —— 清单最低上下文门槛:256K。
//
// 口径与清单展示一致(K = 1000,见 formatTokens):raw 256000 → 展示 "256K" 的模型保留,
// 更小的(131K / 200K / 8K 等短上下文小模型)整条剔除。
const minContextTokens = 256_000

// filterAndSortModels —— 清单条目筛选 + 排序。
//
// 排除规则(D6):
//   - id 以 ":free" 结尾(free 变体)
//   - pricing.prompt < 0(负定价 = BYOK / 路由占位)
//   - prompt == 0 && completion == 0(定价全 0)
//   - context_length < minContextTokens(256K 以下的小模型)
//
// 排序:按输入价(in,$/M)升序。
// 同输入价再按输出价(out)升序,仍相同按 name 字母序。
// 返回保留的条目(已排好序)。
func filterAndSortModels(catalog map[string]OpenRouterModel) []OpenRouterModel {
	kept := make([]OpenRouterModel, 0, len(catalog))
	for _, m := range catalog {
		in := perMillionFloat(m.Pricing.Prompt)
		out := perMillionFloat(m.Pricing.Completion)
		if !isTextModel(m) {
			continue // 非纯文本输出(图像/音频)不进清单
		}
		if !supportsTools(m) {
			continue // 不支持 function calling → Claude Code 用不了
		}
		if m.ContextLength < minContextTokens {
			continue // 上下文不足 256K 的小模型不进清单
		}
		if strings.HasSuffix(m.ID, ":free") {
			continue
		}
		if in < 0 || out < 0 {
			continue
		}
		if in == 0 && out == 0 {
			continue
		}
		kept = append(kept, m)
	}
	sort.Slice(kept, func(i, j int) bool {
		ci := perMillionFloat(kept[i].Pricing.Prompt)
		cj := perMillionFloat(kept[j].Pricing.Prompt)
		if ci != cj {
			return ci < cj
		}
		oi := perMillionFloat(kept[i].Pricing.Completion)
		oj := perMillionFloat(kept[j].Pricing.Completion)
		if oi != oj {
			return oi < oj
		}
		return kept[i].ID < kept[j].ID
	})
	return kept
}

// buildModelListMD 把目录压成机器可解析的 .md 清单文本。
//
// 表头固定(供脚本/人工对照):
//
//	| index | name | in | out | context | context_out |
//
// index 从 1 连续编号且与行序一致;in/out 用 perMillion 的 $/M 文案;
// context/context_out 用 formatTokens(max_completion_tokens 缺失 → 空串)。
// 返回 (md 文本, 保留条数, 排除条数)。
func buildModelListMD(
	catalog map[string]OpenRouterModel, now time.Time,
) (string, int, int, error) {
	kept := filterAndSortModels(catalog)
	excluded := len(catalog) - len(kept)

	var b strings.Builder
	fmt.Fprintf(&b, "<!-- generated by: cccc models list -->\n")
	fmt.Fprintf(&b, "<!-- source: %s -->\n", openRouterModelsURL)
	fmt.Fprintf(&b, "<!-- generated at: %s -->\n", now.Format("2006-01-02 15:04:05"))
	fmt.Fprintf(&b, "<!-- models: %d (excluded %d) -->\n", len(kept), excluded)
	b.WriteString("\n")
	b.WriteString("| index | name | in | out | context | context_out |\n")
	b.WriteString("|---|---|---|---|---|---|\n")
	for i, m := range kept {
		ctxOut := ""
		if m.TopProvider.MaxCompletionTokens > 0 {
			ctxOut = formatTokens(m.TopProvider.MaxCompletionTokens)
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s |\n",
			i+1, m.ID,
			perMillion(m.Pricing.Prompt), perMillion(m.Pricing.Completion),
			formatTokens(m.ContextLength), ctxOut)
	}
	return b.String(), len(kept), excluded, nil
}

// CmdModels —— `cccc models list --out <path>`:拉目录、生成低价清单、原子写盘。
//
// ps1 菜单只调它,不在 PowerShell 侧拼格式化(避免两处口径漂移)。
func CmdModels(args []string) int {
	return base.RunOrExit(func() error {
		out, err := parseModelsArgs(args)
		if err != nil {
			return err
		}
		catalog, err := FetchOpenRouterCatalog()
		if err != nil {
			return err
		}
		md, kept, excluded, err := buildModelListMD(catalog, time.Now())
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return fmt.Errorf("write model list %s: mkdir: %w", out, err)
		}
		if err := os.WriteFile(out, []byte(md), 0o644); err != nil {
			return fmt.Errorf("write model list %s: %w", out, err)
		}
		fmt.Printf("wrote %s: %d model(s) (excluded %d)\n", out, kept, excluded)
		fmt.Println("copy the wanted model ids into profiles.json providers[].profiles[]")
		return nil
	})
}

// parseModelsArgs —— `cccc models [list] [--out <path>]`:可选动作词 `list`
// (usage 与 ps1 都写 `cccc models list`),抽出便于单测参数解析。
func parseModelsArgs(args []string) (string, error) {
	if len(args) > 0 && args[0] == "list" {
		args = args[1:]
	}
	out := DefaultModelListPath
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--out":
			if i+1 >= len(args) {
				return "", fmt.Errorf("usage: cccc models list --out <path> (--out missing value)")
			}
			i++
			out = args[i]
		case strings.HasPrefix(a, "--out="):
			out = strings.TrimPrefix(a, "--out=")
		case strings.HasPrefix(a, "-"):
			return "", fmt.Errorf("unknown flag %q (usage: cccc models list --out <path>)", a)
		default:
			return "", fmt.Errorf("unexpected argument %q (usage: cccc models list --out <path>)", a)
		}
	}
	return out, nil
}

// formatTokens —— token 数 → "1M" / "262K"。
//
// 1M = 1_000_000,K = 1_000;按整数四舍五入(262144 → "262K",1048576 → "1M")。
// 999999 四舍五入到 1000K 时升成 "1M",不出现 "1000K"。
func formatTokens(n int) string {
	if n <= 0 {
		return "0"
	}
	if n >= 1_000_000 {
		return fmt.Sprintf("%.0fM", float64(n)/1e6)
	}
	k := int64(float64(n)/1e3 + 0.5)
	if k >= 1000 {
		return fmt.Sprintf("%.0fM", float64(n)/1e6)
	}
	return fmt.Sprintf("%dK", k)
}
