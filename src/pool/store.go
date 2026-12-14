package pool

// store.go —— 任务状态存储:state.json 原子替换(临时文件 + Sync + Rename),
// 状态机迁移校验。同一任务同时只有一个 writer(持锁 supervisor)。

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"ccc/src/base"
	"ccc/src/paths"
)

// 状态集合。终态 = awaiting_review | blocked | failed。
const (
	StatePending        = "pending"
	StateClaimed        = "claimed"
	StateRunning        = "running"
	StateWaitingQuota   = "waiting_quota"
	StateAwaitingReview = "awaiting_review"
	StateBlocked        = "blocked"
	StateFailed         = "failed"
)

// IsTerminal —— 终态判定(子进程退出只到 awaiting_review,验收归主 agent)。
func IsTerminal(state string) bool {
	switch state {
	case StateAwaitingReview, StateBlocked, StateFailed:
		return true
	}
	return false
}

// transitions —— 合法迁移表。running→running 是重试(attempt 累加);
// 终态→claimed 是 `run` 开新一代(attempt/事件序号继续累加)。
var transitions = map[string]map[string]bool{
	StatePending:        {StateClaimed: true},
	StateClaimed:        {StateRunning: true, StateWaitingQuota: true, StateBlocked: true, StateFailed: true},
	StateRunning:        {StateRunning: true, StateWaitingQuota: true, StateAwaitingReview: true, StateBlocked: true, StateFailed: true},
	StateWaitingQuota:   {StateRunning: true, StateBlocked: true, StateFailed: true},
	StateAwaitingReview: {StateClaimed: true},
	StateBlocked:        {StateClaimed: true},
	StateFailed:         {StateClaimed: true},
}

// State —— state.json 的全部字段。
type State struct {
	TaskID          string    `json:"task_id"`
	TaskPath        string    `json:"task_path"`
	State           string    `json:"state"`
	Attempt         int       `json:"attempt"`
	Route           string    `json:"route,omitempty"`
	PID             uint32    `json:"pid,omitempty"`
	PIDStart        time.Time `json:"pid_start,omitempty"`
	HeartbeatAt     time.Time `json:"heartbeat_at,omitempty"`
	WaitUntil       time.Time `json:"wait_until,omitempty"`
	LastSeq         uint64    `json:"last_seq"`
	LastNotifiedSeq uint64    `json:"last_notified_seq"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// RunsRootFn —— runs 根目录(默认 <exeDir>/runs;测试覆盖到临时目录)。
var RunsRootFn = func() string {
	return filepath.Join(paths.ExeDir(), "runs")
}

// RunDir —— 一个任务的运行目录。
func RunDir(taskID string) string {
	return filepath.Join(RunsRootFn(), taskID)
}

// Store —— 一个任务的状态存储。互斥锁保护:心跳 goroutine 与主循环
// 可能并发 Update/Transition。
type Store struct {
	mu    sync.Mutex
	dir   string
	state State
}

// OpenStore 打开(或初始化)任务状态。已有 state.json 则加载;
// 没有则以 pending 初始化(不落盘,首次 Transition 才写)。
func OpenStore(dir, taskID, taskPath string) (*Store, error) {
	s := &Store{
		dir: dir,
		state: State{
			TaskID:   taskID,
			TaskPath: taskPath,
			State:    StatePending,
		},
	}
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return s, nil
		}
		return nil, fmt.Errorf("store: read state: %w", err)
	}
	var st State
	if err := json.Unmarshal(data, &st); err != nil {
		return nil, fmt.Errorf("store: parse %s: %w", filepath.Join(dir, "state.json"), err)
	}
	s.state = st
	return s, nil
}

// State 返回当前状态副本。
func (s *Store) State() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state
}

// Dir 返回运行目录。
func (s *Store) Dir() string { return s.dir }

// Transition 校验迁移合法性后更新状态并原子落盘。mutate 可同时改其它字段
// (Attempt/PID/Route 等);nil 表示只改状态。
func (s *Store) Transition(to string, mutate func(*State)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !transitions[s.state.State][to] {
		return fmt.Errorf("store: illegal transition %s → %s", s.state.State, to)
	}
	next := s.state
	next.State = to
	if mutate != nil {
		mutate(&next)
	}
	return s.commit(next)
}

// Update 同状态字段更新(心跳、LastSeq 等),不触发迁移校验。
func (s *Store) Update(mutate func(*State)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.state
	mutate(&next)
	return s.commit(next)
}

// commit 临时文件 + Sync + os.Rename 原子替换;写失败时旧 state.json 不受损。
func (s *Store) commit(next State) error {
	next.UpdatedAt = time.Now()
	data, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return fmt.Errorf("store: marshal: %w", err)
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return fmt.Errorf("store: mkdir %s: %w", s.dir, err)
	}
	tmp := filepath.Join(s.dir, "state.json.tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("store: create tmp: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("store: write tmp: %w", err)
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return fmt.Errorf("store: sync tmp: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("store: close tmp: %w", err)
	}
	// Windows 上 rename 要求目标没有被无 FILE_SHARE_DELETE 的句柄打开;
	// watch 轮询 / 杀软的瞬时持读会造成 Access Denied,退避重试吸收。
	if err := base.RenameRetry(tmp, filepath.Join(s.dir, "state.json")); err != nil {
		return fmt.Errorf("store: rename: %w", err)
	}
	s.state = next
	return nil
}
