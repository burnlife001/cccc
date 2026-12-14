// cccc —— `cccc install` 子命令。
//
// 职责:
//   1. 把当前 cccc.exe 链接到 %USERPROFILE%\.local\bin\cccc.exe(符号链接,
//      后续重建 dst\cccc.exe 自动生效)
//   2. 把 %USERPROFILE%\.local\bin 追加到 HKCU\Environment\Path
//      (已存在则 no-op;大小写不敏感、忽略尾随分隔符)
//
// 平台:仅 Windows。非 Windows 直接返回 error,由 cli 报错退出。
// 依赖:仅 syscall + stdlib,无第三方包。
//
// 设计权衡:
//   - 符号链接而非拷贝:dst 重新 build 后 ~/.local/bin\cccc.exe 自动跟着
//     指向新版本,无需重跑 install;单一真源。代价是 Windows 上需要
//     启用开发者模式或具备 SeCreateSymbolicLinkPrivilege —— 本机 C:\Users\yg
//     本身就是符号链接,用户已有此环境。
//   - 升级兼容:dst 既存的是普通文件(如先前 install 的 copy 残留)→ 删除
//     后建 symlink,不要让 `os.Symlink` 在已存在的 file 上报 "file exists"。
//   - 仅写 HKCU(用户级)而非 HKLM(系统级):不需要管理员;System PATH 留给运维处理。
//   - 不广播 WM_SETTINGCHANGE:实现复杂度不值得,且与 pip/npm/rustup 等
//     工具的惯例一致 —— 写完告诉用户打开新终端。

package syswin

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"ccc/src/base"
)

// ---------- 路径计算 ----------

// InstallLocalBinDir 返回 Windows 规范的 ~/.local/bin 路径。
// 基于 os.UserHomeDir()(Windows 上读 USERPROFILE,不受 C:\Users\yg→E:\yg 链接影响)。
func InstallLocalBinDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("install: cannot resolve home dir: %w", err)
	}
	return filepath.Join(home, ".local", "bin"), nil
}

// ---------- 在 ~/.local/bin/cccc.exe 处建符号链接 ----------

// installLinkResult 描述 InstallLink 的执行结果,供 CmdInstall 打日志。
type installLinkResult struct {
	DstPath string // ~/.local/bin/cccc.exe 的最终路径
	Target  string // symlink 指向的 srcExe(unchanged/linked 时供日志显示)
	Action  string // "linked" / "unchanged" / "self-install"
}

// InstallLink 在 %USERPROFILE%\.local\bin\cccc.exe 处建符号链接指向 srcExe。
//
// 行为:
//   - 目录不存在 → MkdirAll 0o755
//   - src == dst → self-install(理论不会发生因为 src 是 exeRealPath,但保险)
//   - dst 不存在 → 建 symlink,Action="linked"
//   - dst 是 symlink 且 target == srcExe → unchanged(无需重链)
//   - dst 是 symlink 但 target 指向别处 → 删旧 link + 建新的,Action="linked"
//   - dst 是普通文件(如先前 copy 残留)→ 删 + 建 symlink,Action="linked"
//
// 错误路径:os.Symlink 失败(如 Windows 缺开发者模式/SeCreateSymbolicLinkPrivilege)
// → 报 "install: symlink ... : ..." 并附 hint。
func InstallLink(srcExe string) (installLinkResult, error) {
	var res installLinkResult
	res.Target = srcExe
	if srcExe == "" {
		return res, errors.New("install: source exe path is empty")
	}
	binDir, err := InstallLocalBinDir()
	if err != nil {
		return res, err
	}
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		return res, fmt.Errorf("install: mkdir %s: %w", binDir, err)
	}
	dst := filepath.Join(binDir, "cccc.exe")
	res.DstPath = dst

	// Self-install:src 即是 dst(例如从 ~/.local/bin/cccc.exe 启动后 install)
	if samePath(srcExe, dst) {
		res.Action = "self-install"
		return res, nil
	}

	// 检查既有 dst,决定是否要删旧建新
	if info, err := os.Lstat(dst); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			// 已是 symlink;读 target 比较
			if target, rerr := os.Readlink(dst); rerr == nil && samePath(target, srcExe) {
				res.Action = "unchanged"
				return res, nil
			}
			// target 不同 → 删旧
			if rerr := os.Remove(dst); rerr != nil {
				return res, fmt.Errorf("install: remove stale symlink %s: %w", dst, rerr)
			}
		} else {
			// 普通文件(可能残留 copy 副本)→ 直接删除。
			if rerr := os.Remove(dst); rerr != nil {
				return res, fmt.Errorf("install: remove existing file %s: %w", dst, rerr)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return res, fmt.Errorf("install: stat %s: %w", dst, err)
	}

	if err := os.Symlink(srcExe, dst); err != nil {
		return res, fmt.Errorf(
			"install: symlink %s -> %s: %w "+
				"(Windows 创建符号链接需要开启 Developer Mode 或具备 SeCreateSymbolicLinkPrivilege)",
			dst, srcExe, err)
	}
	res.Action = "linked"
	return res, nil
}

