// settings_commands.go 承载设置页「Agent 能力 / 命令」分组的宿主接线、异步扫描刷新、文件打开与废纸篓移除。
package dialog

import (
	"errors"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	commandsview "plume/internal/app/settings/commands"
	"plume/internal/app/settings/storage"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
)

func (a *view) commandsState() *commandsview.State {
	return a.host.commandsState()
}

func (a *view) deactivateCommandsSettings() {
	a.app.Settings.SettingsCommandsActive = false
	if a.host != nil && a.host.commands != nil {
		a.host.commands.ResetOverlays()
	}
}

func (a *view) switchSettingsSection(id state.SettingsSectionID) {
	a.app.Settings.SettingsSection = id
	if a.app.Settings.SettingsScroll != nil {
		a.app.Settings.SettingsScroll.ScrollTo(0, 0)
	}
	a.app.Settings.ColorPickerKey = ""
	a.app.Settings.StorageDatePickerOpen = false
	if id != state.SecDefaultModels {
		a.deactivateDefaultModelsSettings()
	}
	if id != state.SecCommands {
		a.deactivateCommandsSettings()
	}
	if id != state.SecPersonalization {
		a.deactivatePersonalizationSettings()
	}
	if id != state.SecMotion {
		a.deactivateMotionSettings()
	}
	if id != state.SecReading {
		a.deactivateReadingSettings()
	}
	if id == state.SecStorage {
		storage.RefreshStorageInfo(a.app)
	}
	a.app.SyncSettingsSignals()
	a.app.Signals.Notify(kit.DomainSettings, kit.DomainOverlays)
}

func (a *view) openCommandsSettings() {
	st := a.commandsState()
	st.ResetOverlays()
	a.app.Settings.SettingsCommandsActive = false
	st.Notify()
	a.app.OpenSettings(state.SecCommands)
}

func (a *view) commandsSettingsProjects() []commandsview.ProjectChoice {
	if len(a.app.Projects) == 0 {
		return nil
	}
	raw := make([]commandsview.ProjectChoice, 0, len(a.app.Projects))
	for _, proj := range a.app.Projects {
		abs := commands.IsAbsoluteProject(proj.Path)
		if abs == "" {
			continue
		}
		raw = append(raw, commandsview.ProjectChoice{
			Path: abs,
			Name: proj.Name,
		})
	}
	return commandsview.DeduplicateProjects(raw)
}

func (a *view) commandsSettingsActiveCWD() string {
	return commands.IsAbsoluteProject(a.commandsState().ActiveCWD(a.commandsSettingsProjects()))
}

func (a *view) commandsSettingsHost(m locales.Messages) commandsview.Host {
	entries := kit.BuiltinCommandEntries(m)
	builtins := make([]commandsview.BuiltinItem, 0, len(entries))
	for _, entry := range entries {
		builtins = append(builtins, commandsview.BuiltinItem{
			Name:         entry.Name,
			Description:  entry.Description,
			ArgumentHint: entry.ArgumentHint,
		})
	}
	return commandsview.Host{
		Projects:       a.commandsSettingsProjects,
		Builtins:       builtins,
		DataDir:        a.app.DataDir,
		Reduced:        a.app.ReduceMotion(),
		OnRefresh:      func() { a.startCommandsRefresh(commandsRefreshOptions{force: true, notifyInline: true}) },
		OnScopeChanged: func(_ string) { a.startCommandsRefresh(commandsRefreshOptions{force: true, notifyInline: true}) },
		OnOpenPath:     func(path string) { a.openCommandFile(path) },
		OnOpenFolder:   func(scope commands.Scope, cwd string) { a.openCommandFolder(scope, cwd, m) },
		OnCreate:       func(name string, scope commands.Scope, cwd string) { a.createCommandFromSettings(name, scope, cwd, m) },
		OnRemove:       func(cmd commands.DiskCommand, cwd string) { a.removeCommandFromSettings(cmd, cwd, m) },
	}
}

