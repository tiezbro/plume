//go:build windows

// win_token_windows.go 纯 Go 零 cgo 实现 Windows 受限令牌（WRITE_RESTRICTED + 保留 SE_GROUP_LOGON_ID + 能力 SID + 私有临时目录 + TokenDefaultDacl）。
package sandbox

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"plume/internal/core/workspace"
)

const (
	winDisableMaxPrivilege = 0x1
	winLuaToken            = 0x4
	winWriteRestricted     = 0x8

	winFileGenericWrite    = 0x00120116
	winFileDeleteChild     = 0x00000040
	winStandardRightsWrite = 0x00020000
	winGrantWriteMask      = (winFileGenericWrite | windows.DELETE | winFileDeleteChild) &^ winStandardRightsWrite
	winContainerObjectInh  = windows.OBJECT_INHERIT_ACE | windows.CONTAINER_INHERIT_ACE
	winSEGroupLogonID      = 0xC0000000
	winSEGroupEnabled      = 0x00000004
	winSEGroupUseDenyOnly  = 0x00000010

	winTokenElevationTypeDefault = 1
	winTokenElevationTypeFull    = 2
	winTokenElevationTypeLimited = 3
)

var (
	advapi32DLL             = windows.NewLazySystemDLL("advapi32.dll")
	procCreateRestrictedTok = advapi32DLL.NewProc("CreateRestrictedToken")
)

type sidAndAttributes struct {
	Sid        *windows.SID
	Attributes uint32
}

type tokenDefaultDACL struct {
	DefaultDacl *windows.ACL
}

func buildPlatformCommand(ctx context.Context, policy Policy, spec ShellSpec, shellArgs []string) (cmd *exec.Cmd, extraEnv map[string]string, cleanup func(), err error) {
	if policy.Mode == ModeFullAccess {
		return exec.CommandContext(ctx, spec.Path, shellArgs...), nil, nil, nil
	}

	tok, privTemp, err := createWindowsRestrictedToken(policy)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("%w (windows: %v)", ErrUnavailable, err)
	}
	cmd = exec.CommandContext(ctx, spec.Path, shellArgs...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Token:         syscall.Token(tok),
		HideWindow:    true,
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	extraEnv = map[string]string{
		"TEMP":   privTemp,
		"TMP":    privTemp,
		"TMPDIR": privTemp,
	}
	return cmd, extraEnv, func() { _ = windows.CloseHandle(windows.Handle(tok)) }, nil
}

