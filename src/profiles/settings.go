// settings.go —— settings 模板加载 + profile 渲染(占位符替换)。
//
// 模板即事实源:env / theme / enabledPlugins / effort /
// permissions / hooks 全部来自 settings.template.json,cccc 不内部合成 env。
// profiles.json 只提供三个动态值:token(providers[].token)、base_url
// (providers[].base_url)、三档模型(profiles[].model/haiku/sonnet/opus)。
//
// 模板两份来源(内嵌保底 + 运行时覆盖):
//   - 内嵌副本:src/profiles/settings.template.json 经 go:embed 打进 exe(默认)
//   - 运行时覆盖:<exeDir>/settings.template.json 存在则优先,改模板不用重编译
//
// 外部文件解析失败 → 报错(不静默回退内嵌):静默回退会让用户拿到
// 自己没配的 hooks/permissions 且毫无察觉。
package profiles

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ccc/src/base"
	"ccc/src/paths"
)

//go:embed settings.template.json
var embeddedSettingsTemplate []byte

// 模板占位符。模板里凡是值含 "${NAME}" 的字符串都会在渲染时被替换;
// 找不到对应值的占位符 → 报错,不输出半成品 settings。
const (
	phToken   = "${TOKEN}"
	phBaseURL = "${BASE_URL}"
	phModel   = "${MODEL}"
	phHaiku   = "${HAIKU}"
	phSonnet  = "${SONNET}"
	phOpus    = "${OPUS}"
)

// SettingsTemplatePathFn —— 模板路径解析(测试可换到临时目录)。
var SettingsTemplatePathFn = func() string {
	return filepath.Join(paths.ExeDir(), "settings.template.json")
}

// LoadSettingsTemplate —— 读模板:外部覆盖优先,缺省用内嵌副本。
// 外部文件存在但解析失败 → 报错(含路径,可定位);模板必须是 JSON object。
func LoadSettingsTemplate() (base.Jval, error) {
	path := SettingsTemplatePathFn()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			data = embeddedSettingsTemplate
		} else {
			return base.Jval{}, fmt.Errorf("settings template: read %s: %w", path, err)
		}
	}
	tpl, err := base.ParseOrderedJSON(data)
	if err != nil {
		return base.Jval{}, fmt.Errorf("settings template: parse %s: %w", path, err)
	}
	if tpl.Kind != base.JObject {
		return base.Jval{}, fmt.Errorf("settings template: %s must be a JSON object", path)
	}
	return tpl, nil
}

// RenderSettings —— 模板 + profile 数据 → 最终文档(保序 base.Jval)。
//
// 规则:
//   - 深拷贝模板,递归替换字符串值里的 ${TOKEN} / ${BASE_URL} / ${MODEL} /
//     ${HAIKU} / ${SONNET} / ${OPUS}(haiku/sonnet/opus 缺省回落 model)
//
// 不改模板本身;每次渲染都是新拷贝。
func RenderSettings(tpl base.Jval, spec ProfileSpec, token, baseURL string) (base.Jval, error) {
	haiku, sonnet, opus := spec.Haiku, spec.Sonnet, spec.Opus
	if haiku == "" {
		haiku = spec.Model
	}
	if sonnet == "" {
		sonnet = spec.Model
	}
	if opus == "" {
		opus = spec.Model
	}
	// placeholderOrder 固定替换顺序 —— 必须按 slice 遍历,不能按 map:
	// 若 profile 值里含 "${...}" 字面量,map 随机序会让"替换 or 报未定义占位符"
	// 变成抛硬币(实测 200 次渲染两种结局都出现)。
	var placeholderOrder = []struct{ ph, val string }{
		{phToken, token},
		{phBaseURL, baseURL},
		{phModel, spec.Model},
		{phHaiku, haiku},
		{phSonnet, sonnet},
		{phOpus, opus},
	}
	for _, p := range placeholderOrder {
		if strings.Contains(p.val, "${") {
			return base.Jval{}, fmt.Errorf(
				"settings render: profile %q value for %s contains \"${\" — "+
					"refusing to substitute (would be nondeterministic/self-referential)",
				spec.Name, p.ph)
		}
	}

	doc := tpl.Clone()
	var missingErr error
	substitutePlaceholders(&doc, placeholderOrder, &missingErr)
	if missingErr != nil {
		return base.Jval{}, missingErr
	}
	return doc, nil
}

// substitutePlaceholders —— 递归替换字符串值里的占位符(按固定 slice 顺序)。
// 未定义的占位符(值不在列表里)记到 missingErr,渲染方报错。
func substitutePlaceholders(v *base.Jval, pairs []struct{ ph, val string }, missingErr *error) {
	if *missingErr != nil {
		return
	}
	switch v.Kind {
	case base.JObject:
		for _, k := range v.Keys {
			child := v.Vals[k]
			substitutePlaceholders(&child, pairs, missingErr)
			v.Vals[k] = child
		}
	case base.JArray:
		for i := range v.Arr {
			substitutePlaceholders(&v.Arr[i], pairs, missingErr)
		}
	case base.JString:
		s := v.Str
		for _, p := range pairs {
			s = strings.ReplaceAll(s, p.ph, p.val)
		}
		if strings.Contains(s, "${") {
			*missingErr = fmt.Errorf(
				"settings template: unresolved placeholder in %q (known: %s)",
				s, strings.Join(knownPlaceholderNames(), ", "))
			return
		}
		v.Str = s
	}
}

// knownPlaceholderNames —— 报错信息用,列出已知占位符名。
func knownPlaceholderNames() []string {
	return []string{phToken, phBaseURL, phModel, phHaiku, phSonnet, phOpus}
}

// BuildSettingsBytes —— 运行路径:模板渲染 + 序列化,
// 给 claude 的 --settings 用(写到临时文件再传路径,不含 current_Model_Provider)。
func BuildSettingsBytes(spec ProfileSpec, token, baseURL string) ([]byte, error) {
	tpl, err := LoadSettingsTemplate()
	if err != nil {
		return nil, err
	}
	doc, err := RenderSettings(tpl, spec, token, baseURL)
	if err != nil {
		return nil, err
	}
	return base.MarshalOrderedDoc(doc), nil
}
