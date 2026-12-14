package syswin

// process.go —— 进程存活判定与自身进程信息(supervisor 锁用)。
//
// 存活 = OpenProcess 成功 + GetExitCodeProcess == STILL_ACTIVE +
// GetProcessTimes 创建时间与记录值一致(±2s 容差,防 PID 复用)。

import (
	"errors"
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

const (
	processQueryLimitedInformation = 0x1000
	stillActive                    = 259
	// 启动时间比对容差:锁里记录的值与本进程创建时间来自同一来源
	// (GetProcessTimes),理论相等;容差只吸收 FILETIME 精度舍入。
	startTimeTolerance = 2 * time.Second
)

var (
	kernel32DLL            = syscall.NewLazyDLL("kernel32.dll")
	procOpenProcess        = kernel32DLL.NewProc("OpenProcess")
	procGetExitCodeProcess = kernel32DLL.NewProc("GetExitCodeProcess")
	procGetProcessTimes    = kernel32DLL.NewProc("GetProcessTimes")
	procCloseHandle        = kernel32DLL.NewProc("CloseHandle")
)

// ProcessAlive —— pid 指向的进程是否存活且就是 startedAt 时刻启动的那个
// (启动时间不符 = PID 已被复用,判死)。startedAt 为零值时只判存活。
func ProcessAlive(pid uint32, startedAt time.Time) bool {
	h, _, _ := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 {
		return false
	}
	defer procCloseHandle.Call(h)

	var code uint32
	r, _, _ := procGetExitCodeProcess.Call(h, uintptr(unsafe.Pointer(&code)))
	if r == 0 || code != stillActive {
		return false
	}
	if startedAt.IsZero() {
		return true
	}
	ct, err := processCreationTime(syscall.Handle(h))
	if err != nil {
		return false
	}
	d := ct.Sub(startedAt)
	if d < 0 {
		d = -d
	}
	return d <= startTimeTolerance
}

// SelfProcessInfo —— 当前进程的 PID 与启动时间(supervisor 写锁用)。
func SelfProcessInfo() (uint32, time.Time, error) {
	h, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("GetCurrentProcess: %w", err)
	}
	ct, err := processCreationTime(h)
	if err != nil {
		return 0, time.Time{}, err
	}
	return uint32(syscall.Getpid()), ct, nil
}

// ProcessStartTime —— 指定进程的启动时间(child PID 记录用)。
func ProcessStartTime(pid uint32) (time.Time, error) {
	h, _, err := procOpenProcess.Call(processQueryLimitedInformation, 0, uintptr(pid))
	if h == 0 {
		return time.Time{}, fmt.Errorf("OpenProcess %d: %w", pid, err)
	}
	defer procCloseHandle.Call(h)
	return processCreationTime(syscall.Handle(h))
}

// processCreationTime —— GetProcessTimes 的创建时间转 time.Time(UTC)。
func processCreationTime(h syscall.Handle) (time.Time, error) {
	var created, exited, kernel, user syscall.Filetime
	r, _, err := procGetProcessTimes.Call(
		uintptr(h),
		uintptr(unsafe.Pointer(&created)),
		uintptr(unsafe.Pointer(&exited)),
		uintptr(unsafe.Pointer(&kernel)),
		uintptr(unsafe.Pointer(&user)),
	)
	if r == 0 {
		if err != syscall.Errno(0) {
			return time.Time{}, fmt.Errorf("GetProcessTimes: %w", err)
		}
		return time.Time{}, errors.New("GetProcessTimes failed")
	}
	// FILETIME:1601-01-01 起的 100ns 计数
	const epochDiff100ns = 116444736000000000
	ns := (int64(created.HighDateTime)<<32 | int64(created.LowDateTime)) - epochDiff100ns
	return time.Unix(0, ns*100).UTC(), nil
}