func (a *view) buildCommandsSettingsPage(m locales.Messages) {
	st := a.commandsState()
	host := a.commandsSettingsHost(m)
	if !a.app.Settings.SettingsOpen {
		commandsview.BuildPage(m, st, host)
		return
	}
	if a.app.Settings.SettingsSection == state.SecCommands {
		cwd := commands.IsAbsoluteProject(st.ActiveCWD(a.commandsSettingsProjects()))
		key := a.app.DataDir + "\x00" + cwd
		if !a.app.Settings.SettingsCommandsActive || (!st.Loading && st.LoadedKey != key) {
			a.app.Settings.SettingsCommandsActive = true
			// 因为此处位于视图构建体内，同步兜底路径不得写信号以免触发 OwnedWrites。
			a.startCommandsRefresh(commandsRefreshOptions{force: true, notifyInline: false})
		}
	}
	commandsview.BuildPage(m, st, host)
}

func (a *view) buildCommandsSettingsOverlays() {
	c := ui.Current()
	type overlayKey struct {
		on  bool
		loc string
	}
	active := ui.NewMemo(func() overlayKey {
		_ = a.app.Signals.Watch(kit.DomainSettings)
		_ = a.app.Signals.Watch(kit.DomainOverlays)
		return overlayKey{
			on:  a.app.Settings.SettingsOpen && a.app.Settings.SettingsSection == state.SecCommands,
			loc: c.Locale(),
		}
	})
	ui.DynamicOn(active.Get, func(k overlayKey) {
		if !k.on {
			return
		}
		m := locales.In(k.loc)
		commandsview.BuildOverlays(m, a.commandsState(), a.commandsSettingsHost(m))
	})
}

type commandsRefreshOptions struct {
	force        bool
	notifyInline bool
}

func (a *view) refreshSettingsCommands(force bool) {
	a.startCommandsRefresh(commandsRefreshOptions{force: force, notifyInline: true})
}

func (a *view) startCommandsRefresh(opts commandsRefreshOptions) {
	st := a.commandsState()
	cwd := a.commandsSettingsActiveCWD()
	dataDir := a.app.DataDir
	key := dataDir + "\x00" + cwd
	if !opts.force && st.Loaded && st.LoadedKey == key {
		return
	}
	st.Dir = commands.PersonalDir(dataDir)
	st.ProjectDir = commands.ProjectDir(cwd)
	// 因为扫盘在后台协程异步执行，切换项目期间保留旧的 Result/Loaded/LoadedKey 直到 apply 原子替换，
	// 避免过渡帧清空列表引发空态卡片卸载与下方「内置」区块跳动闪烁；重名校验由 LoadedKey 匹配守卫隔离旧结果。
	st.LoadGen++
	gen := st.LoadGen
	st.Loading = true
	update := a.app.RT.DispatchFn()

	apply := func(res commands.LoadResult, notify bool) {
		if st.LoadGen != gen {
			return
		}
		if a.commandsSettingsActiveCWD() != cwd {
			st.Loading = false
			if a.app.Settings.SettingsOpen && a.app.Settings.SettingsSection == state.SecCommands {
				a.startCommandsRefresh(commandsRefreshOptions{force: true, notifyInline: notify})
			}
			return
		}
		st.Result = res
		st.Dir = commands.PersonalDir(dataDir)
		st.ProjectDir = commands.ProjectDir(cwd)
		st.Loaded = true
		st.Loading = false
		st.LoadedKey = key
		if notify {
			st.Notify()
		}
	}
	if update == nil {
		apply(commands.LoadForWorkspace(dataDir, cwd), opts.notifyInline)
		return
	}
	go func() {
		res := commands.LoadForWorkspace(dataDir, cwd)
		update(func() { apply(res, true) })
	}()
}

func (a *view) openCommandFile(path string) {
	var err error
	if a.app.Host.OpenCommandFileFn != nil {
		err = a.app.Host.OpenCommandFileFn(path)
	} else if ed, ok := kit.PreferredEditorFor(a.app.Prefs.PreferredEditor); ok {
		err = kit.OpenPathInEditor(ed, path, 0)
	} else {
		err = a.app.Host.OpenLocalPathChecked(path)
	}
	if err != nil {
		a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
	}
}

