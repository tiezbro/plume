// settings_commands.go 承载设置页「Agent 能力 / 命令」分组的宿主接线、异步扫描刷新、文件打开与废纸篓移除。
package dialog

import (
	"errors"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	commandsview "plume/internal/app/settings/commands"
	memset "plume/internal/app/settings/dialog/memory"
	"plume/internal/app/state"
	"plume/internal/app/state/kit"
	"plume/internal/core/commands"
	"plume/internal/infra/locales"
)

func (a *view) commandsState() *commandsview.State {
	return a.host.commandsState()
}

func (a *view) deactivateCommandsSettings() {
	a.settings.SettingsCommandsActive = false
	if a.host != nil && a.host.commands != nil {
		a.host.commands.ResetOverlays()
	}
}

func (a *view) switchSettingsSection(id state.SettingsSectionID) {
	a.settings.SettingsSection = id
	if a.settings.SettingsScroll != nil {
		a.settings.SettingsScroll.ScrollTo(0, 0)
	}
	a.settings.ColorPickerKey = ""
	a.settings.StorageDatePickerOpen = false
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
		a.refreshStorageInfo()
	}
	a.syncSettingsSignals()
	a.signals.Notify(kit.DomainSettings, kit.DomainOverlays)
}

func (a *view) openCommandsSettings() {
	st := a.commandsState()
	st.ResetOverlays()
	a.settings.SettingsCommandsActive = false
	st.Notify()
	a.openSettings(state.SecCommands)
}

func (a *view) commandsSettingsProjects() []commandsview.ProjectChoice {
	if len(a.projects()) == 0 {
		return nil
	}
	raw := make([]commandsview.ProjectChoice, 0, len(a.projects()))
	for _, proj := range a.projects() {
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
		DataDir:        *a.dataDir,
		Reduced:        a.reduceMotion(),
		OnRefresh:      func() { a.refreshSettingsCommands(true) },
		OnScopeChanged: func(_ string) { a.refreshSettingsCommands(true) },
		OnOpenPath:     func(path string) { a.openCommandFile(path) },
		OnOpenFolder:   func(scope commands.Scope, cwd string) { a.openCommandFolder(scope, cwd, m) },
		OnCreate:       func(name string, scope commands.Scope, cwd string) { a.createCommandFromSettings(name, scope, cwd, m) },
		OnRemove:       func(cmd commands.DiskCommand, cwd string) { a.removeCommandFromSettings(cmd, cwd, m) },
	}
}

func (a *view) buildCommandsSettingsPage(m locales.Messages) {
	st := a.commandsState()
	host := a.commandsSettingsHost(m)
	if !a.settings.SettingsOpen {
		commandsview.BuildPage(m, st, host)
		return
	}
	if a.settings.SettingsSection == state.SecCommands {
		cwd := commands.IsAbsoluteProject(st.ActiveCWD(a.commandsSettingsProjects()))
		key := *a.dataDir + "\x00" + cwd
		if !a.settings.SettingsCommandsActive || (!st.Loading && st.LoadedKey != key) {
			a.settings.SettingsCommandsActive = true
			a.refreshSettingsCommands(true)
		}
	}
	commandsview.BuildPage(m, st, host)
	a.buildCommandDiagnosticsExtras(st, host)
}

func (a *view) buildCommandDiagnosticsExtras(st *commandsview.State, _ commandsview.Host) {
	if a.rt == nil || a.rt.Ext == nil || a.rt.Ext.ExtBundle == nil || a.rt.Ext.ExtBundle.Commands == nil {
		return
	}
	memset.BuildCommandDiagnosticsSection(memset.CommandDiagnosticsHost{
		Manager:    a.rt.Ext.ExtBundle.Commands,
		AppDataDir: *a.dataDir,
		WorkspaceDir: func() string {
			_ = st.WatchRev()
			_ = a.signals.Watch(kit.DomainSettings)
			return strings.TrimSpace(a.commandsSettingsActiveCWD())
		},
		OnOpenDir: func(dir string) {
			a.openLocalPath(dir)
		},
	})
}

func (a *view) buildCommandsSettingsOverlays() {
	c := ui.Current()
	type overlayKey struct {
		on  bool
		loc string
	}
	active := ui.NewMemo(func() overlayKey {
		_ = a.signals.Watch(kit.DomainSettings)
		_ = a.signals.Watch(kit.DomainOverlays)
		return overlayKey{
			on:  a.settings.SettingsOpen && a.settings.SettingsSection == state.SecCommands,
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

func (a *view) refreshSettingsCommands(force bool) {
	st := a.commandsState()
	cwd := a.commandsSettingsActiveCWD()
	dataDir := *a.dataDir
	key := dataDir + "\x00" + cwd
	if !force && st.Loaded && st.LoadedKey == key {
		return
	}
	st.Dir = commands.PersonalDir(dataDir)
	st.ProjectDir = commands.ProjectDir(cwd)
	if st.LoadedKey != key {
		st.Result = commands.LoadResult{}
		st.Loaded = false
		st.LoadedKey = ""
	}
	st.LoadGen++
	gen := st.LoadGen
	st.Loading = true
	update := a.rt.DispatchFn()

	apply := func(res commands.LoadResult, notify bool) {
		if st.LoadGen != gen {
			return
		}
		if a.commandsSettingsActiveCWD() != cwd {
			st.Loading = false
			if a.settings.SettingsOpen && a.settings.SettingsSection == state.SecCommands {
				a.refreshSettingsCommands(true)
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
		apply(commands.LoadForWorkspace(dataDir, cwd), false)
		return
	}
	go func() {
		res := commands.LoadForWorkspace(dataDir, cwd)
		update(func() { apply(res, true) })
	}()
}

func (a *view) openCommandFile(path string) {
	var err error
	if a.appHost.OpenCommandFileFn != nil {
		err = a.appHost.OpenCommandFileFn(path)
	} else if ed, ok := kit.PreferredEditorFor(a.prefs.PreferredEditor); ok {
		err = kit.OpenPathInEditor(ed, path, 0)
	} else {
		err = a.appHost.OpenLocalPathChecked(path)
	}
	if err != nil {
		a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
	}
}

func (a *view) openCommandFolder(scope commands.Scope, cwd string, m locales.Messages) {
	dir, err := commands.EnsureFolder(*a.dataDir, cwd, scope)
	if err != nil {
		msg := err.Error()
		if errors.Is(err, commands.ErrScopeNeedsProject) {
			msg = m.CmdScopeNeedsProject()
		}
		a.pushToast(ui.Toast{Title: msg, Type: "error"})
		return
	}
	if err := a.appHost.OpenLocalPathChecked(dir); err != nil {
		a.pushToast(ui.Toast{Title: err.Error(), Type: "error"})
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
	dataDir := *a.dataDir
	tpl := m.CmdTemplate(name)
	update := a.rt.DispatchFn()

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
	dataDir := *a.dataDir
	update := a.rt.DispatchFn()
	trashFn := a.appHost.TrashPathFn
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
			a.pushToast(ui.Toast{Title: m.CmdDeleteFailed(m.CmdNotALoadedCommand()), Type: "error"})
		} else if err != nil {
			a.pushToast(ui.Toast{Title: m.CmdDeleteFailed(err.Error()), Type: "error"})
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
