//go:build linux

package plugins

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// Linux Landlock LSM syscall numbers (identical across amd64/arm64/riscv64/etc. via asm-generic).
const (
	sysLandlockCreateRuleset = 444
	sysLandlockAddRule       = 445
	sysLandlockRestrictSelf  = 446

	landlockCreateRulesetVersion = 1 << 0
	landlockRulePathBeneath      = 1

	// Linux O_PATH constant (asm-generic/fcntl.h).
	linuxOPath = 0x200000

	landlockAccessFSExecute    uint64 = 1 << 0
	landlockAccessFSWriteFile  uint64 = 1 << 1
	landlockAccessFSReadFile   uint64 = 1 << 2
	landlockAccessFSReadDir    uint64 = 1 << 3
	landlockAccessFSRemoveDir  uint64 = 1 << 4
	landlockAccessFSRemoveFile uint64 = 1 << 5
	landlockAccessFSMakeChar   uint64 = 1 << 6
	landlockAccessFSMakeDir    uint64 = 1 << 7
	landlockAccessFSMakeReg    uint64 = 1 << 8
	landlockAccessFSMakeSock   uint64 = 1 << 9
	landlockAccessFSMakeFifo   uint64 = 1 << 10
	landlockAccessFSMakeBlock  uint64 = 1 << 11
	landlockAccessFSMakeSym    uint64 = 1 << 12
	landlockAccessFSRefer      uint64 = 1 << 13
	landlockAccessFSTruncate   uint64 = 1 << 14

	landlockAccessFSReadOnly = landlockAccessFSExecute |
		landlockAccessFSReadFile |
		landlockAccessFSReadDir

	landlockAccessFSReadWriteV1 = landlockAccessFSReadOnly |
		landlockAccessFSWriteFile |
		landlockAccessFSRemoveDir |
		landlockAccessFSRemoveFile |
		landlockAccessFSMakeDir |
		landlockAccessFSMakeReg |
		landlockAccessFSMakeSym

	landlockAccessFSAllV1 = landlockAccessFSReadWriteV1 |
		landlockAccessFSMakeChar |
		landlockAccessFSMakeSock |
		landlockAccessFSMakeFifo |
		landlockAccessFSMakeBlock
)

type landlockRulesetAttr struct {
	HandledAccessFS uint64
}

type landlockPathBeneathAttr struct {
	AllowedAccess uint64
	ParentFD      int32
	_             int32
}

type landlockRuleSpec struct {
	Path          string
	AllowedAccess uint64
}

// LandlockABIVersion probes the Linux kernel for Landlock LSM support.
// Returns (abiVersion, true) on kernels >= 5.13 with Landlock enabled,
// or (0, false) when unsupported/disabled.
func LandlockABIVersion() (int, bool) {
	r1, _, errno := syscall.Syscall(
		sysLandlockCreateRuleset,
		0,
		0,
		landlockCreateRulesetVersion,
	)
	if errno != 0 {
		return 0, false
	}
	return int(r1), r1 > 0
}

func landlockHandledAccessForABI(abi int) (handled, rwAllowed uint64) {
	handled = landlockAccessFSAllV1
	rwAllowed = landlockAccessFSReadWriteV1
	if abi >= 2 {
		handled |= landlockAccessFSRefer
		rwAllowed |= landlockAccessFSRefer
	}
	if abi >= 3 {
		handled |= landlockAccessFSTruncate
		rwAllowed |= landlockAccessFSTruncate
	}
	return handled, rwAllowed
}

