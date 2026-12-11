// profiles.go —— 明文 profile 数据源。
//
// 数据文件:<exeDir>/profiles.json(可由 CCC_PROFILES_PATH 指向别处;相对路径
// 相对 <exeDir> 解析)。文件里直接存 apikey 明文 —— 这是本工具去加密后的
// 有意取舍:不提供任何加密、DPAPI、主密码或受限 ACL。
//
// JSON 形状:
//
//	{
//	  "providers": [
//	    {
//	      "title": "openrouter",
//	      "base_url": "https://openrouter.ai/api",
//	      "token": "sk-or-...",
//	      "profiles": [
//	        {
//	          "name":    "openrouter_qwen38_27b",
//	          "model":   "qwen/qwen3.8-27b",
//	          "haiku":   "...", "sonnet": "...", "opus": "...",
//	          "price":   "0.05, 0.5",
//	          "context": "1M/262K"
//	        }
//	      ]
//	    }
//	  ]
//	}
//
// token / base_url 是 provider 级(同一供应商的多个 profile 共用)；
// name / model 必填，其余字段可选。
package profiles

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ccc/src/base"
	"ccc/src/paths"
)

// File 是 profiles.json 的顶层结构。
type File struct {
	Providers []Provider `json:"providers"`
}

// Provider 是一个供应商条目(token + base_url + 若干 profile)。
type Provider struct {
	Title    string        `json:"title"`
	BaseURL  string        `json:"base_url"`
	Token    string        `json:"token"`
	Profiles []ProfileSpec `json:"profiles"`
}

// ProfileSpec 是 profiles[] 的一个元素。
type ProfileSpec struct {
	Name    string `json:"name"`  // cccc 调用名
	Model   string `json:"model"` // 供应商模型 id
	Haiku   string `json:"haiku"` // 可选三档覆盖
	Sonnet  string `json:"sonnet"`
	Opus    string `json:"opus"`
	Price   string `json:"price"`   // 可选展示元数据:"0.05, 0.5"
	Context string `json:"context"` // 可选展示元数据:"1M/262K"
}

// ProfileMeta 是 headless 调用统计日志需要的 profile 元数据。
type ProfileMeta struct {
	Provider string // provider title
	Model    string // profiles[].model
}

// ProfileSource 描述列表里的一行。
type ProfileSource struct {
	Name       string // profiles[].name
	EntryTitle string // 所属 provider title
	Model      string // profiles[].model
	Price      string // profiles[].price
	Context    string // profiles[].context
}

// ProfilesPath —— 只认 CCC_PROFILES_PATH;未设置时默认 <exeDir>/profiles.json。
// 相对路径相对 <exeDir> 解析(整个项目目录可随意搬动)。
func ProfilesPath() string {
	p := os.Getenv("CCC_PROFILES_PATH")
	if p == "" {
		return filepath.Join(paths.ExeDir(), "profiles.json")
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(paths.ExeDir(), p)
	}
	return p
}

// Load 读取并解析 profiles.json。
func Load() (File, error) {
	path := ProfilesPath()
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return File{}, fmt.Errorf(
				"profiles: %s not found — create it (see profiles.example.json for the shape)", path)
		}
		return File{}, fmt.Errorf("profiles: read %s: %w", path, err)
	}
	var f File
	if err := json.Unmarshal(data, &f); err != nil {
		return File{}, fmt.Errorf("profiles: parse %s: %w", path, err)
	}
	for i := range f.Providers {
		if f.Providers[i].Title == "" {
			f.Providers[i].Title = fmt.Sprintf("provider-%d", i+1)
		}
	}
	return f, nil
}

// profileAt 在文件里按 name 找第一条合法 profile。
func profileAt(f File, name string) (Provider, ProfileSpec, bool) {
	for _, p := range f.Providers {
		for _, spec := range p.Profiles {
			if !validSpec(spec) {
				continue
			}
			if spec.Name == name {
				return p, spec, true
			}
		}
	}
	return Provider{}, ProfileSpec{}, false
}

// validSpec —— name 与 model 都非空才算一条可用 profile。
func validSpec(s ProfileSpec) bool {
	return strings.TrimSpace(s.Name) != "" && strings.TrimSpace(s.Model) != ""
}

// LoadProfileParts 取渲染所需的动态要素:spec、token、base_url、provider title。
func LoadProfileParts(name string) (ProfileSpec, string, string, string, error) {
	var zero ProfileSpec
	if strings.TrimSpace(name) == "" {
		return zero, "", "", "", errors.New("cccc: profile name is empty")
	}
	f, err := Load()
	if err != nil {
		return zero, "", "", "", err
	}
	p, spec, ok := profileAt(f, name)
	if !ok {
		return zero, "", "", "", fmt.Errorf("%w in %s: %s",
			base.ErrProfileNotFound, ProfilesPath(), name)
	}
	if strings.TrimSpace(p.Token) == "" {
		return zero, "", "", "", fmt.Errorf(
			"profiles: provider %q has no token (set providers[].token in %s)",
			p.Title, ProfilesPath())
	}
	return spec, p.Token, p.BaseURL, p.Title, nil
}

// LoadProfile 渲染 profile 的 settings JSON 字节。
func LoadProfile(name string) ([]byte, error) {
	data, _, err := LoadProfileWithMeta(name)
	return data, err
}

// LoadProfileWithMeta 同时返回供应商与模型 id(调用统计日志用)。
func LoadProfileWithMeta(name string) ([]byte, ProfileMeta, error) {
	var meta ProfileMeta
	spec, token, baseURL, provider, err := LoadProfileParts(name)
	if err != nil {
		return nil, meta, err
	}
	meta = ProfileMeta{Provider: provider, Model: spec.Model}
	data, err := BuildSettingsBytes(spec, token, baseURL)
	if err != nil {
		return nil, meta, err
	}
	return data, meta, nil
}

// ResolveProfile —— 与 LoadProfile 同义,保留旧调用名。
func ResolveProfile(name string) ([]byte, error) {
	return LoadProfile(name)
}

// ResolveProfileWithMeta —— 与 LoadProfileWithMeta 同义,保留旧调用名。
func ResolveProfileWithMeta(name string) ([]byte, ProfileMeta, error) {
	return LoadProfileWithMeta(name)
}

// ListProfilesRich 按文件顺序列出全部合法 profile(同名取首个)。
func ListProfilesRich() ([]string, []ProfileSource, error) {
	f, err := Load()
	if err != nil {
		return nil, nil, err
	}
	seen := map[string]bool{}
	var names []string
	var sources []ProfileSource
	for _, p := range f.Providers {
		for _, spec := range p.Profiles {
			if !validSpec(spec) || seen[spec.Name] {
				continue
			}
			seen[spec.Name] = true
			names = append(names, spec.Name)
			sources = append(sources, ProfileSource{
				Name:       spec.Name,
				EntryTitle: p.Title,
				Model:      spec.Model,
				Price:      spec.Price,
				Context:    spec.Context,
			})
		}
	}
	return names, sources, nil
}

// ListProfiles 只返回 profile 名。
func ListProfiles() ([]string, error) {
	names, _, err := ListProfilesRich()
	return names, err
}

// ListProfileNames —— 读不出来时降级返回空切片(供 "Available profiles" 提示)。
func ListProfileNames() []string {
	names, err := ListProfiles()
	if err != nil {
		return nil
	}
	return names
}

// JoinNames —— 提示文案用。
func JoinNames(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return strings.Join(names, ", ")
}