func createWindowsRestrictedToken(policy Policy) (windows.Token, string, error) {
	var curTok windows.Token
	if err := windows.OpenProcessToken(
		windows.CurrentProcess(),
		windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_ADJUST_DEFAULT|windows.TOKEN_ASSIGN_PRIMARY,
		&curTok,
	); err != nil {
		return 0, "", fmt.Errorf("open process token: %w", err)
	}
	defer curTok.Close()

	logonSID, err := findLogonSID(curTok)
	if err != nil {
		return 0, "", err
	}

	privTemp := WindowsPrivateTempDir(policy.WorkspaceRoot)
	if err := os.MkdirAll(privTemp, 0o700); err != nil {
		return 0, "", fmt.Errorf("mkdir private temp: %w", err)
	}
	tempSID, err := windows.StringToSid(WindowsCapabilitySID(policy.WorkspaceRoot, "temp"))
	if err != nil {
		return 0, "", err
	}
	if err := ensureDirWriteGrant(privTemp, tempSID); err != nil {
		return 0, "", fmt.Errorf("grant private temp acl: %w", err)
	}

	// 严格仅保留 SE_GROUP_LOGON_ID 与受控能力 SID，绝不将 S-1-1-0 (Everyone) 放入 SidsToRestrict，防写入全局可写共享目录。
	restricted := []sidAndAttributes{
		{Sid: logonSID},
		{Sid: tempSID},
	}
	defaultDaclSIDs := []*windows.SID{logonSID, tempSID}
	keepAliveSIDs := []*windows.SID{logonSID, tempSID}

	if policy.Mode == ModeWorkspaceWrite {
		var wsRootClean string
		var wsSID *windows.SID
		if strings.TrimSpace(policy.WorkspaceRoot) != "" {
			wsRootClean = filepath.Clean(policy.WorkspaceRoot)
			if info, statErr := os.Stat(wsRootClean); statErr == nil && info.IsDir() {
				dirSID, err := windows.StringToSid(WindowsCapabilitySID(wsRootClean, ""))
				if err != nil {
					return 0, "", err
				}
				if err := ensureDirWriteGrant(wsRootClean, dirSID); err != nil {
					return 0, "", fmt.Errorf("grant workspace dir acl (%s): %w", wsRootClean, err)
				}
				wsSID = dirSID
				restricted = append(restricted, sidAndAttributes{Sid: dirSID})
				defaultDaclSIDs = append(defaultDaclSIDs, dirSID)
				keepAliveSIDs = append(keepAliveSIDs, dirSID)
			}
		}

		// 所有同脉 ScratchDirs 共用单一确定性 scratchSID，且仅对磁盘已存在目录写 ACL：
		// 1) 避免惰性会话目录未创建时 GetNamedSecurityInfo 报 ERROR_FILE_NOT_FOUND 导致沙箱不可用；
		// 2) 防止多目录塞爆 Windows 令牌 1024B 动态区（ERROR_ALLOTTED_SPACE_EXCEEDED）。
		var existingScratch []string
		for _, sd := range policy.ScratchDirs {
			clean := filepath.Clean(strings.TrimSpace(sd))
			if clean == "" || clean == "." {
				continue
			}
			if info, statErr := os.Stat(clean); statErr == nil && info.IsDir() {
				existingScratch = append(existingScratch, clean)
			}
		}
		if len(existingScratch) > 0 {
			scratchSeed := strings.TrimSpace(policy.DataDir)
			if scratchSeed == "" {
				scratchSeed = existingScratch[0]
			}
			scratchSID, err := windows.StringToSid(WindowsCapabilitySID(scratchSeed, "scratch"))
			if err != nil {
				return 0, "", err
			}
			for _, dir := range existingScratch {
				if err := ensureDirWriteGrant(dir, scratchSID); err != nil {
					return 0, "", fmt.Errorf("grant scratch dir acl (%s): %w", dir, err)
				}
			}
			restricted = append(restricted, sidAndAttributes{Sid: scratchSID})
			defaultDaclSIDs = append(defaultDaclSIDs, scratchSID)
			keepAliveSIDs = append(keepAliveSIDs, scratchSID)
		}

		// 若 WorkspaceRoot 涵盖 DataDir 或主目录凭据区（如 $HOME），仅针对受限能力 wsSID 施加显式 DENY 写 ACE，
		// 既与 macOS Seatbelt 后置保护对齐，又不影响用户本人或独立 scratchSID 写权限。
		if wsSID != nil && wsRootClean != "" {
			denyProtectedSubdirsForSID(wsRootClean, policy.DataDir, policy.ScratchDirs, wsSID)
		}
	}

	newTok, err := buildRestrictedTokenWithFallback(curTok, restricted, keepAliveSIDs)
	if err != nil {
		return 0, "", err
	}

	if err := extendTokenDefaultDACL(newTok, defaultDaclSIDs); err != nil {
		_ = newTok.Close()
		return 0, "", fmt.Errorf("extend TokenDefaultDacl: %w", err)
	}
	return newTok, privTemp, nil
}

