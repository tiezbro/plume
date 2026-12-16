// composer_autocomplete_expand.go 在消息发送前捕获快照、校验内置斜杠命令并异步现读展开命令、技能与会话引用。
package composer

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/i18n"
	"github.com/egoist/mygo/ui"

	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/commands"
	"plume/internal/core/commands/skills"
	"plume/internal/core/session"
	"plume/internal/infra/locales"
)

type ComposerExpandSnapshot struct {
	cwd           string
	dataDir       string
	ExtKey        string
	extLoaded     bool
	locale        string
	commands      []commands.DiskCommand
	skills        []state.LocalSkill
	sessionTitles map[string]string
	store         *session.Store
	mcpMgr        *mcp.Manager
	skillMgr      *skills.SkillManager
}

// ComposerExpandResult 承载斜杠命令、技能与会话引用的现读展开结果。
type ComposerExpandResult struct {
	Text    string
	Deliver commands.Delivery
	ErrMsg  string
	Scanned bool
	Cmds    []commands.DiskCommand
	Skills  []state.LocalSkill
}

func (a *view) finishAsyncComposerSend(
	originAc *state.ComposerAutocompleteState,
	extKey, targetID string,
	targetView *state.SessionView,
	initialInput string,
	atts []state.PendingAttachment,
	qs []state.DraftQuote,
	later bool,
	res ComposerExpandResult,
) {
	if originAc != nil {
		originAc.Expanding = false
	}
	if res.Scanned {
		a.applyScannedLocalExtensions(extKey, res.Cmds, res.Skills)
	}
	if res.ErrMsg != "" {
		a.pushToast(ui.Toast{Title: res.ErrMsg, Type: "error"})
		return
	}
	pc := a.composerBinding(a.activePane())
	curID := a.currentID()
	sameSession := curID == targetID || (targetID == "" && targetView != nil && targetView.Id != "" && curID == targetView.Id && a.sessionView(targetView.Id) == targetView)
	if !sameSession || a.currentView() != targetView || !composerDraftMatches(pc.draft, initialInput, atts, qs) {
		return
	}
	if targetView != nil && (targetView.Disposed || targetView.Loading || targetView.Truncating) {
		return
	}
	if targetView != nil && targetView.Compacting {
		// 压缩期间直接拒绝并保留原始未展开草稿、附件与引文，避免先清稿后失败导致丢稿。
		a.pushToast(ui.Toast{Title: locales.CompactInProgressSendError(), Type: "error"})
		return
	}
	if a.host.SendMessageToViewWithDelivery == nil || !a.canSubmitToSession(curID) {
		return
	}
	// 因为目标会话可能在撤销锁定中拒绝启动，所以必须确认受理成功后再清空原草稿，保留未展开原稿且不覆盖新输入。
	if !a.host.SendMessageToViewWithDelivery(targetView, true, res.Text, atts, qs, res.Deliver, later) {
		return
	}
	if composerDraftMatches(pc.draft, initialInput, atts, qs) {
		a.clearComposerDraft(nil)
	}
}

func (a *view) captureComposerExpandSnapshotForSession(sessionID, raw string) (ComposerExpandSnapshot, bool) {
	cwd, dataDir := a.sessionCWD(sessionID), a.dataDir()
	extKey := cwd + "\x00" + dataDir
	extLoaded := a.composer.Ac.ExtCacheKey == extKey && !a.composer.Ac.ExtCacheAt.IsZero()
	var cmds []commands.DiskCommand
	var skills []state.LocalSkill
	if extLoaded {
		cmds = slices.Clone(a.composer.Ac.Commands)
		skills = slices.Clone(a.composer.Ac.Skills)
	}
	var store *session.Store
	if rt := a.runtime(); rt != nil {
		store = rt.Data.Store
	}
	snap := ComposerExpandSnapshot{
		cwd:       cwd,
		dataDir:   dataDir,
		ExtKey:    extKey,
		extLoaded: extLoaded,
		locale:    i18n.Locale(),
		commands:  cmds,
		skills:    skills,
		store:     store,
		mcpMgr:    a.mcpManager(),
		skillMgr:  a.skillManager(),
	}

	trimmed := strings.TrimSpace(raw)
	needsIO := false
	// 任意非内置 /命令均在发送前现读磁盘，确保新建或修改后的命令立即生效。
	if inv, ok := commands.ParseInvocation(trimmed); ok && inv.Trigger == '/' && inv.Name != "clear" && inv.Name != "commands" && inv.Name != "compact" {
		needsIO = true
	}
	if strings.Contains(raw, "$") && !extLoaded {
		needsIO = true
	}
	if strings.Contains(raw, "@session:") {
		for _, field := range strings.Fields(raw) {
			if !strings.HasPrefix(field, "@session:") {
				continue
			}
			sid := strings.TrimRight(strings.TrimPrefix(field, "@session:"), ",.;:!?。，；：！？)")
			if sid == "" {
				continue
			}
			if _, exists := snap.sessionTitles[sid]; exists {
				continue
			}
			if summary, ok := a.findSession(sid); ok {
				if snap.sessionTitles == nil {
					snap.sessionTitles = map[string]string{}
				}
				snap.sessionTitles[sid] = summary.Title
				if snap.store != nil {
					needsIO = true
				}
			}
		}
	}
	return snap, needsIO
}

