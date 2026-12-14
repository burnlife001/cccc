package profiles

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ccc/src/base"
)

// writeProfiles 把 JSON 写进临时目录并让 ProfilesPath 指向它。
func writeProfiles(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "profiles.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write profiles.json: %v", err)
	}
	t.Setenv("CCC_PROFILES_PATH", path)
	return path
}

const sampleProfiles = `{
  "providers": [
    {
      "title": "openrouter",
      "base_url": "https://openrouter.ai/api",
      "token": "sk-or-test",
      "profiles": [
        {"name": "qwen", "model": "qwen/qwen3", "price": "0.05, 0.5", "context": "262K/32K"},
        {"name": "glm", "model": "zhipu/glm", "haiku": "glm-fast"}
      ]
    },
    {
      "title": "other",
      "base_url": "https://api.other",
      "token": "sk-other",
      "profiles": [
        {"name": "solo", "model": "other-model"}
      ]
    }
  ]
}`

func TestLoadProfileParts(t *testing.T) {
	writeProfiles(t, sampleProfiles)

	spec, token, baseURL, provider, err := LoadProfileParts("glm")
	if err != nil {
		t.Fatalf("LoadProfileParts: %v", err)
	}
	if spec.Model != "zhipu/glm" || spec.Haiku != "glm-fast" {
		t.Errorf("spec = %+v", spec)
	}
	if token != "sk-or-test" || baseURL != "https://openrouter.ai/api" || provider != "openrouter" {
		t.Errorf("token=%q baseURL=%q provider=%q", token, baseURL, provider)
	}
}

func TestLoadProfilePartsNotFound(t *testing.T) {
	writeProfiles(t, sampleProfiles)
	_, _, _, _, err := LoadProfileParts("nope")
	if !errors.Is(err, base.ErrProfileNotFound) {
		t.Fatalf("err = %v; want ErrProfileNotFound", err)
	}
}

func TestLoadProfilePartsMissingToken(t *testing.T) {
	writeProfiles(t, `{"providers":[{"title":"x","profiles":[{"name":"p","model":"m"}]}]}`)
	_, _, _, _, err := LoadProfileParts("p")
	if err == nil || !strings.Contains(err.Error(), "no token") {
		t.Fatalf("err = %v; want missing-token error", err)
	}
}

func TestListProfilesRich(t *testing.T) {
	writeProfiles(t, sampleProfiles)
	names, sources, err := ListProfilesRich()
	if err != nil {
		t.Fatalf("ListProfilesRich: %v", err)
	}
	want := []string{"qwen", "glm", "solo"}
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Fatalf("names = %v; want %v", names, want)
	}
	if sources[0].Price != "0.05, 0.5" || sources[0].EntryTitle != "openrouter" {
		t.Errorf("first source = %+v", sources[0])
	}
}

func TestLoadMissingFile(t *testing.T) {
	t.Setenv("CCC_PROFILES_PATH", filepath.Join(t.TempDir(), "absent.json"))
	_, err := ListProfiles()
	if err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("err = %v; want not-found error", err)
	}
}

func TestResolveProfileRendersSettings(t *testing.T) {
	writeProfiles(t, sampleProfiles)
	data, meta, err := ResolveProfileWithMeta("qwen")
	if err != nil {
		t.Fatalf("ResolveProfileWithMeta: %v", err)
	}
	if meta.Provider != "openrouter" || meta.Model != "qwen/qwen3" {
		t.Errorf("meta = %+v", meta)
	}
	s := string(data)
	if !strings.Contains(s, "sk-or-test") {
		t.Fatal("token not rendered into settings")
	}
	if !strings.Contains(s, "https://openrouter.ai/api") {
		t.Fatal("base_url not rendered into settings")
	}
	if strings.Contains(s, "${") {
		t.Fatalf("unresolved placeholder in settings:\n%s", s)
	}
	if strings.Contains(s, "modelPicker") {
		t.Fatalf("modelPicker must not be rendered:\n%s", s)
	}
}