// samePath 在 Windows 上比较两个路径是否指向同一文件。
// Windows 不区分大小写,且路径分隔符统一为 \;直接用 filepath.Clean + EqualFold。
func samePath(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// ---------- PATH 编辑(HKCU\Environment\Path)----------

// installPathResult 描述 InstallAppendToUserPath 的结果。
type installPathResult struct {
	Added   bool   // true=本次追加;false=原本就在
	Current string // 写回后(或读到的)的 PATH 值
}

// InstallAppendToUserPath 把 dir 追加到 HKCU\Environment\Path。
//
// 幂等:已存在(大小写不敏感,忽略尾随分隔符) → no-op,Added=false。
// 仅支持 REG_SZ / REG_EXPAND_SZ;其他类型报错。
// 非 Windows 直接返回 error。
func InstallAppendToUserPath(dir string) (installPathResult, error) {
	var res installPathResult
	if !base.IsWindows() {
		return res, errors.New("install: PATH editing is Windows-only in this build")
	}
	if dir == "" {
		return res, errors.New("install: empty dir")
	}

	handle, err := regOpenKey(syscall.HKEY_CURRENT_USER, `Environment`, keyReadWrite)
	if err != nil {
		return res, fmt.Errorf("install: open HKCU\\Environment: %w", err)
	}
	defer regCloseKey(handle)

	typ, current, err := regQueryStringValue(handle, "Path")
	if err != nil {
		// Path 不存在(HKCU 初次安装时常见)→ 当成空值追加
		if !errors.Is(err, errRegNotFound) {
			return res, fmt.Errorf("install: query Path: %w", err)
		}
		typ = syscall.REG_SZ
		current = ""
	}
	if typ != syscall.REG_SZ && typ != syscall.REG_EXPAND_SZ {
		return res, fmt.Errorf("install: HKCU Path has unexpected registry type %d", typ)
	}

	res.Current = current
	if pathContains(current, dir) {
		res.Added = false
		return res, nil
	}

	var next string
	if current == "" {
		next = dir
	} else {
		next = current + string(os.PathListSeparator) + dir
	}
	if err := regSetStringValue(handle, "Path", next, typ); err != nil {
		return res, fmt.Errorf("install: set Path: %w", err)
	}
	res.Current = next
	res.Added = true
	return res, nil
}

// pathContains 检查 dir 是否出现在 PATH 字符串中。
// 大小写不敏感(Windows PATH 查找行为),忽略尾随 / 与 \。
//
// PATH 空字符串视为不含任何条目。
func pathContains(pathEnv, dir string) bool {
	if pathEnv == "" || dir == "" {
		return false
	}
	needle := strings.TrimRight(dir, `\/`)
	for _, p := range strings.Split(pathEnv, string(os.PathListSeparator)) {
		if strings.EqualFold(strings.TrimRight(p, `\/`), needle) {
			return true
		}
	}
	return false
}

// ---------- Windows 注册表 syscall 封装 ----------
//
// 仅供 InstallAppendToUserPath 使用;避免在 source.go 拉一堆 syscall。
// 全部失败返回 error;调用方负责错误前缀("install: ...")。

const (
	// 注册表访问掩码(标准值)。
	keyRead      = 0x20019
	keyWrite     = 0x20006
	keyReadWrite = keyRead | keyWrite
)

var (
	modAdvapi32          = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW    = modAdvapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueExW = modAdvapi32.NewProc("RegQueryValueExW")
	procRegSetValueExW   = modAdvapi32.NewProc("RegSetValueExW")
	procRegCloseKey      = modAdvapi32.NewProc("RegCloseKey")
)

// errRegNotFound 表示注册表值不存在(ERROR_FILE_NOT_FOUND)。
// InstallAppendToUserPath 据此把空值当成"创建"。
var errRegNotFound = errors.New("registry value not found")

func regOpenKey(root syscall.Handle, subkey string, access uint32) (syscall.Handle, error) {
	sub, err := syscall.UTF16PtrFromString(subkey)
	if err != nil {
		return 0, err
	}
	var h syscall.Handle
	// RegOpenKeyExW(hKey, lpSubKey, ulOptions, samDesired, phkResult)
	// 5 个入参;Syscall6 第 6 槽位填 0 作 padding(函数不会读)。
	r0, _, _ := syscall.Syscall6(procRegOpenKeyExW.Addr(), 5,
		uintptr(root),                // hKey
		uintptr(unsafe.Pointer(sub)), // lpSubKey
		0,                            // ulOptions
		uintptr(access),              // samDesired
		uintptr(unsafe.Pointer(&h)),  // phkResult
		0,                            // padding (not read)
	)
	if r0 != 0 {
		// 用 r0(Win32 返回码)而非 e0(GetLastError)——后者在中文等
		// 非英文系统上可能是残留值,导致错误文本与实际不符。
		return 0, fmt.Errorf("RegOpenKeyExW(%q): %w", subkey, syscall.Errno(r0))
	}
	return h, nil
}

func regCloseKey(h syscall.Handle) error {
	if h == 0 {
		return nil
	}
	r, _, e := syscall.Syscall(procRegCloseKey.Addr(), 1, uintptr(h), 0, 0)
	if r != 0 {
		return fmt.Errorf("RegCloseKey: %w", e)
	}
	return nil
}

// regQueryStringValue 读 REG_SZ / REG_EXPAND_SZ 值。
// 值不存在(空字符串或 ERROR_FILE_NOT_FOUND)→ 返回 errRegNotFound。
func regQueryStringValue(h syscall.Handle, name string) (uint32, string, error) {
	n, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return 0, "", err
	}

	// 第一次:拿类型 + 字节数。
	var typ uint32
	var szBytes uint32
	r0, _, e0 := syscall.Syscall6(procRegQueryValueExW.Addr(), 6,
		uintptr(h),
		uintptr(unsafe.Pointer(n)),
		0,
		uintptr(unsafe.Pointer(&typ)),
		0,
		uintptr(unsafe.Pointer(&szBytes)),
	)
	if r0 != 0 {
		if e0 == syscall.ERROR_FILE_NOT_FOUND {
			return 0, "", errRegNotFound
		}
		return 0, "", fmt.Errorf("RegQueryValueExW (size): %w", e0)
	}
	if typ != syscall.REG_SZ && typ != syscall.REG_EXPAND_SZ {
		return typ, "", fmt.Errorf("unsupported registry type %d (need REG_SZ or REG_EXPAND_SZ)", typ)
	}
	if szBytes < 2 {
		// 仅 \u0000 终止符或真的空串
		return typ, "", nil
	}

	// 第二次:读数据。sz 含末尾 \u0000,字节数 = 字符数 × 2。
	buf := make([]uint16, szBytes/2)
	r0, _, e0 = syscall.Syscall6(procRegQueryValueExW.Addr(), 6,
		uintptr(h),
		uintptr(unsafe.Pointer(n)),
		0,
		uintptr(unsafe.Pointer(&typ)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&szBytes)),
	)
	if r0 != 0 {
		return 0, "", fmt.Errorf("RegQueryValueExW (data): %w", e0)
	}
	return typ, syscall.UTF16ToString(buf), nil
}

// regSetStringValue 写 REG_SZ / REG_EXPAND_SZ 值。
// 入参 value 必须 UTF-8(API 内部转 UTF-16)。
func regSetStringValue(h syscall.Handle, name, value string, typ uint32) error {
	if typ != syscall.REG_SZ && typ != syscall.REG_EXPAND_SZ {
		return fmt.Errorf("setStringValue: unsupported type %d", typ)
	}
	n, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	utf16, err := syscall.UTF16FromString(value)
	if err != nil {
		return err
	}
	// REG_SZ/REG_EXPAND_SZ 的数据包含末尾 \u0000;UTF16FromString 已带。
	szBytes := uint32(len(utf16) * 2)
	r, _, e := syscall.Syscall6(procRegSetValueExW.Addr(), 6,
		uintptr(h),
		uintptr(unsafe.Pointer(n)),
		0,
		uintptr(typ),
		uintptr(unsafe.Pointer(&utf16[0])),
		uintptr(szBytes),
	)
	if r != 0 {
		return fmt.Errorf("RegSetValueExW: %w", e)
	}
	return nil
}