// ExpandComposerTextWithSnapshot 基于不可变快照同步执行斜杠命令、技能与会话引用展开。
func ExpandComposerTextWithSnapshot(raw string, snap ComposerExpandSnapshot) ComposerExpandResult {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ComposerExpandResult{}
	}
	out := raw
	var deliver commands.Delivery
	cmds := snap.commands
	skills := snap.skills
	loaded := snap.extLoaded
	scanned := false

	ensureExts := func() {
		if loaded {
			return
		}
		cmds = discoverLocalCommands(snap.cwd, snap.dataDir)
		skills = discoverManagedSkills(snap.skillMgr, snap.cwd, snap.dataDir)
		loaded = true
		scanned = true
	}

	// 0. /mcp:<srv>:<prompt> 提示词命令实时向对应已连接 MCP 服务器请求 prompts/get 展开。
	if expText, matched, errMsg := expandMCPSlashPrompt(snap.mcpMgr, trimmed); matched {
		if errMsg != "" {
			return ComposerExpandResult{ErrMsg: errMsg}
		}
		return ComposerExpandResult{Text: expText}
	}

	// 1. 自定义 /命令 现读磁盘并展开（支持精确匹配与唯一末段匹配）。
	if inv, ok := commands.ParseInvocation(trimmed); ok && inv.Trigger == '/' && inv.Name != "clear" && inv.Name != "commands" && inv.Name != "compact" {
		loadRes := commands.LoadForWorkspace(snap.dataDir, snap.cwd)
		cmds = loadRes.Commands
		scanned = true
		if !loaded {
			skills = discoverManagedSkills(snap.skillMgr, snap.cwd, snap.dataDir)
			loaded = true
		}
		diskEntries := diskCommandsToEntries(cmds)
		if resolved, found := commands.ResolveEntry(diskEntries, inv.Name); found && resolved.Disk != nil {
			out = commands.ExpandTemplate(resolved.Disk.Content, inv.Rest)
			deliver = resolved.Disk.Deliver
		} else if unreadableCommandMatch(snap.dataDir, snap.cwd, loadRes.Diagnostics, diskEntries, inv.Name) {
			m := locales.In(snap.locale)
			return ComposerExpandResult{
				ErrMsg:  m.CmdReadFailed(m.CmdDiagUnreadable()),
				Scanned: scanned,
				Cmds:    cmds,
				Skills:  skills,
			}
		}
	}

	// 2. $技能引用：附带 SKILL.md 位置供模型读取。
	if strings.Contains(out, "$") {
		ensureExts()
		var skillNotes []string
		for _, sk := range skills {
			token := "$" + sk.Name
			if containsWordToken(out, token) {
				skillNotes = append(skillNotes, fmt.Sprintf("- 技能 `%s`：%s", sk.Name, sk.Path))
			}
		}
		if len(skillNotes) > 0 {
			out += "\n\n<referenced_skills>\n以下为本次点名使用的本地技能文件，请先用 read 读取并遵循：\n" + strings.Join(skillNotes, "\n") + "\n</referenced_skills>"
		}
	}

	// 3. @session:<id> 历史会话引用：附带会话标题与近期摘要上下文。
	if strings.Contains(out, "@session:") && len(snap.sessionTitles) > 0 {
		var sessNotes []string
		seen := map[string]bool{}
		for _, field := range strings.Fields(out) {
			if !strings.HasPrefix(field, "@session:") {
				continue
			}
			sid := strings.TrimRight(strings.TrimPrefix(field, "@session:"), ",.;:!?。，；：！？)")
			if sid == "" || seen[sid] {
				continue
			}
			seen[sid] = true
			title, ok := snap.sessionTitles[sid]
			if !ok {
				continue
			}
			note := fmt.Sprintf("session://%s（标题：%s）", sid, title)
			if snap.store != nil {
				if msgs, err := snap.store.Messages(context.Background(), sid); err == nil && len(msgs) > 0 {
					start := max(0, len(msgs)-4)
					var lines []string
					for _, m := range msgs[start:] {
						if m.IsToolResultOnly() {
							continue
						}
						txt := strings.TrimSpace(m.SpokenText())
						if txt == "" {
							continue
						}
						if r := []rune(txt); len(r) > 160 {
							txt = string(r[:160]) + "…"
						}
						lines = append(lines, fmt.Sprintf("  [%s] %s", m.Role, txt))
					}
					if len(lines) > 0 {
						note += "\n" + strings.Join(lines, "\n")
					}
				}
			}
			sessNotes = append(sessNotes, note)
		}
		if len(sessNotes) > 0 {
			out += "\n\n<referenced_sessions>\n" + strings.Join(sessNotes, "\n\n") + "\n</referenced_sessions>"
		}
	}

	return ComposerExpandResult{Text: out, Deliver: deliver, Scanned: scanned, Cmds: cmds, Skills: skills}
}