func (a *view) openCommandFolder(scope commands.Scope, cwd string, m locales.Messages) {
	dir, err := commands.EnsureFolder(a.app.DataDir, cwd, scope)
	if err != nil {
		msg := err.Error()
		if errors.Is(err, commands.ErrScopeNeedsProject) {
			msg = m.CmdScopeNeedsProject()
		}
		a.app.PushToast(ui.Toast{Title: msg, Type: "error"})
		return
	}
	if err := a.app.Host.OpenLocalPathChecked(dir); err != nil {
		a.app.PushToast(ui.Toast{Title: err.Error(), Type: "error"})
	}
}

func commandCreateErrorText(err error, name string, m locales.Messages) string {
	switch {
	case errors.Is(err, commands.ErrInvalidName):
		return m.CmdNameInvalid()
	case errors.Is(err, commands.ErrAlreadyExists):
		return m.CmdNameTaken(name)
	case errors.Is(err, commands.ErrScopeNeedsProject):
		return m.CmdScopeNeedsProject()
	default:
		return err.Error()
	}
}

func (a *view) createCommandFromSettings(name string, scope commands.Scope, cwd string, m locales.Messages) {
	st := a.commandsState()
	st.CreateBusy = true
	st.CreateError = ""
	st.Notify()
	dataDir := a.app.DataDir
	tpl := m.CmdTemplate(name)
	update := a.app.RT.DispatchFn()

	finish := func(file string, err error) {
		if err != nil {
			st.CreateError = commandCreateErrorText(err, name, m)
			st.CreateBusy = false
			st.Notify()
			return
		}
		st.Creating = false
		st.CreateBusy = false
		st.CreateName = ""
		st.CreateError = ""
		a.openCommandFile(file)
		if scope == commands.ScopeUser {
			st.ShownProject = ""
		}
		if a.host.InvalidateAutocompleteCaches != nil {
			a.host.InvalidateAutocompleteCaches()
		}
		a.refreshSettingsCommands(true)
		st.Notify()
	}
	if update == nil {
		file, err := commands.CreateFile(dataDir, cwd, scope, name, tpl)
		finish(file, err)
		return
	}
	go func() {
		file, err := commands.CreateFile(dataDir, cwd, scope, name, tpl)
		update(func() { finish(file, err) })
	}()
}

func (a *view) removeCommandFromSettings(cmd commands.DiskCommand, cwd string, m locales.Messages) {
	st := a.commandsState()
	st.SetPending(cmd.Path, true)
	dataDir := a.app.DataDir
	update := a.app.RT.DispatchFn()
	trashFn := a.app.Host.TrashPathFn
	if trashFn == nil {
		trashFn = mygo.Shell.TrashItem
	}

	run := func() (notLoaded bool, err error) {
		loaded := commands.LoadForWorkspace(dataDir, commands.IsAbsoluteProject(cwd))
		if !commands.KnownPaths(loaded)[cmd.Path] {
			return true, nil
		}
		return false, trashFn(cmd.Path)
	}
	finish := func(notLoaded bool, err error) {
		if notLoaded {
			a.app.PushToast(ui.Toast{Title: m.CmdDeleteFailed(m.CmdNotALoadedCommand()), Type: "error"})
		} else if err != nil {
			a.app.PushToast(ui.Toast{Title: m.CmdDeleteFailed(err.Error()), Type: "error"})
		}
		st.SetPending(cmd.Path, false)
		if a.host.InvalidateAutocompleteCaches != nil {
			a.host.InvalidateAutocompleteCaches()
		}
		a.refreshSettingsCommands(true)
		st.Notify()
	}
	if update == nil {
		notLoaded, err := run()
		finish(notLoaded, err)
		return
	}
	go func() {
		notLoaded, err := run()
		update(func() { finish(notLoaded, err) })
	}()
}
