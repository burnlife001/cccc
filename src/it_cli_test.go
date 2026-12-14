package main

// it_cli_test.go ——【集成层】export 脱敏(方案.md #2)的参数解析与 mask 纯函数测试。
// 本文件留在 src 根:被测主体是 cli.go 的内部符号,见 sourceMap.md 测试归位规则。

import (
	"strings"
	"testing"
)

func TestParseExportArgs(t *testing.T) {
	cases := []struct {
		name    string
		sub     []string
		wantRaw bool
		wantP   string
		wantErr bool
	}{
		{name: "profile only", sub: []string{"minimax"}, wantP: "minimax"},
		{name: "raw before", sub: []string{"--raw", "minimax"}, wantRaw: true, wantP: "minimax"},
		{name: "raw after", sub: []string{"minimax", "--raw"}, wantRaw: true, wantP: "minimax"},
		{name: "missing profile", sub: []string{"--raw"}, wantErr: true},
		{name: "no args", sub: nil, wantErr: true},
		{name: "two profiles", sub: []string{"a", "b"}, wantErr: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			raw, profile, err := parseExportArgs(c.sub)
			if c.wantErr {
				if err == nil {
					t.Fatalf("parseExportArgs(%v) = raw=%v p=%q, nil; want error", c.sub, raw, profile)
				}
				return
			}
			if err != nil || raw != c.wantRaw || profile != c.wantP {
				t.Fatalf("parseExportArgs(%v) = raw=%v p=%q err=%v; want raw=%v p=%q",
					c.sub, raw, profile, err, c.wantRaw, c.wantP)
			}
		})
	}
}

func TestMaskSettingsToken(t *testing.T) {
	in := []byte(`{
  "env": {
    "ANTHROPIC_BASE_URL": "https://api.example.com",
    "ANTHROPIC_AUTH_TOKEN": "sk-super-secret-token",
    "ANTHROPIC_MODEL": "m"
  },
  "permissions": {"defaultMode": "bypassPermissions", "allow": ["Bash"]}
}
`)
	out, err := maskSettingsToken(in)
	if err != nil {
		t.Fatalf("maskSettingsToken: %v", err)
	}
	s := string(out)
	if strings.Contains(s, "sk-super-secret-token") {
		t.Fatalf("token leaked in masked output:\n%s", s)
	}
	if !strings.Contains(s, "***REDACTED***") {
		t.Fatalf("redaction marker missing:\n%s", s)
	}
	for _, keep := range []string{"https://api.example.com", `"ANTHROPIC_MODEL"`, "bypassPermissions"} {
		if !strings.Contains(s, keep) {
			t.Fatalf("non-token field %q lost:\n%s", keep, s)
		}
	}
}

// TestMaskSettingsTokenMissingEnv —— env 不是对象时必须报错而非输出半成品。
func TestMaskSettingsTokenMissingEnv(t *testing.T) {
	if _, err := maskSettingsToken([]byte(`{"env": 42}`)); err == nil {
		t.Fatal("want error for non-object env")
	}
	if _, err := maskSettingsToken([]byte(`not json`)); err == nil {
		t.Fatal("want error for invalid JSON")
	}
}

// TestArrangeHeadlessArgsInlinePrompt —— -p=value 的值在同一参数里,
// 不能把紧随其后的用户参数当成 prompt 值一起跳过。
func TestArrangeHeadlessArgsInlinePrompt(t *testing.T) {
	args := []string{"--model", "m1", "-p=hello", "--verbose"}
	got := arrangeHeadlessArgs(args, 2)
	want := []string{"-p=hello", "--model", "m1", "--verbose"}
	if len(got) != len(want) {
		t.Fatalf("got %v; want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v; want %v", got, want)
		}
	}
}