func buildRestrictedTokenWithFallback(curTok windows.Token, restricted []sidAndAttributes, keepAliveSIDs []*windows.SID) (windows.Token, error) {
	elevType := queryTokenElevationType(curTok)
	baseFlags := uintptr(winWriteRestricted | winDisableMaxPrivilege)

	// 仅在 UAC 完整提权令牌下首选 LUA_TOKEN；若已处于标准用户/受限 UAC 令牌或 LUA_TOKEN 遭内核拒绝，
	// 则回退为 WRITE_RESTRICTED|DISABLE_MAX_PRIVILEGE 并显式禁用 BUILTIN\Administrators 组。
	if elevType == winTokenElevationTypeFull {
		if tok, err := invokeCreateRestrictedToken(curTok, baseFlags|winLuaToken, nil, restricted, keepAliveSIDs); err == nil {
			return tok, nil
		}
	}

	var disableSIDs []sidAndAttributes
	if adminSID := findEnabledAdminSID(curTok); adminSID != nil {
		disableSIDs = []sidAndAttributes{{Sid: adminSID}}
		keepAliveSIDs = append(keepAliveSIDs, adminSID)
	}
	tok, err := invokeCreateRestrictedToken(curTok, baseFlags, disableSIDs, restricted, keepAliveSIDs)
	if err == nil {
		return tok, nil
	}
	if len(disableSIDs) > 0 {
		if fallbackTok, fallbackErr := invokeCreateRestrictedToken(curTok, baseFlags, nil, restricted, keepAliveSIDs); fallbackErr == nil {
			return fallbackTok, nil
		}
	}
	return 0, fmt.Errorf("CreateRestrictedToken(elev=%d): %w", elevType, err)
}

func invokeCreateRestrictedToken(
	curTok windows.Token,
	flags uintptr,
	disableSIDs []sidAndAttributes,
	restricted []sidAndAttributes,
	keepAliveSIDs []*windows.SID,
) (windows.Token, error) {
	var disablePtr uintptr
	if len(disableSIDs) > 0 {
		disablePtr = uintptr(unsafe.Pointer(&disableSIDs[0]))
	}
	var newTok windows.Token
	r1, _, callErr := procCreateRestrictedTok.Call(
		uintptr(curTok),
		flags,
		uintptr(len(disableSIDs)),
		disablePtr,
		0, 0, // DeletePrivilegeCount, PrivilegesToDelete
		uintptr(len(restricted)),
		uintptr(unsafe.Pointer(&restricted[0])),
		uintptr(unsafe.Pointer(&newTok)),
	)
	runtime.KeepAlive(disableSIDs)
	runtime.KeepAlive(restricted)
	runtime.KeepAlive(keepAliveSIDs)
	if r1 == 0 {
		return 0, callErr
	}
	return newTok, nil
}

func queryTokenElevationType(tok windows.Token) uint32 {
	var elev uint32
	var outLen uint32
	if err := windows.GetTokenInformation(tok, windows.TokenElevationType, (*byte)(unsafe.Pointer(&elev)), uint32(unsafe.Sizeof(elev)), &outLen); err != nil {
		return winTokenElevationTypeDefault
	}
	return elev
}

func findEnabledAdminSID(tok windows.Token) *windows.SID {
	adminSID, err := windows.CreateWellKnownSid(windows.WinBuiltinAdministratorsSid)
	if err != nil || adminSID == nil {
		return nil
	}
	var needed uint32
	_ = windows.GetTokenInformation(tok, windows.TokenGroups, nil, 0, &needed)
	if needed == 0 {
		return nil
	}
	buf := make([]byte, needed)
	if err := windows.GetTokenInformation(tok, windows.TokenGroups, &buf[0], needed, &needed); err != nil {
		return nil
	}
	tg := (*windows.Tokengroups)(unsafe.Pointer(&buf[0]))
	groups := unsafe.Slice(&tg.Groups[0], tg.GroupCount)
	for _, g := range groups {
		if g.Sid == nil || g.Attributes&winSEGroupUseDenyOnly != 0 || g.Attributes&winSEGroupEnabled == 0 {
			continue
		}
		if windows.EqualSid(g.Sid, adminSID) {
			return adminSID
		}
	}
	return nil
}

func findLogonSID(tok windows.Token) (*windows.SID, error) {
	var needed uint32
	_ = windows.GetTokenInformation(tok, windows.TokenGroups, nil, 0, &needed)
	if needed == 0 {
		return nil, fmt.Errorf("query token groups size failed")
	}
	buf := make([]byte, needed)
	if err := windows.GetTokenInformation(tok, windows.TokenGroups, &buf[0], needed, &needed); err != nil {
		return nil, fmt.Errorf("get token groups: %w", err)
	}
	tg := (*windows.Tokengroups)(unsafe.Pointer(&buf[0]))
	groups := unsafe.Slice(&tg.Groups[0], tg.GroupCount)
	for _, g := range groups {
		if g.Attributes&winSEGroupLogonID == winSEGroupLogonID && g.Sid != nil {
			return g.Sid.Copy()
		}
	}
	return nil, fmt.Errorf("SE_GROUP_LOGON_ID not found in token")
}

