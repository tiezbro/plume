// extensions_ui.go 桥接「扩展 / 插件市场」中心页、对话区 Elicitation/待审核钩子/500 条运行记录与记忆文件只读弹窗。
package turnhost

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"

	"plume/internal/app/shell/turnhost/marketops"
	sidebarext "plume/internal/app/sidebar/extensions"
	"plume/internal/app/state"
	stateext "plume/internal/app/state/extensions"
	"plume/internal/app/state/kit"
	"plume/internal/core/agent"
	"plume/internal/core/agent/runtime/hooks"
	"plume/internal/core/agent/runtime/mcp"
	"plume/internal/core/agent/runtime/mcp/store"
	toolsext "plume/internal/core/agent/tools/ext"
	coremarket "plume/internal/core/commands/market"
	"plume/internal/core/commands/memory"
	"plume/internal/core/commands/skills"
	"plume/internal/ui/tokens/theme"
)

func buildExtensionsHubHost(s *state.App, th *Host, eager bool) sidebarext.HubHost {
	b := s.RT.Ext.ExtBundle
	personalSkillsDir := skills.PersonalSkillsDir(s.DataDir)
	mktDeps := marketOpsDeps(s, th)
	currentSkillCWD := func() string {
		if chosen := s.AgentRuntime.ExtensionsHub.Market.ResolveProject(marketops.CollectProjectOptions(s)); chosen != nil {
			return chosen.Path
		}
		return ""
	}
	loadSnap := func() *extensionsHubSnapshot { return loadExtensionsHubSnapshot(s, th, currentSkillCWD()) }
	notify := func() { syncExtensionsHub(s) }
	invalidateHub := func() { InvalidateExtensionsHubCache(s) }
	invalidateSkills := func() {
		InvalidateExtensionsHubCache(s)
		if th != nil && th.InvalidateAutocompleteCaches != nil {
			th.InvalidateAutocompleteCaches()
		}
	}

	return sidebarext.HubHost{
		WorkspaceContextHost: buildHubWorkspaceContext(s, currentSkillCWD(), notify, invalidateHub, invalidateSkills),
		MarketOpsHost:        buildHubMarketOps(s, th, mktDeps, loadSnap, notify),
		SkillsOpsHost:        buildHubSkillsOps(s, b, personalSkillsDir, mktDeps, currentSkillCWD, loadSnap, notify, invalidateSkills),
		MCPConnectorsHost:    buildHubMCPConnectors(s, b, loadSnap, notify, invalidateHub),
		PluginsOpsHost:       buildHubPluginsOps(s, th, b, mktDeps, eager, loadSnap, notify, invalidateHub),
	}
}

func buildHubWorkspaceContext(
	s *state.App,
	workspaceDir string,
	notify, invalidateHub, invalidateSkills func(),
) sidebarext.WorkspaceContextHost {
	return sidebarext.WorkspaceContextHost{
		Revision:           s.Signals.Signal(kit.DomainPlugins),
		WorkspaceDir:       workspaceDir,
		HasTopWindowHeader: true,
		Reduced:            !theme.IsBound() && s.ReduceMotion(),
		Projects:           func() []stateext.ProjectOption { return marketops.CollectProjectOptions(s) },
		OnRefresh: func() {
			InvalidateExtensionsHubCache(s)
			SyncMCPServersForApp(s, false)
			invalidateSkills()
		},
		OnSelectProject: func(_ string) { invalidateHub() },
		OnOpenPath:      s.Host.OpenLocalPathChecked,
		OnOpenURL: func(rawURL string) {
			if err := mygo.Shell.OpenExternal(rawURL); err != nil {
				s.AgentRuntime.ExtensionsHub.ActionError = err.Error()
				notify()
			}
		},
		OnCopyText: func(text string) { copyTextToClipboard(s, text) },
	}
}

