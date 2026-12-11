package pool

// lock_test.go —— supervisor 锁:存活持有者拒绝第二进程;死持有者可接管;
// 锁内容携带 PID + 进程启动时间(PID 复用判定的输入)。

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// stubAlive 替换存活判定与自身进程信息,t.Cleanup 还原。
func stubAlive(t *testing.T, alive bool, selfPid uint32, selfStart time.Time) {
	t.Helper()
	oldAlive := ProcessAliveFn
	ProcessAliveFn = func(pid uint32, startedAt time.Time) bool { return alive }
	t.Cleanup(func() { ProcessAliveFn = oldAlive })

	oldSelf := SelfProcessInfoFn
	SelfProcessInfoFn = func() (uint32, time.Time, error) { return selfPid, selfStart, nil }
	t.Cleanup(func() { SelfProcessInfoFn = oldSelf })
}

func TestLockRejectsSecondSupervisorWhenAlive(t *testing.T) {
	dir := t.TempDir()
	start := time.Now()
	stubAlive(t, true, 1000, start)

	l1, tookOver, err := AcquireLock(dir)
	if err != nil {
		t.Fatalf("first acquire: %v", err)
	}
	defer l1.Release()
	if tookOver {
		t.Fatal("first acquire must not report takeover")
	}

	// 持有者存活:第二个 supervisor 被拒
	_, _, err = AcquireLock(dir)
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("second acquire err = %v, want ErrLocked", err)
	}
}

func TestLockTakeoverWhenOwnerDead(t *testing.T) {
	dir := t.TempDir()
	start := time.Now()
	stubAlive(t, true, 1000, start)
	l1, _, err := AcquireLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	_ = l1 // 不 Release:模拟 supervisor 崩溃,锁文件残留

	// 持有者已死:接管
	stubAlive(t, false, 2000, start.Add(time.Second))
	l2, tookOver, err := AcquireLock(dir)
	if err != nil {
		t.Fatalf("takeover acquire: %v", err)
	}
	defer l2.Release()
	if !tookOver {
		t.Fatal("dead owner must report takeover (caller records interrupted event)")
	}
}

func TestLockContentCarriesPidAndStart(t *testing.T) {
	dir := t.TempDir()
	start := time.Now().Truncate(time.Second)
	stubAlive(t, true, 4242, start)

	l, _, err := AcquireLock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Release()

	// 第二个进程读到锁内容,用同样的 PID + 启动时间做存活判定
	oldAlive := ProcessAliveFn
	var gotPid uint32
	var gotStart time.Time
	ProcessAliveFn = func(pid uint32, startedAt time.Time) bool {
		gotPid, gotStart = pid, startedAt
		return true
	}
	t.Cleanup(func() { ProcessAliveFn = oldAlive })

	if _, _, err := AcquireLock(dir); !errors.Is(err, ErrLocked) {
		t.Fatalf("want ErrLocked, got %v", err)
	}
	if gotPid != 4242 {
		t.Fatalf("lock pid = %d, want 4242", gotPid)
	}
	if gotStart.Sub(start) > time.Second || start.Sub(gotStart) > time.Second {
		t.Fatalf("lock started_at = %v, want ~%v", gotStart, start)
	}
}

// TestLockCorruptContentRefusesTakeover —— 锁内容损坏(无法证明持有者已死)
// 不得接管:拒绝并报 ErrLocked,防止双 supervisor 并存(评审 I1)。
func TestLockCorruptContentRefusesTakeover(t *testing.T) {
	dir := t.TempDir()
	stubAlive(t, true, 1000, time.Now())
	if err := os.WriteFile(filepath.Join(dir, "supervisor.lock"), []byte("{garbage"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _, err := AcquireLock(dir)
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("corrupt lock must refuse takeover, got %v", err)
	}
}

// TestLockConcurrentCreateRace —— 另一进程在 create 与 write 之间读到空文件:
// 重读后看到合法内容并按存活判定拒绝,而不是误接管(评审 I1)。
func TestLockConcurrentCreateRace(t *testing.T) {
	dir := t.TempDir()
	start := time.Now()
	stubAlive(t, true, 1000, start)
	lockPath := filepath.Join(dir, "supervisor.lock")

	// 模拟进程 A:O_EXCL 创建了空文件,还没来得及写内容
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	// 150ms 后 A 写入合法内容(持有者是活人)
	go func() {
		time.Sleep(150 * time.Millisecond)
		fmt.Fprintf(f, `{"pid":1000,"started_at":%q}`, start.Format(time.RFC3339Nano))
		f.Close()
	}()

	_, tookOver, err := AcquireLock(dir)
	if err == nil && tookOver {
		t.Fatal("read-during-create race must not take over a live lock")
	}
	if !errors.Is(err, ErrLocked) {
		t.Fatalf("want ErrLocked after retry sees live owner, got %v", err)
	}
}
