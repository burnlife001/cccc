package pool

// task_test.go —— 任务加载:中文正文、BOM、空文件、任务 ID 稳定性。

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeTask(t *testing.T, dir, name, content string) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadTaskChinese(t *testing.T) {
	dir := t.TempDir()
	p := writeTask(t, dir, "task.md", "# 任务\n写 hello.txt,内容为 你好\n")
	task, err := LoadTask(p)
	if err != nil {
		t.Fatalf("LoadTask: %v", err)
	}
	if !strings.Contains(task.Prompt, "你好") {
		t.Fatalf("prompt lost Chinese: %q", task.Prompt)
	}
	if task.WorkDir != dir {
		t.Fatalf("WorkDir = %q, want %q", task.WorkDir, dir)
	}
	if task.ID == "" || len(task.ID) != 12 {
		t.Fatalf("ID = %q, want 12 hex chars", task.ID)
	}
}

func TestLoadTaskStripsBOM(t *testing.T) {
	dir := t.TempDir()
	p := writeTask(t, dir, "task.md", "\ufeff# 任务\n正文\n")
	task, err := LoadTask(p)
	if err != nil {
		t.Fatalf("LoadTask: %v", err)
	}
	if strings.HasPrefix(task.Prompt, "\ufeff") {
		t.Fatalf("BOM not stripped: %q", task.Prompt[:8])
	}
}

func TestLoadTaskEmptyFile(t *testing.T) {
	dir := t.TempDir()
	p := writeTask(t, dir, "task.md", "")
	if _, err := LoadTask(p); err == nil {
		t.Fatal("expected error for empty task file")
	}
	// 仅 BOM 也视为空
	p2 := writeTask(t, dir, "task2.md", "\ufeff")
	if _, err := LoadTask(p2); err == nil {
		t.Fatal("expected error for BOM-only task file")
	}
}

func TestTaskIDStable(t *testing.T) {
	dirA := t.TempDir()
	dirB := t.TempDir()
	pa := writeTask(t, dirA, "task.md", "任务A\n")
	pb := writeTask(t, dirB, "task.md", "任务B\n")

	ta, err := LoadTask(pa)
	if err != nil {
		t.Fatal(err)
	}
	tb, err := LoadTask(pb)
	if err != nil {
		t.Fatal(err)
	}
	if ta.ID == tb.ID {
		t.Fatalf("different dirs with same basename must differ: %s", ta.ID)
	}

	// 同一路径重载 → 同一 ID
	ta2, err := LoadTask(pa)
	if err != nil {
		t.Fatal(err)
	}
	if ta2.ID != ta.ID {
		t.Fatalf("same path must give same ID: %s vs %s", ta.ID, ta2.ID)
	}

	// 同一路径大小写变化(Windows 文件系统不敏感)→ 同一 ID
	variant := filepath.Join(strings.ToUpper(filepath.Dir(pa)), "TASK.MD")
	if _, err := os.Stat(variant); err == nil {
		tv, err := LoadTask(variant)
		if err != nil {
			t.Fatal(err)
		}
		if tv.ID != ta.ID {
			t.Fatalf("case variant must give same ID: %s vs %s", tv.ID, ta.ID)
		}
	}
}
