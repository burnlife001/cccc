package base

// fs.go —— 文件系统原语。

import (
	"os"
	"time"
)

// RenameRetry —— os.Rename 的退避重试版。Windows 上 rename 要求目标没有被
// 无 FILE_SHARE_DELETE 的句柄打开;watch 轮询 / 杀软 / 索引器的瞬时持读会
// 造成 Access Denied,短退避重试吸收这类冲突。10 次 × 200ms 后仍失败返回错误。
func RenameRetry(tmp, dst string) error {
	var err error
	for i := 0; i < 10; i++ {
		if err = os.Rename(tmp, dst); err == nil {
			return nil
		}
		time.Sleep(200 * time.Millisecond)
	}
	return err
}