func (a *view) expandComposerForSessionAsync(
	sessionID, raw string,
	onDone func(text string, deliver commands.Delivery, errMsg string),
) (syncText string, syncDeliver commands.Delivery, syncErr string, async bool) {
	snap, needsIO := a.captureComposerExpandSnapshotForSession(sessionID, raw)
	if rt := a.runtime(); needsIO && rt != nil && rt.HasDispatch() {
		savedRaw := raw
		rt.Spawn(func() {
			res := ExpandComposerTextWithSnapshot(savedRaw, snap)
			rt.Dispatch(func() {
				if res.Scanned {
					a.applyScannedLocalExtensions(snap.ExtKey, res.Cmds, res.Skills)
				}
				if onDone != nil {
					onDone(res.Text, res.Deliver, res.ErrMsg)
				}
			})
		})
		return "", "", "", true
	}
	res := ExpandComposerTextWithSnapshot(raw, snap)
	if res.Scanned {
		a.applyScannedLocalExtensions(snap.ExtKey, res.Cmds, res.Skills)
	}
	return res.Text, res.Deliver, res.ErrMsg, false
}

func (a *view) applyScannedLocalExtensions(extKey string, cmds []commands.DiskCommand, skills []state.LocalSkill) {
	wantKey := a.currentSessionCWD() + "\x00" + a.dataDir()
	if extKey != wantKey {
		return
	}
	a.composer.Ac.ExtCacheKey, a.composer.Ac.ExtCacheAt, a.composer.Ac.ExtCacheLoading = extKey, time.Now(), false
	a.composer.Ac.Commands, a.composer.Ac.Skills, a.composer.Ac.CachedItemsValid = cmds, skills, false
	a.composer.Ac.ExtCacheGen++
	a.signals.Notify(kit.DomainComposer, kit.DomainOverlays)
}

func (a *view) applySessionProjectForClear(sessionID string) {
	if sessionID == "" {
		return
	}
	targetProjID := ""
	if proj := a.projectForSession(sessionID); proj != nil {
		targetProjID = proj.ID
	}
	if a.prefs.SelectedProjectID != targetProjID {
		a.selectDraftProject(targetProjID)
		a.savePreferences()
	}
}