func buildHubMarketOps(
	s *state.App,
	th *Host,
	mktDeps marketops.Deps,
	loadSnap func() *extensionsHubSnapshot,
	notify func(),
) sidebarext.MarketOpsHost {
	ops := sidebarext.MarketOpsHost{
		PluginSources:          func() []coremarket.ResolvedPluginSource { return loadSnap().pluginSources },
		PluginMeta:             func() map[string]stateext.InstalledPluginMeta { return loadSnap().pluginMeta },
		OnEnsureMarketCatalog:  func(force bool) { marketops.EnsureCatalogAsync(s, force, notify) },
		OnInstallMarketEntry:   func(entry coremarket.Entry) { marketops.InstallEntryAsync(s, mktDeps, entry) },
		OnUninstallMarketEntry: func(entry coremarket.Entry) { marketops.UninstallEntry(s, mktDeps, entry) },
		OnLoadMarketReadme: func(entry coremarket.Entry) {
			if strings.TrimSpace(entry.ReadmeURL) == "" {
				if dir := loadSnap().pluginMeta[entry.ID].Dir; dir != "" {
					if raw, ok := readSafePluginFile(dir, "README.md", 512*1024); ok {
						s.AgentRuntime.ExtensionsHub.Market.EnsureInit()
						s.AgentRuntime.ExtensionsHub.Market.Readmes[entry.ID+"@"+entry.Version] = string(raw)
						notify()
					}
				}
				return
			}
			marketops.LoadReadmeAsync(s, entry)
		},
		OnUpdateAllMarket:    func() { marketops.RunUpdateAllAsync(s, mktDeps) },
		OnTryMarketPrompt:    func(prompt string) { marketops.StartPromptInNewChat(s, mktDeps, prompt) },
		OnCreatePluginWithAI: func() { marketops.StartPromptInNewChat(s, mktDeps, "$plume-plugin ") },
		OnPickLocalPluginDir: func(cb func(string)) { marketops.PickLocalPluginDirAsync(s, cb) },
		OnConfirmLocalUpload: func(a sidebarext.LocalUploadApproval) error {
			return marketops.InstallLocalPluginAsync(s, mktDeps, marketops.LocalUploadApproval(a))
		},
	}
	if th != nil && th.PluginDetailMeta != nil {
		ops.PluginDetailMeta = th.PluginDetailMeta
	}
	return ops
}

func buildHubSkillsOps(
	s *state.App,
	b *toolsext.Bundle,
	personalSkillsDir string,
	mktDeps marketops.Deps,
	currentSkillCWD func() string,
	loadSnap func() *extensionsHubSnapshot,
	notify, invalidateSkills func(),
) sidebarext.SkillsOpsHost {
	ops := sidebarext.SkillsOpsHost{
		PersonalSkillsDir: personalSkillsDir,
		SkillResult:       func() skills.SkillLoadResult { return loadSnap().skillRes },
		OnWriteSkillWithAgent: func() {
			marketops.StartPromptInNewChat(s, mktDeps, "请帮我创建一个新的自定义技能（SKILL.md）：")
		},
		OnOpenPersonalSkillsDir: func() {
			if personalSkillsDir == "" {
				return
			}
			if err := os.MkdirAll(personalSkillsDir, 0o700); err != nil {
				s.AgentRuntime.ExtensionsHub.ActionError = err.Error()
				notify()
				return
			}
			if err := s.Host.OpenLocalPathChecked(personalSkillsDir); err != nil {
				s.AgentRuntime.ExtensionsHub.ActionError = err.Error()
				notify()
			}
		},
		OnReadSkillFile: readSkillFileSafe,
		OnSaveSkillFile: func(path, content string) error {
			err := saveSkillFileSafe(path, content)
			if err == nil {
				invalidateSkills()
			}
			return err
		},
		OnDiffSkills: skills.DiffSkillFiles,
	}
	if b != nil && b.Skills != nil {
		ops.OnToggleSkill = func(skillPath string, enabled bool) error {
			err := b.Skills.SetEnabled(currentSkillCWD(), []string{skillPath}, enabled)
			invalidateSkills()
			return err
		}
		ops.OnToggleCollection = func(colID string, enabled bool) error {
			err := b.Skills.SetCollectionEnabled(currentSkillCWD(), colID, enabled)
			invalidateSkills()
			return err
		}
		ops.OnSetPreferred = func(skillName, chosenPath string) error {
			err := b.Skills.SetPreferred(currentSkillCWD(), skillName, chosenPath)
			invalidateSkills()
			return err
		}
		ops.OnTrashSkill = func(skillPath string) error {
			err := b.Skills.DeleteSkill(currentSkillCWD(), skillPath)
			invalidateSkills()
			return err
		}
	}
	return ops
}

