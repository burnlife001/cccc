// run.go —— 错误处理统一出口:退出码包装(ExitCodeErr)+ 统一打印(RunOrExit)。
//
// 原在 cli.go(package main),随多包化移到 base —— exec / profiles / openrouter
// 都要返回退出码错误,统一放在无内部依赖的 base 包。
package base

import (
	"errors"
	"fmt"
	"os"
)

// ErrProfileNotFound —— profiles.json 里找不到该 profile 名时返回,
// cli 据此分支打印 "可用列表" 提示;RunOrExit 据此映射 exit 3。
// 原定义在 profiles.go,随 RunOrExit 的退出码判定一起移到 base(errors.Is
// 依赖同一错误值,全局仍只有这一个实例)。
var ErrProfileNotFound = errors.New("profile not found")

// RunOrExit 是错误处理统一出口:错误则打印并返回非零 code。
func RunOrExit(fn func() error) int {
	if err := fn(); err != nil {
		var ec *ExitCodeErr
		if errors.As(err, &ec) {
			if ec.Err != nil {
				fmt.Fprintln(os.Stderr, ec.Err)
			}
			return ec.Code
		}
		fmt.Fprintln(os.Stderr, err)
		if errors.Is(err, ErrProfileNotFound) {
			return 3
		}
		return 1
	}
	return 0
}

// ExitCodeErr 包装非零退出码;RunOrExit 据此透传而非打印。
// Err 可选 —— 非空时 RunOrExit 会把 Err 打到 stderr 再返回 Code(给
// 调用方看错误但保持退出码;最常见 status=2 的 usage 错)。
type ExitCodeErr struct {
	Code int
	Err  error
}

func (e *ExitCodeErr) Error() string {
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("exit %d", e.Code)
}

func (e *ExitCodeErr) Unwrap() error { return e.Err }