func (a *view) executeBuiltinClear(rest string, setText func(string)) bool {
	pc := a.composerBinding(a.activePane())
	if len(pc.draft.Attachments) > 0 || len(pc.draft.Quotes) > 0 {
		a.pushToast(ui.Toast{Title: locales.CmdNoFiles(), Type: "warning"})
		return false
	}
	if strings.TrimSpace(rest) != "" {
		a.pushToast(ui.Toast{Title: locales.CmdNoArgs(), Type: "warning"})
		return false
	}
	curID := a.currentID()
	a.applySessionProjectForClear(curID)
	a.resetDraftModelSelection()
	a.clearComposerDraft(setText)
	if a.draftView != nil {
		if a.host.DisposeSessionView != nil {
			a.host.DisposeSessionView(*a.draftView)
		}
		*a.draftView = nil
	}
	a.syncKeepAwake()
	if curID == "" {
		if a.host.ShowSession != nil {
			a.host.ShowSession("")
		}
	} else if a.host.OpenSession != nil {
		a.host.OpenSession("")
	}
	return true
}

func (a *view) executeBuiltinManage(rest string, setText func(string)) bool {
	if strings.TrimSpace(rest) != "" {
		a.pushToast(ui.Toast{Title: locales.CmdNoArgs(), Type: "error"})
		return false
	}
	a.clearComposerTextOnly(setText)
	if a.host.OpenCommandsSettings != nil {
		a.host.OpenCommandsSettings()
	}
	return true
}

// expandComposerText 在发送前展开自定义 /命令、附加 $技能路径提示与 @session: 会话摘要提示。
// 若是内建立即动作（如 /clear 或 /commands），返回 handled=true 表示已处理且不发给模型。
func (a *view) expandComposerText(raw string) (expanded string, handled bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", false
	}
	curID := a.currentID()
	if a.guardUnsupportedCompactFor(curID, trimmed) {
		return "", true
	}
	if inv, ok := commands.ParseInvocation(trimmed); ok && inv.Trigger == '/' {
		if inv.Name == "clear" {
			a.executeBuiltinClear(inv.Rest, nil)
			return "", true
		}
		if inv.Name == "commands" {
			a.executeBuiltinManage(inv.Rest, nil)
			return "", true
		}
	}
	snap, _ := a.captureComposerExpandSnapshotForSession(curID, raw)
	res := ExpandComposerTextWithSnapshot(raw, snap)
	if res.Scanned {
		a.applyScannedLocalExtensions(snap.ExtKey, res.Cmds, res.Skills)
	}
	if res.ErrMsg != "" {
		a.pushToast(ui.Toast{Title: res.ErrMsg, Type: "error"})
		return "", true
	}
	return res.Text, false
}

func containsWordToken(text, token string) bool {
	idx := 0
	for {
		pos := strings.Index(text[idx:], token)
		if pos < 0 {
			return false
		}
		abs := idx + pos
		beforeOK := abs == 0
		if !beforeOK {
			r, _ := utf8.DecodeLastRuneInString(text[:abs])
			beforeOK = unicode.IsSpace(r)
		}
		afterIdx := abs + len(token)
		afterOK := afterIdx == len(text)
		if !afterOK {
			r, _ := utf8.DecodeRuneInString(text[afterIdx:])
			afterOK = unicode.IsSpace(r) || strings.ContainsRune(",.;:!?。，；：！？)", r)
		}
		if beforeOK && afterOK {
			return true
		}
		idx = abs + len(token)
	}
}

// ExecuteBuiltinClear 处理内置 /clear 命令（新建空白会话并继承当前项目）。
func ExecuteBuiltinClear(a *state.App, h *Host, rest string, setText func(string)) bool {
	return newView(a, h).executeBuiltinClear(rest, setText)
}

// ExecuteBuiltinManage 处理内置 /commands 命令（打开设置 › 命令管理页）。
func ExecuteBuiltinManage(a *state.App, h *Host, rest string, setText func(string)) bool {
	return newView(a, h).executeBuiltinManage(rest, setText)
}

// ExpandComposerForSessionAsync 为指定会话异步（或无 I/O 时同步）现读展开斜杠命令与引用。
func ExpandComposerForSessionAsync(
	a *state.App,
	sessionID, raw string,
	onDone func(text string, deliver commands.Delivery, errMsg string),
) (syncText string, syncDeliver commands.Delivery, syncErr string, async bool) {
	return newView(a, nil).expandComposerForSessionAsync(sessionID, raw, onDone)
}
func ExpandComposerText(a *state.App, h *Host, raw string) (expanded string, handled bool) {
	return newView(a, h).expandComposerText(raw)
}