// BuildLandlockAllowlist constructs the minimal read-only + scratch-write
// filesystem allowlist for a Linux plugin worker from SandboxSpec.
func BuildLandlockAllowlist(spec SandboxSpec, binPath string, abi int) []landlockRuleSpec {
	_, rwAllowed := landlockHandledAccessForABI(abi)
	readOnlyDirs := []string{
		"/usr", "/lib", "/lib64", "/bin", "/etc/ssl", "/etc/ca-certificates",
		"/etc/resolv.conf", "/etc/hosts", "/etc/localtime", "/dev/null", "/dev/urandom",
	}
	if cleanBin := strings.TrimSpace(binPath); cleanBin != "" {
		readOnlyDirs = append(readOnlyDirs, filepath.Dir(filepath.Clean(cleanBin)))
	}
	if cleanPlugin := strings.TrimSpace(spec.PluginDir); cleanPlugin != "" {
		readOnlyDirs = append(readOnlyDirs, filepath.Clean(cleanPlugin))
	}
	if cleanWT := strings.TrimSpace(spec.WorktreeRODir); cleanWT != "" {
		readOnlyDirs = append(readOnlyDirs, filepath.Clean(cleanWT))
	}

	seen := make(map[string]struct{}, len(readOnlyDirs)+2)
	rules := make([]landlockRuleSpec, 0, len(readOnlyDirs)+2)
	if cleanScratch := strings.TrimSpace(spec.ScratchDir); cleanScratch != "" {
		p := filepath.Clean(cleanScratch)
		seen[p] = struct{}{}
		rules = append(rules, landlockRuleSpec{Path: p, AllowedAccess: rwAllowed})
	}
	for _, p := range readOnlyDirs {
		clean := filepath.Clean(p)
		if clean == "" || clean == "." {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		rules = append(rules, landlockRuleSpec{Path: clean, AllowedAccess: landlockAccessFSReadOnly})
	}
	return rules
}

// ApplyLandlock confines the current Linux process to read-only system/plugin/worktree
// paths and read-write ScratchDir using pure-Go Landlock LSM syscalls.
// When the running kernel lacks Landlock (ENOSYS/EOPNOTSUPP), it degrades gracefully (returns nil).
func ApplyLandlock(spec SandboxSpec, binPath string) error {
	abi, supported := LandlockABIVersion()
	if !supported {
		return nil
	}
	handled, _ := landlockHandledAccessForABI(abi)
	attr := landlockRulesetAttr{HandledAccessFS: handled}
	rulesetFD, _, errno := syscall.Syscall(
		sysLandlockCreateRuleset,
		uintptr(unsafe.Pointer(&attr)),
		unsafe.Sizeof(attr),
		0,
	)
	if errno != 0 {
		if errors.Is(errno, syscall.ENOSYS) || errors.Is(errno, syscall.EOPNOTSUPP) {
			return nil
		}
		return fmt.Errorf("plugins sandbox: landlock_create_ruleset: %w", errno)
	}
	defer func() { _ = syscall.Close(int(rulesetFD)) }()

	for _, rule := range BuildLandlockAllowlist(spec, binPath, abi) {
		if err := addLandlockPathRule(int(rulesetFD), rule); err != nil {
			return err
		}
	}
	if err := SetNoNewPrivs(); err != nil {
		return err
	}
	_, _, restrictErr := syscall.Syscall(sysLandlockRestrictSelf, rulesetFD, 0, 0)
	if restrictErr != 0 {
		return fmt.Errorf("plugins sandbox: landlock_restrict_self: %w", restrictErr)
	}
	return nil
}

func addLandlockPathRule(rulesetFD int, rule landlockRuleSpec) error {
	fd, err := syscall.Open(rule.Path, linuxOPath|syscall.O_CLOEXEC, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ENOTDIR) {
			return nil
		}
		return fmt.Errorf("plugins sandbox: open landlock path %q: %w", rule.Path, err)
	}
	defer func() { _ = syscall.Close(fd) }()

	info, statErr := os.Stat(rule.Path)
	allowed := rule.AllowedAccess
	if statErr == nil && !info.IsDir() {
		// Linux Landlock rejects directory-only access flags on regular files/devices.
		allowed &= landlockAccessFSExecute | landlockAccessFSReadFile | landlockAccessFSWriteFile | landlockAccessFSTruncate
	}
	if allowed == 0 {
		return nil
	}
	attr := landlockPathBeneathAttr{
		AllowedAccess: allowed,
		ParentFD:      int32(fd),
	}
	_, _, errno := syscall.Syscall6(
		sysLandlockAddRule,
		uintptr(rulesetFD),
		landlockRulePathBeneath,
		uintptr(unsafe.Pointer(&attr)),
		0, 0, 0,
	)
	if errno != 0 {
		return fmt.Errorf("plugins sandbox: landlock_add_rule(%q): %w", rule.Path, errno)
	}
	return nil
}