func buildHubMCPConnectors(
	s *state.App,
	b *toolsext.Bundle,
	loadSnap func() *extensionsHubSnapshot,
	notify, invalidateHub func(),
) sidebarext.MCPConnectorsHost {
	ops := sidebarext.MCPConnectorsHost{
		Connectors: func() []stateext.ConnectorItem { return loadSnap().connectors },
	}
	if b == nil || b.MCP == nil {
		return ops
	}
	ops.OnToggleServer = func(serverID string, enabled bool) error {
		err := mutateMCPServerConfig(s, serverID, func(cfg *mcp.ServerConfig) { cfg.Enabled = enabled })
		invalidateHub()
		return err
	}
	ops.OnTogglePinned = func(serverID string, pinned bool) error {
		err := mutateMCPServerConfig(s, serverID, func(cfg *mcp.ServerConfig) { cfg.Pinned = pinned })
		invalidateHub()
		return err
	}
	ops.OnTogglePerSession = func(serverID string, perSession bool) error {
		err := mutateMCPServerConfig(s, serverID, func(cfg *mcp.ServerConfig) { cfg.PerSession = perSession })
		invalidateHub()
		return err
	}
	ops.OnToggleTrustReadOnly = func(serverID string, trust bool) error {
		err := mutateMCPServerConfig(s, serverID, func(cfg *mcp.ServerConfig) { cfg.TrustReadOnly = trust })
		invalidateHub()
		return err
	}
	ops.OnToggleToolAlwaysAllow = func(_ string, subject string, allow bool) error {
		if allow && s.IsStewardActiveNow() {
			return errors.New("插件代管会话期间禁止新增永久允许授权")
		}
		if s.RT.Data.AlwaysAllow == nil {
			return nil
		}
		grant := agent.AlwaysAllowGrant{Subject: subject, Plugin: toolsext.PluginMCP}
		var err error
		if allow {
			err = s.RT.Data.AlwaysAllow.Grant(grant)
		} else {
			err = s.RT.Data.AlwaysAllow.Revoke(grant)
		}
		invalidateHub()
		return err
	}
	ops.OnReconnectServer = func(serverID string) error { return reconnectMCPServer(s, b, serverID, notify) }
	ops.OnSaveServer = func(scope store.ConfigScope, editingID string, draft mcp.ServerDraft) error {
		if err := saveMCPServerDraft(s, s.CurrentSessionCWD(), scope, editingID, draft); err != nil {
			return err
		}
		invalidateHub()
		return nil
	}
	ops.OnDeleteServer = func(serverID string) error {
		if err := deleteMCPServerByID(s, b, serverID); err != nil {
			return err
		}
		invalidateHub()
		return nil
	}
	ops.OnOAuthLogin = func(serverID string) error { return triggerMCPOAuthLogin(s, b, serverID, notify) }
	ops.OnCancelOAuth = func(serverID string) error { return cancelMCPOAuthLogin(s, serverID, notify) }
	ops.OnOAuthLogout = func(serverID string) error { return triggerMCPOAuthLogout(s, b, serverID, notify) }
	return ops
}

