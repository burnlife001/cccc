// platform.go —— 平台判定原语。
//
// 原在 main 包的 exec.go(现 src/runner/exec.go)—— install / runner / syswin
// 都要用,放在 base 供全仓引用。
package base

import "os"

// IsWindows —— 通过路径分隔符判断(避免直接依赖 runtime.GOOS 文本)。
func IsWindows() bool {
	return os.PathSeparator == '\\' && os.PathListSeparator == ';'
}
