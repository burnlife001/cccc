// cccc —— Go 单 exe 版 Claude CLI 切换器。
// 入口唯一:解析 os.Args → Dispatch → 处理错误退出。
package main

import (
	"fmt"
	"os"
)

// version 唯一来源。编译时经 -ldflags "-X main.version=..." 注入
// 语义化版本号,覆盖默认值;
// 包路径改动会使注入失效,故本变量必须留在 main 包。
var version = "1.0.1"

func main() {
	// panic 兜底:任何业务路径 panic 都打印堆栈并 exit 2,
	// 避免给用户一个静默的 crash。
	defer func() {
		if r := recover(); r != nil {
			fmt.Fprintf(os.Stderr, "cccc: internal panic: %v\n", r)
			os.Exit(2)
		}
	}()

	code := Dispatch(os.Args[1:])
	os.Exit(code)
}