func buildHubPluginsOps(
	s *state.App,
	th *Host,
	b *toolsext.Bundle,
	mktDeps marketops.Deps,
	eager bool,
	loadSnap func() *extensionsHubSnapshot,
	notify, invalidateHub func(),
) sidebarext.PluginsOpsHost {
	ops := buildPluginHubOps(s, th, mktDeps, notify)
	if eager {
		snap := loadSnap()
		ops.Magpie, ops.Plugins = snap.magpieSum, snap.plugins
	}
	if b != nil && b.MCP != nil {
		ops.OnSavePluginVars = func(serverID string, vars []mcp.VarDraft) error {
			if err := savePluginMCPVars(s, serverID, vars); err != nil {
				return err
			}
			invalidateHub()
			return nil
		}
	}
	return ops
}

func hubHasModalOpen(st *stateext.HubState) bool {
	if st == nil {
		return false
	}
	return st.TrashTarget != nil || st.SkillEditor.Open || st.ServerEditor.Open ||
		st.DeleteServerTarget != nil || st.LocalUpload.Open || st.StewardConfirmPluginID != ""
}

// BuildExtensionsTopBar 在窗口顶行渲染 Electron 风格「插件市场」面包屑（轻量构建，不重复扫盘）。
func BuildExtensionsTopBar(s *state.App, h *Host) {
	if s == nil {
		return
	}
	sidebarext.BuildHubTopBar(&s.AgentRuntime.ExtensionsHub, sidebarext.HubHost{
		WorkspaceContextHost: sidebarext.WorkspaceContextHost{
			Revision: s.Signals.Signal(kit.DomainPlugins),
		},
		SkillsOpsHost: sidebarext.SkillsOpsHost{
			SkillResult: func() skills.SkillLoadResult { return cachedHubSnapshot(h).skillRes },
		},
	})
}

// BuildExtensionsHubPage 渲染活动栏切换到「插件市场」页后的主工作区内容。
func BuildExtensionsHubPage(s *state.App, h *Host) {
	if s == nil {
		return
	}
	sidebarext.BuildHubPage(&s.AgentRuntime.ExtensionsHub, buildExtensionsHubHost(s, h, true))
}

// BuildExtensionsOverlays 挂载扩展中心弹窗、待审核钩子逐条审查弹窗、500 条钩子运行记录与记忆文件只读弹窗。
// Retained Mode 下所有弹窗由内部 ui.Show 信号门控，因此无条件挂载且不提前触发冷启动扫盘。
func BuildExtensionsOverlays(s *state.App, h *Host) {
	if s == nil {
		return
	}
	overlayRev := s.Signals.Signal(kit.DomainOverlays)
	hubHost := buildExtensionsHubHost(s, h, false)
	hubHost.Revision = overlayRev
	sidebarext.BuildHubOverlays(&s.AgentRuntime.ExtensionsHub, hubHost)
	phHost := pendingHooksHost(s)
	phHost.Revision = overlayRev
	sidebarext.BuildPendingHooksDialog(&s.AgentRuntime.PendingHooks, phHost)
	sidebarext.BuildHookRunsModal(&s.AgentRuntime.HookRunsModal, sidebarext.HookRunsHost{
		Revision: overlayRev,
		Records: func() []hooks.RunRecord {
			b := s.RT.Ext.ExtBundle
			if b == nil || b.Hooks == nil || b.Hooks.Records() == nil {
				return nil
			}
			if sid := strings.TrimSpace(s.AgentRuntime.HookRunsModal.SessionID); sid != "" {
				return b.Hooks.Records().RecentBySession(sid)
			}
			return b.Hooks.Records().RecentAll()
		},
		OnCopyText: func(text string) { copyTextToClipboard(s, text) },
	})
	sidebarext.BuildMemoryFileModal(&s.AgentRuntime.MemoryPreview, sidebarext.MemoryModalHost{
		Revision:   overlayRev,
		OnOpenPath: s.Host.OpenLocalPathChecked,
		OnCopyText: func(text string) { copyTextToClipboard(s, text) },
	})
}

func copyTextToClipboard(s *state.App, text string) {
	if writeCurrentClipboard(text) {
		return
	}
	if s != nil && s.Host.WriteClipboardText != nil {
		s.Host.WriteClipboardText(text)
		return
	}
	mygo.Clipboard.WriteText(text)
}

