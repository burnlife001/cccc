package scheduler

// quota.go —— 运行时额度覆盖:runs/quota-state.json 按账户记录
// {remaining, reset_at, reason},原子替换;永不修改 scheduler.json。
//
// 失效规则:entry 带 reset_at 且 now >= reset_at → 自动失效(账户恢复);
// auth 无 reset_at → 持续排除直到人工清覆盖文件。

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"ccc/src/base"
)

// QuotaEntry —— 一个账户的运行时额度记录。
type QuotaEntry struct {
	Remaining *int      `json:"remaining,omitempty"` // nil = 未知
	ResetAt   time.Time `json:"reset_at,omitempty"`
	Reason    string    `json:"reason,omitempty"` // quota / auth
}

// QuotaOverlay —— quota-state.json 的读写句柄。
type QuotaOverlay struct {
	path    string
	entries map[string]QuotaEntry
}

// LoadQuotaOverlay 加载覆盖文件;不存在 → 空覆盖(首次 Set 时落盘)。
func LoadQuotaOverlay(path string) (*QuotaOverlay, error) {
	o := &QuotaOverlay{path: path, entries: map[string]QuotaEntry{}}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return o, nil
		}
		return nil, fmt.Errorf("quota overlay: read %s: %w", path, err)
	}
	if err := json.Unmarshal(data, &o.entries); err != nil {
		return nil, fmt.Errorf("quota overlay: parse %s: %w", path, err)
	}
	return o, nil
}

// Get 返回账户的有效覆盖;无记录或 reset_at 已过期 → ok=false(自动失效)。
func (o *QuotaOverlay) Get(account string, now time.Time) (QuotaEntry, bool) {
	e, ok := o.entries[account]
	if !ok {
		return QuotaEntry{}, false
	}
	if !e.ResetAt.IsZero() && !now.Before(e.ResetAt) {
		return QuotaEntry{}, false // 已过期,自动失效
	}
	return e, true
}

// Banned —— 账户当前是否被封(有效覆盖存在即封;到期自动解封)。
func (o *QuotaOverlay) Banned(account string, now time.Time) bool {
	_, ok := o.Get(account, now)
	return ok
}

// Set 写入并原子替换(临时文件 + Sync + Rename)。
func (o *QuotaOverlay) Set(account string, e QuotaEntry) error {
	o.entries[account] = e
	data, err := json.MarshalIndent(o.entries, "", "  ")
	if err != nil {
		return fmt.Errorf("quota overlay: marshal: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(o.path), 0o755); err != nil {
		return fmt.Errorf("quota overlay: mkdir: %w", err)
	}
	tmp := o.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("quota overlay: create tmp: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("quota overlay: write tmp: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("quota overlay: sync tmp: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("quota overlay: close tmp: %w", err)
	}
	// 与 store 同理:瞬时持读导致的 rename 冲突退避重试
	if err := base.RenameRetry(tmp, o.path); err != nil {
		return fmt.Errorf("quota overlay: rename: %w", err)
	}
	return nil
}