func ensureDirWriteGrant(dir string, sid *windows.SID) error {
	sd, err := windows.GetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil || sd == nil {
		if err == nil {
			return fmt.Errorf("empty security descriptor for %s", dir)
		}
		return err
	}
	defer runtime.KeepAlive(sd)
	oldDacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	if hasInheritedWriteACE(oldDacl, sid) {
		return nil
	}
	entries := []windows.EXPLICIT_ACCESS{{
		AccessPermissions: winGrantWriteMask,
		AccessMode:        windows.GRANT_ACCESS,
		Inheritance:       winContainerObjectInh,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}}
	newDacl, err := windows.ACLFromEntries(entries, oldDacl)
	runtime.KeepAlive(entries)
	runtime.KeepAlive(sid)
	if err != nil {
		return err
	}
	err = windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, newDacl, nil)
	runtime.KeepAlive(newDacl)
	return err
}

func ensureDirWriteDeny(target string, sid *windows.SID, inherit uint32) {
	if _, err := os.Stat(target); err != nil {
		return
	}
	sd, err := windows.GetNamedSecurityInfo(target, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION)
	if err != nil || sd == nil {
		return
	}
	defer runtime.KeepAlive(sd)
	oldDacl, _, err := sd.DACL()
	if err != nil {
		return
	}
	entries := []windows.EXPLICIT_ACCESS{{
		AccessPermissions: winGrantWriteMask,
		AccessMode:        windows.DENY_ACCESS,
		Inheritance:       inherit,
		Trustee: windows.TRUSTEE{
			TrusteeForm:  windows.TRUSTEE_IS_SID,
			TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
			TrusteeValue: windows.TrusteeValueFromSID(sid),
		},
	}}
	newDacl, err := windows.ACLFromEntries(entries, oldDacl)
	runtime.KeepAlive(entries)
	runtime.KeepAlive(sid)
	if err == nil {
		_ = windows.SetNamedSecurityInfo(target, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION, nil, nil, newDacl, nil)
		runtime.KeepAlive(newDacl)
	}
}

func denyProtectedSubdirsForSID(wsRoot, dataDir string, scratchDirs []string, wsSID *windows.SID) {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		protected := workspace.HostProtectedPaths()
		dirTargets := append(protected.SandboxDenyHomeDirs(),
			filepath.Join("Documents", "PowerShell"),
			filepath.Join("Documents", "WindowsPowerShell"),
		)
		for _, sub := range dirTargets {
			p := filepath.Join(home, sub)
			if workspace.WithinOrIs(wsRoot, p) {
				denyPathOrNearestParent(wsRoot, p, wsSID, winContainerObjectInh)
			}
		}
		for _, file := range protected.SandboxDenyHomeFiles() {
			p := filepath.Join(home, file)
			if workspace.WithinOrIs(wsRoot, p) {
				denyPathOrNearestParent(wsRoot, p, wsSID, windows.NO_INHERITANCE)
			}
		}
	}
	if strings.TrimSpace(dataDir) == "" || !workspace.WithinOrIs(wsRoot, dataDir) {
		return
	}
	// DataDir 顶层施加非继承 DENY 保护数据库/偏好/凭据文件，并对除 ScratchDirs 祖先外的全部子项施加递归 DENY。
	ensureDirWriteDeny(dataDir, wsSID, windows.NO_INHERITANCE)
	entries, err := os.ReadDir(dataDir)
	if err != nil {
		return
	}
	for _, ent := range entries {
		child := filepath.Join(dataDir, ent.Name())
		holdsScratch := false
		for _, sd := range scratchDirs {
			if strings.TrimSpace(sd) != "" && workspace.WithinOrIs(child, sd) {
				holdsScratch = true
				break
			}
		}
		if holdsScratch {
			continue
		}
		ensureDirWriteDeny(child, wsSID, winContainerObjectInh)
	}
}

