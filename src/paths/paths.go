package paths

// paths.go —— exe 自身路径。
//
// profile 数据源固定在 <exeDir>/profiles.json(src/profiles 负责解析)。
// 机器相关的路径(如 CCC_PROFILES_PATH / CCC_CLAUDE)只从进程环境读取,
// 不再有 .env 文件装载机制。
//
// 版本号变量已移回 main 包(src/main.go):build.ps1 经
// -ldflags "-X main.version=..." 注入,包路径变了注入就失效。

import (
	"os"
	"path/filepath"
)

// ExeRealPath 返回 cccc.exe 的真实路径(逐跳 Readlink 解析符号链接)。
// 经 ~/.local/bin/cccc.exe 链接启动时,os.Executable 返回链接路径,
// 必须解析到 dst/cccc.exe 等真实目标(否则 install 会把 dst/cccc.exe
// 拷贝回链接所在的 .local/bin/,等于没装)。
// 不能用 filepath.EvalSymlinks:本机 C:\Users\yg 本身是指向 E:\yg 的链接,
// Go 的组件遍历在该形态下报 "The system cannot find the path specified"。
// 上限 8 跳防循环链接。读不到则返回 os.Executable 原值。
func ExeRealPath() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	for i := 0; i < 8; i++ {
		target, err := os.Readlink(exe)
		if err != nil {
			break // 非 reparse point = 已是真实文件
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(exe), target)
		}
		exe = target
	}
	return exe
}

// ExeDir 返回 cccc.exe 所在目录;所有相对路径锚定在这里。
// 经符号链接(如 ~/.local/bin/cccc.exe)启动时 os.Executable 返回链接路径,
// 必须逐跳 Readlink 解析到真实目标,否则相对路径会找到链接所在目录去。
// 实现委托给 ExeRealPath()(同一解析逻辑,Dir 取其父目录)。
func ExeDir() string {
	real := ExeRealPath()
	if real == "" {
		return "."
	}
	return filepath.Dir(real)
}
