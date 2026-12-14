package syswin

// process_test.go —— 存活判定:自身进程活;PID 复用(启动时间不符)判死;
// 不存在的 PID 判死。

import (
	"testing"
	"time"
)

func TestProcessAliveSelf(t *testing.T) {
	pid, start, err := SelfProcessInfo()
	if err != nil {
		t.Fatalf("SelfProcessInfo: %v", err)
	}
	if pid == 0 {
		t.Fatal("pid 0")
	}
	if start.IsZero() {
		t.Fatal("start time zero")
	}
	if !ProcessAlive(pid, start) {
		t.Fatal("own process must be alive")
	}
}

func TestProcessAlivePidReuse(t *testing.T) {
	pid, start, err := SelfProcessInfo()
	if err != nil {
		t.Fatal(err)
	}
	// 同一 PID 但启动时间差 1 小时 → 视为 PID 复用,判死
	if ProcessAlive(pid, start.Add(-time.Hour)) {
		t.Fatal("start time mismatch must be judged dead (PID reuse guard)")
	}
}

func TestProcessAliveNoSuchPid(t *testing.T) {
	// 接近 uint32 上限的 PID 几乎不可能存在
	if ProcessAlive(0xFFFFFFF0, time.Now()) {
		t.Fatal("nonexistent pid must be dead")
	}
}
