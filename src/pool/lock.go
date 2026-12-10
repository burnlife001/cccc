package pool

// lock.go —— supervisor 锁:runs/<task-id>/supervisor.lock,O_CREATE|O_EXCL
// 创建,内容 PID + 进程启动时间。持有者存活 → ErrLocked;已死 → 接管
// (调用方记 interrupted 事件)。启动时间用于 PID 复用防护。

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"ccc/src/syswin"
)

// ErrLocked —— 锁被存活进程持有;调用方映射退出码 6(recovery_needed)。
var ErrLocked = errors.New("supervisor lock held by live process")

// 测试注入点:存活判定与自身进程信息。
var (
	ProcessAliveFn    = syswin.ProcessAlive
	SelfProcessInfoFn = syswin.SelfProcessInfo
)

// lockContent —— supervisor.lock 的内容。
type lockContent struct {
	PID       uint32    `json:"pid"`
	StartedAt time.Time `json:"started_at"`
}

// Lock —— 持有的 supervisor 锁。
type Lock struct {
	path string
}

// AcquireLock 创建锁。返回 tookOver=true 表示原持有者已死、本次为接管
// (调用方应记 interrupted 事件后继续)。
func AcquireLock(dir string) (l *Lock, tookOver bool, err error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, false, fmt.Errorf("lock: mkdir %s: %w", dir, err)
	}
	path := filepath.Join(dir, "supervisor.lock")

	pid, start, err := SelfProcessInfoFn()
	if err != nil {
		return nil, false, fmt.Errorf("lock: self process info: %w", err)
	}
	content, err := json.Marshal(lockContent{PID: pid, StartedAt: start})
	if err != nil {
		return nil, false, fmt.Errorf("lock: marshal: %w", err)
	}

	for attempt := 0; attempt < 2; attempt++ {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			if _, werr := f.Write(content); werr != nil {
				f.Close()
				os.Remove(path)
				return nil, false, fmt.Errorf("lock: write: %w", werr)
			}
			if cerr := f.Close(); cerr != nil {
				os.Remove(path)
				return nil, false, fmt.Errorf("lock: close: %w", cerr)
			}
			return &Lock{path: path}, attempt > 0, nil
		}
		if !errors.Is(err, os.ErrExist) {
			return nil, false, fmt.Errorf("lock: create %s: %w", path, err)
		}

		// 锁已存在:读持有者,存活判定。
		// 读不出合法内容时分两种:另一进程正在 create 与 write 之间
		// (重读即可看到内容),或真的损坏。重试后仍损坏 → 无法证明持有者
		// 已死,按 ErrLocked 拒绝(双 supervisor 比人工清锁更糟)。
		var lc lockContent
		valid := false
		for retry := 0; retry < 5; retry++ {
			data, rerr := os.ReadFile(path)
			if rerr != nil {
				return nil, false, fmt.Errorf("lock: read existing %s: %w", path, rerr)
			}
			if jerr := json.Unmarshal(data, &lc); jerr == nil && lc.PID != 0 {
				valid = true
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		if !valid {
			return nil, false, fmt.Errorf("%w (lock file corrupt; delete %s manually if no supervisor is running)",
				ErrLocked, path)
		}
		if ProcessAliveFn(lc.PID, lc.StartedAt) {
			return nil, false, ErrLocked
		}
		// 持有者已死(或锁损坏):删除后重试创建
		if rerr := os.Remove(path); rerr != nil && !errors.Is(rerr, os.ErrNotExist) {
			return nil, false, fmt.Errorf("lock: remove stale %s: %w", path, rerr)
		}
	}
	return nil, false, fmt.Errorf("lock: acquire %s: contention after takeover retry", path)
}

// Release 释放锁(删除锁文件)。幂等。
func (l *Lock) Release() error {
	if l == nil || l.path == "" {
		return nil
	}
	err := os.Remove(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
