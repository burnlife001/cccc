// Package pool —— 文件任务池:任务加载、状态存储(原子写)、事件存储
// (序号单调 + 落盘耐久)、supervisor 锁。所有状态在 <exeDir>/runs/<task-id>/ 下。
package pool

// task.go —— task.md 加载与任务 ID。

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"ccc/src/base"
)

// Task —— 一份任务书。Prompt 是 task.md 全文(去 BOM);WorkDir 默认文件所在目录。
type Task struct {
	ID      string
	Path    string // 规范化绝对路径
	Prompt  string
	WorkDir string
}

// LoadTask 读取 task.md。正文即完整任务书,不解析 front matter。
// 去掉 UTF-8 BOM;空文件(或仅 BOM)报错。
func LoadTask(path string) (Task, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return Task{}, fmt.Errorf("task: resolve %q: %w", path, err)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return Task{}, fmt.Errorf("task: read %s: %w", abs, err)
	}
	prompt := strings.TrimPrefix(string(data), "\ufeff")
	if strings.TrimSpace(prompt) == "" {
		return Task{}, fmt.Errorf("task: %s is empty", abs)
	}
	return Task{
		ID:      TaskID(abs),
		Path:    abs,
		Prompt:  prompt,
		WorkDir: filepath.Dir(abs),
	}, nil
}

// TaskID —— 规范化绝对路径(Windows 小写)的 SHA-256 前 12 位十六进制。
// 同一路径大小写变化得到同一 ID;不同目录的同名 task.md 得到不同 ID。
func TaskID(absPath string) string {
	norm := filepath.Clean(absPath)
	if base.IsWindows() {
		norm = strings.ToLower(norm)
	}
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:])[:12]
}