// BuildComposerExtWidgets 在对话输入框上方渲染待审核项目钩子横幅与 MCP Elicitation 三出口表单卡。
func BuildComposerExtWidgets(s *state.App, h *Host) {
	if s == nil {
		return
	}
	composerRev := s.Signals.Signal(kit.DomainComposer)
	phHost := pendingHooksHost(s)
	phHost.Revision = composerRev
	sidebarext.BuildPendingHooksBanner(&s.AgentRuntime.PendingHooks, phHost)
	sidebarext.BuildElicitationCard(&s.AgentRuntime.Elicitation, sidebarext.ElicitationHost{
		Revision:         composerRev,
		Reduced:          !theme.IsBound() && s.ReduceMotion(),
		FilterBySession:  true,
		CurrentSessionID: func() string { return s.CurrentID },
		OnSwitchSession: func(sid string) {
			if h != nil && h.OpenSession != nil {
				h.OpenSession(sid)
			}
		},
	})
}

func pendingHooksHost(s *state.App) sidebarext.PendingHooksHost {
	return sidebarext.PendingHooksHost{
		OnApprove: func(workspaceDir, fingerprint string) error {
			if b := s.RT.Ext.ExtBundle; b != nil && b.HooksStore != nil {
				if err := b.HooksStore.Approve(workspaceDir, fingerprint); err != nil {
					return err
				}
				RefreshPendingHooksForWorkspace(s, workspaceDir)
			}
			return nil
		},
		OnReject: func(workspaceDir, fingerprint string) error {
			if b := s.RT.Ext.ExtBundle; b != nil && b.HooksStore != nil {
				if err := b.HooksStore.Reject(workspaceDir, fingerprint); err != nil {
					return err
				}
				RefreshPendingHooksForWorkspace(s, workspaceDir)
			}
			return nil
		},
	}
}

// OpenHookRunsModal 打开最近 500 条钩子运行记录查看弹窗。
func OpenHookRunsModal(s *state.App, sessionID string) {
	if s == nil {
		return
	}
	s.AgentRuntime.HookRunsModal.Show(sessionID)
	sidebarext.SyncHookRunsState(&s.AgentRuntime.HookRunsModal)
	notifyDomains(s, kit.DomainOverlays)
}

const maxMemoryPreviewBytes = marketops.MaxMemoryPreviewBytes

// OpenMemoryFilePreview 从磁盘只读加载记忆文件并在预览弹窗展示（含最后进入提示词时间）。
func OpenMemoryFilePreview(s *state.App, path, title string) {
	if s == nil || strings.TrimSpace(path) == "" {
		return
	}
	ref := memory.MemoryFileRef{Path: path}
	if b := s.RT.Ext.ExtBundle; b != nil && b.Memory != nil {
		if snap, err := b.Memory.SnapshotForSession(s.CurrentID, s.CurrentSessionCWD()); err == nil {
			for _, f := range snap.Files {
				if filepath.Clean(f.Path) == filepath.Clean(path) {
					ref = f
					break
				}
			}
		}
	}
	content, _, err := marketops.ReadBoundedMemoryPreview(path, marketops.MaxMemoryPreviewBytes)
	if err != nil {
		s.AgentRuntime.MemoryPreview.ShowError(ref, title, err.Error())
	} else {
		s.AgentRuntime.MemoryPreview.Show(ref, title, content)
	}
	sidebarext.SyncMemoryPreviewState(&s.AgentRuntime.MemoryPreview)
	notifyDomains(s, kit.DomainOverlays)
}

// HasExtensionsModalOpen 报告 Phase 6 扩展中心或对话区扩展模态弹窗当前是否处于打开态。
func HasExtensionsModalOpen(s *state.App) bool {
	if s == nil {
		return false
	}
	return hubHasModalOpen(&s.AgentRuntime.ExtensionsHub) ||
		s.AgentRuntime.PendingHooks.DialogOpen ||
		s.AgentRuntime.HookRunsModal.Open ||
		s.AgentRuntime.MemoryPreview.Open
}
