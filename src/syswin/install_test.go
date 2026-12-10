// install_test.go —— install.go 纯函数 + InstallLink 表驱动测试。
//
// 不真实修改注册表(集成验证留给手动冒烟);
// 这里覆盖纯逻辑:路径包含判断、符号链接创建/复用/升级兼容。

package syswin

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ccc/src/base"
)

// ----- pathContains -----

func TestPathContains(t *testing.T) {
	tests := []struct {
		name string
		path string
		dir  string
		want bool
	}{
		{"empty_path", "", `C:\Users\yg\.local\bin`, false},
		{"empty_dir", "C:\\Windows;C:\\Program Files", "", false},
		{"both_empty", "", "", false},
		{"present_exact", `C:\Windows;C:\Users\yg\.local\bin;C:\Program Files`,
			`C:\Users\yg\.local\bin`, true},
		{"present_first", `C:\Users\yg\.local\bin;C:\Windows`,
			`C:\Users\yg\.local\bin`, true},
		{"present_last", `C:\Windows;C:\Users\yg\.local\bin`,
			`C:\Users\yg\.local\bin`, true},
		{"absent", `C:\Windows;C:\Program Files`,
			`C:\Users\yg\.local\bin`, false},
		{"prefix_substring_not_match", `C:\Users\yg\.local\bin-backup`,
			`C:\Users\yg\.local\bin`, false},
		{"case_insensitive_match", `C:\WINDOWS;C:\Users\YG\.LOCAL\BIN`,
			`c:\users\yg\.local\bin`, true},
		{"trailing_slash_ignored_in_path_entry",
			`C:\Windows;C:\Users\yg\.local\bin\;C:\Program Files`,
			`C:\Users\yg\.local\bin`, true},
		{"trailing_slash_ignored_in_dir",
			`C:\Windows;C:\Users\yg\.local\bin`,
			`C:\Users\yg\.local\bin\`, true},
		{"trailing_backslash_ignored_in_path_entry",
			`C:\Windows;C:\Users\yg\.local\bin\;C:\Program Files`,
			`C:\Users\yg\.local\bin`, true},
		{"single_entry_match", `C:\Users\yg\.local\bin`,
			`C:\Users\yg\.local\bin`, true},
		{"single_entry_no_match", `C:\Windows`,
			`C:\Users\yg\.local\bin`, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := pathContains(tc.path, tc.dir)
			if got != tc.want {
				t.Fatalf("pathContains(%q, %q)\n got=%v\nwant=%v",
					tc.path, tc.dir, got, tc.want)
			}
		})
	}
}

// ----- samePath -----

func TestSamePath(t *testing.T) {
	tests := []struct {
		a, b string
		want bool
	}{
		{`C:\Foo\Bar.exe`, `C:\Foo\Bar.exe`, true},
		{`C:\Foo\Bar.exe`, `c:\foo\bar.EXE`, true}, // Windows 大小写不敏感
		{`C:\Foo\Bar.exe`, `C:\Foo\Baz.exe`, false},
		{``, `C:\Foo`, false},
		{``, ``, true},
		{`C:\Foo\.\Bar.exe`, `C:\Foo\Bar.exe`, true}, // Clean 归一化
	}
	for _, tc := range tests {
		t.Run(tc.a+"_"+tc.b, func(t *testing.T) {
			if got := samePath(tc.a, tc.b); got != tc.want {
				t.Fatalf("samePath(%q,%q)=%v want=%v", tc.a, tc.b, got, tc.want)
			}
		})
	}
}

// ----- InstallLink -----
//
// 通过 t.Setenv("USERPROFILE") 把 InstallLocalBinDir 指向 t.TempDir()。

func TestInstallLinkFresh(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("HOME", tmp)

	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "cccc.exe")
	if err := os.WriteFile(src, []byte("FAKE-EXE-A"), 0o755); err != nil {
		t.Fatal(err)
	}

	res, err := InstallLink(src)
	if err != nil {
		t.Fatalf("InstallLink: %v", err)
	}
	wantDst := filepath.Join(tmp, ".local", "bin", "cccc.exe")
	if res.DstPath != wantDst {
		t.Fatalf("DstPath=%q want=%q", res.DstPath, wantDst)
	}
	if res.Action != "linked" {
		t.Fatalf("Action=%q want=linked", res.Action)
	}
	if res.Target != src {
		t.Fatalf("Target=%q want=%q", res.Target, src)
	}

	// 验证 dst 真的是 symlink,指向 src
	li, err := os.Lstat(wantDst)
	if err != nil {
		t.Fatalf("Lstat dst: %v", err)
	}
	if li.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("dst is not a symlink: mode=%v", li.Mode())
	}
	target, err := os.Readlink(wantDst)
	if err != nil {
		t.Fatalf("Readlink: %v", err)
	}
	if !samePath(target, src) {
		t.Fatalf("Readlink target=%q want=%q", target, src)
	}
}

func TestInstallLinkUnchanged(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("HOME", tmp)

	// 先建一份正确指向的 symlink
	if err := os.MkdirAll(filepath.Join(tmp, ".local", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "cccc.exe")
	if err := os.WriteFile(src, []byte("FAKE-EXE-SAME"), 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(tmp, ".local", "bin", "cccc.exe")
	if err := os.Symlink(src, dst); err != nil {
		t.Fatal(err)
	}

	res, err := InstallLink(src)
	if err != nil {
		t.Fatalf("InstallLink: %v", err)
	}
	if res.Action != "unchanged" {
		t.Fatalf("Action=%q want=unchanged", res.Action)
	}
	// symlink 未被替换:target 仍指向 src,modtime 不变(简化:读 Readlink 验证)
	got, err := os.Readlink(dst)
	if err != nil {
		t.Fatalf("Readlink: %v", err)
	}
	if !samePath(got, src) {
		t.Fatalf("Readlink=%q want=%q (unchanged 不应改 symlink)", got, src)
	}
}

func TestInstallLinkReplaceStaleSymlink(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("HOME", tmp)

	if err := os.MkdirAll(filepath.Join(tmp, ".local", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 旧 symlink 指向别处
	staleDir := t.TempDir()
	staleSrc := filepath.Join(staleDir, "old-cccc.exe")
	if err := os.WriteFile(staleSrc, []byte("OLD"), 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(tmp, ".local", "bin", "cccc.exe")
	if err := os.Symlink(staleSrc, dst); err != nil {
		t.Fatal(err)
	}

	// 新的 src
	srcDir2 := t.TempDir()
	src := filepath.Join(srcDir2, "cccc.exe")
	if err := os.WriteFile(src, []byte("NEW"), 0o755); err != nil {
		t.Fatal(err)
	}

	res, err := InstallLink(src)
	if err != nil {
		t.Fatalf("InstallLink: %v", err)
	}
	if res.Action != "linked" {
		t.Fatalf("Action=%q want=linked", res.Action)
	}
	got, _ := os.Readlink(dst)
	if !samePath(got, src) {
		t.Fatalf("Readlink=%q want=%q (stale link 应被替换)", got, src)
	}
}

func TestInstallLinkUpgradesCopyToSymlink(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("HOME", tmp)

	if err := os.MkdirAll(filepath.Join(tmp, ".local", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(tmp, ".local", "bin", "cccc.exe")
	// 模拟旧 install 留下的 copy 残留:是普通 file,不是 symlink
	if err := os.WriteFile(dst, []byte("OLD-COPY-RESIDUE"), 0o755); err != nil {
		t.Fatal(err)
	}

	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "cccc.exe")
	if err := os.WriteFile(src, []byte("NEW-SYMLINK-SOURCE"), 0o755); err != nil {
		t.Fatal(err)
	}

	res, err := InstallLink(src)
	if err != nil {
		t.Fatalf("InstallLink: %v", err)
	}
	if res.Action != "linked" {
		t.Fatalf("Action=%q want=linked", res.Action)
	}
	// dst 现在必须是 symlink 而不是普通 file
	li, err := os.Lstat(dst)
	if err != nil {
		t.Fatal(err)
	}
	if li.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("dst is not a symlink after upgrade: mode=%v", li.Mode())
	}
	got, _ := os.Readlink(dst)
	if !samePath(got, src) {
		t.Fatalf("Readlink=%q want=%q", got, src)
	}
}

func TestInstallLinkSelfInstall(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("HOME", tmp)

	// 预置 ~/.local/bin/cccc.exe,src 指向同一路径
	if err := os.MkdirAll(filepath.Join(tmp, ".local", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(tmp, ".local", "bin", "cccc.exe")
	if err := os.WriteFile(dst, []byte("ALREADY-HERE"), 0o755); err != nil {
		t.Fatal(err)
	}

	res, err := InstallLink(dst) // src == dst
	if err != nil {
		t.Fatalf("InstallLink(self): %v", err)
	}
	if res.Action != "self-install" {
		t.Fatalf("Action=%q want=self-install", res.Action)
	}
	// 现有 dst 不应被破坏(不应被转成 symlink 指向自己,也不应被删)
	got, _ := os.ReadFile(dst)
	if string(got) != "ALREADY-HERE" {
		t.Fatalf("dst content changed on self-install: %q", got)
	}
}

func TestInstallLinkEmptySrc(t *testing.T) {
	if _, err := InstallLink(""); err == nil {
		t.Fatal("expected error on empty src")
	} else if !strings.Contains(err.Error(), "empty") {
		t.Fatalf("err=%q want substring 'empty'", err)
	}
}

func TestInstallLinkMissingSrc(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("HOME", tmp)

	// Symlink 指向不存在的目标:Windows 上 os.Symlink 不要求 target 存在,
	// 但 InstallLink 应能成功(只要 dst 创建成功)。这里测的目标是
	// src 路径空字符串以外的情况。
	missing := filepath.Join(t.TempDir(), "nope.exe")
	res, err := InstallLink(missing)
	if err != nil {
		t.Fatalf("InstallLink on missing src should still create symlink: %v", err)
	}
	if res.Action != "linked" {
		t.Fatalf("Action=%q want=linked", res.Action)
	}
	// 验证 symlink 真的建了,指向 missing(后续重建时 src 出现就自动链上)
	dst := filepath.Join(tmp, ".local", "bin", "cccc.exe")
	gotTarget, _ := os.Readlink(dst)
	if !samePath(gotTarget, missing) {
		t.Fatalf("Readlink=%q want=%q", gotTarget, missing)
	}
}

// ----- InstallLocalBinDir -----

func TestInstallLocalBinDirUsesUserProfile(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("USERPROFILE", tmp)
	t.Setenv("HOME", tmp)

	got, err := InstallLocalBinDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(tmp, ".local", "bin")
	if got != want {
		t.Fatalf("got=%q want=%q", got, want)
	}
}

// ----- InstallAppendToUserPath (Windows 集成,条件跳过) -----

func TestInstallAppendToUserPathNonWindows(t *testing.T) {
	if !base.IsWindows() {
		_, err := InstallAppendToUserPath(`C:\dummy`)
		if err == nil {
			t.Fatal("expected error on non-Windows")
		}
		if !strings.Contains(err.Error(), "Windows-only") {
			t.Fatalf("err=%q want substring 'Windows-only'", err)
		}
	}
}
