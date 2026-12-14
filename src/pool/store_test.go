package pool

// store_test.go —— 状态存储:迁移合法性、重复 claim 拒绝、原子写
// (中断的临时文件不破坏旧状态)。

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func openTestStore(t *testing.T, dir string) *Store {
	t.Helper()
	s, err := OpenStore(dir, "task-1", filepath.Join(dir, "task.md"))
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	return s
}

func TestStoreNewIsPending(t *testing.T) {
	s := openTestStore(t, t.TempDir())
	if s.State().State != StatePending {
		t.Fatalf("new store state = %q, want pending", s.State().State)
	}
}

func TestStoreClaimAndTransitions(t *testing.T) {
	s := openTestStore(t, t.TempDir())
	if err := s.Transition(StateClaimed, nil); err != nil {
		t.Fatalf("pending→claimed: %v", err)
	}
	if err := s.Transition(StateRunning, nil); err != nil {
		t.Fatalf("claimed→running: %v", err)
	}
	if err := s.Transition(StateAwaitingReview, nil); err != nil {
		t.Fatalf("running→awaiting_review: %v", err)
	}
	if !IsTerminal(s.State().State) {
		t.Fatal("awaiting_review must be terminal")
	}
	// 终态开新一代:terminal → claimed 允许
	if err := s.Transition(StateClaimed, nil); err != nil {
		t.Fatalf("terminal→claimed (new generation): %v", err)
	}
}

func TestStoreRejectsDoubleClaim(t *testing.T) {
	s := openTestStore(t, t.TempDir())
	if err := s.Transition(StateClaimed, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.Transition(StateClaimed, nil); err == nil {
		t.Fatal("double claim must be rejected")
	}
}

func TestStoreRejectsIllegalTransition(t *testing.T) {
	s := openTestStore(t, t.TempDir())
	if err := s.Transition(StateRunning, nil); err == nil {
		t.Fatal("pending→running must be rejected")
	}
	if err := s.Transition(StateAwaitingReview, nil); err == nil {
		t.Fatal("pending→awaiting_review must be rejected")
	}
	// 被拒绝后状态不变
	if s.State().State != StatePending {
		t.Fatalf("state changed by rejected transition: %q", s.State().State)
	}
}

func TestStoreAtomicWriteSurvivesInterruptedWrite(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir)
	if err := s.Transition(StateClaimed, nil); err != nil {
		t.Fatal(err)
	}

	// 模拟写入中断:目标目录里留下未完成的临时文件,state.json 必须完好
	tmp := filepath.Join(dir, "state.json.tmp")
	if err := os.WriteFile(tmp, []byte(`{"state":"running","broken`), 0o644); err != nil {
		t.Fatal(err)
	}

	// 重开:旧状态仍可读
	s2 := openTestStore(t, dir)
	if s2.State().State != StateClaimed {
		t.Fatalf("reloaded state = %q, want claimed", s2.State().State)
	}

	// 后续正常迁移不受残留临时文件影响
	if err := s2.Transition(StateRunning, nil); err != nil {
		t.Fatalf("transition after stray tmp: %v", err)
	}
	s3 := openTestStore(t, dir)
	if s3.State().State != StateRunning {
		t.Fatalf("reloaded state = %q, want running", s3.State().State)
	}
}

func TestStoreUpdateSameState(t *testing.T) {
	s := openTestStore(t, t.TempDir())
	if err := s.Transition(StateClaimed, nil); err != nil {
		t.Fatal(err)
	}
	// 同状态字段更新(心跳/PID)不触发迁移校验
	if err := s.Update(func(st *State) {
		st.PID = 4321
		st.HeartbeatAt = st.UpdatedAt
	}); err != nil {
		t.Fatalf("same-state update: %v", err)
	}
	s2 := openTestStore(t, filepath.Join(t.TempDir())) // 新目录,互不影响
	_ = s2
	if s.State().PID != 4321 {
		t.Fatalf("PID not persisted: %d", s.State().PID)
	}
}

func TestStorePersistsAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir)
	if err := s.Transition(StateClaimed, func(st *State) { st.Attempt = 1 }); err != nil {
		t.Fatal(err)
	}
	s2 := openTestStore(t, dir)
	st := s2.State()
	if st.State != StateClaimed || st.Attempt != 1 || st.TaskID != "task-1" {
		t.Fatalf("reloaded = %+v", st)
	}
}

// TestStoreCommitRetriesRename —— state.json 被短暂持读(如 watch 轮询)时,
// 原子 rename 退避重试,不把瞬时冲突上升为致命错误(评审 I2)。
func TestStoreCommitRetriesRename(t *testing.T) {
	dir := t.TempDir()
	s := openTestStore(t, dir)
	if err := s.Transition(StateClaimed, nil); err != nil {
		t.Fatal(err)
	}

	// 读者持有 state.json 300ms(watch --follow-output 的轮询形态)
	statePath := filepath.Join(dir, "state.json")
	f, err := os.Open(statePath)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(300 * time.Millisecond)
		f.Close()
	}()

	if err := s.Transition(StateRunning, nil); err != nil {
		t.Fatalf("commit must retry rename past transient reader: %v", err)
	}
	if s.State().State != StateRunning {
		t.Fatalf("state = %q", s.State().State)
	}
}
