package scheduler

// clock.go —— 时间抽象:调度器不直接调用 time.Now/time.Sleep,
// 测试用 FakeClock 驱动退避与刷新等待。

import (
	"sync"
	"time"
)

// Clock —— 调度器时间源。
type Clock interface {
	Now() time.Time
	Sleep(d time.Duration)
}

// RealClock —— 生产实现。
type RealClock struct{}

func (RealClock) Now() time.Time        { return time.Now() }
func (RealClock) Sleep(d time.Duration) { time.Sleep(d) }

// FakeClock —— 测试实现:Sleep 只推进虚拟时间并记录,不真睡。
type FakeClock struct {
	mu     sync.Mutex
	now    time.Time
	sleeps []time.Duration
}

func NewFakeClock(start time.Time) *FakeClock {
	return &FakeClock{now: start}
}

func (f *FakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *FakeClock) Sleep(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sleeps = append(f.sleeps, d)
	f.now = f.now.Add(d)
}

// Advance —— 直接推进虚拟时间(resume --wait 到点场景)。
func (f *FakeClock) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

// Sleeps —— 记录的全部 Sleep 时长(退避断言用)。
func (f *FakeClock) Sleeps() []time.Duration {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]time.Duration(nil), f.sleeps...)
}