// denyPathOrNearestParent 对已存在的保护目标施加指定继承模式的 DENY ACE；
// 若目标尚不存在，则沿父链定位位于 wsRoot 内的最近已存在祖先目录并施加非继承 DENY，防止受限进程凭空创建敏感文件/配置目录。
func denyPathOrNearestParent(wsRoot, target string, wsSID *windows.SID, existInherit uint32) {
	if _, err := os.Stat(target); err == nil {
		ensureDirWriteDeny(target, wsSID, existInherit)
		return
	}
	cur := filepath.Dir(filepath.Clean(target))
	for {
		if cur == "" || !workspace.WithinOrIs(wsRoot, cur) {
			return
		}
		if info, err := os.Stat(cur); err == nil && info.IsDir() {
			ensureDirWriteDeny(cur, wsSID, windows.NO_INHERITANCE)
			return
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return
		}
		cur = parent
	}
}

func hasInheritedWriteACE(dacl *windows.ACL, target *windows.SID) bool {
	if dacl == nil || target == nil {
		return false
	}
	for i := uint32(0); ; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil || ace == nil {
			break
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		if ace.Header.AceFlags&winContainerObjectInh != winContainerObjectInh {
			continue
		}
		if ace.Mask&winGrantWriteMask != winGrantWriteMask {
			continue
		}
		aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if windows.EqualSid(aceSID, target) {
			return true
		}
	}
	return false
}

func hasDefaultDaclSID(dacl *windows.ACL, target *windows.SID) bool {
	if dacl == nil || target == nil {
		return false
	}
	for i := uint32(0); ; i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(dacl, i, &ace); err != nil || ace == nil {
			break
		}
		if ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE {
			continue
		}
		aceSID := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if windows.EqualSid(aceSID, target) {
			return true
		}
	}
	return false
}

func extendTokenDefaultDACL(tok windows.Token, sids []*windows.SID) error {
	var needed uint32
	_ = windows.GetTokenInformation(tok, windows.TokenDefaultDacl, nil, 0, &needed)
	var oldDacl *windows.ACL
	var buf []byte
	if needed > 0 {
		buf = make([]byte, needed)
		if err := windows.GetTokenInformation(tok, windows.TokenDefaultDacl, &buf[0], needed, &needed); err == nil {
			td := (*tokenDefaultDACL)(unsafe.Pointer(&buf[0]))
			oldDacl = td.DefaultDacl
		}
	}
	entries := make([]windows.EXPLICIT_ACCESS, 0, len(sids))
	for _, s := range sids {
		if s == nil || hasDefaultDaclSID(oldDacl, s) {
			continue
		}
		entries = append(entries, windows.EXPLICIT_ACCESS{
			AccessPermissions: windows.GENERIC_ALL,
			AccessMode:        windows.GRANT_ACCESS,
			Inheritance:       windows.NO_INHERITANCE,
			Trustee: windows.TRUSTEE{
				TrusteeForm:  windows.TRUSTEE_IS_SID,
				TrusteeType:  windows.TRUSTEE_IS_UNKNOWN,
				TrusteeValue: windows.TrusteeValueFromSID(s),
			},
		})
	}
	if len(entries) == 0 {
		runtime.KeepAlive(buf)
		return nil
	}
	newDacl, err := windows.ACLFromEntries(entries, oldDacl)
	runtime.KeepAlive(buf)
	runtime.KeepAlive(entries)
	runtime.KeepAlive(sids)
	if err != nil {
		return err
	}
	td := tokenDefaultDACL{DefaultDacl: newDacl}
	err = windows.SetTokenInformation(tok, windows.TokenDefaultDacl, (*byte)(unsafe.Pointer(&td)), uint32(unsafe.Sizeof(td)))
	runtime.KeepAlive(td)
	runtime.KeepAlive(newDacl)
	return err
}
