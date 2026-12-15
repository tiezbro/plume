// manager_migrate_test.go 回归验证欢迎页草稿池（"" / "_default"）转正过继为新正式会话时，
// 标签集合、已加载句柄（零销毁并同步 SetSessionID）与站点审批白名单均原子迁移无丢失。
package browser

import (
	"context"
	"sync/atomic"
	"testing"
)

type migrateSpyPage struct {
	sessionID  atomic.Value
	url, title string
	closed     atomic.Int32
}

func newMigrateSpyPage(sid, u, title string) *migrateSpyPage {
	p := &migrateSpyPage{url: u, title: title}
	p.sessionID.Store(sid)
	return p
}

func (p *migrateSpyPage) Load(_ context.Context, target ResolvedTarget) error {
	p.url = target.URL
	p.title = target.DisplayLabel
	return nil
}
func (p *migrateSpyPage) URL() string   { return p.url }
func (p *migrateSpyPage) Title() string { return p.title }
func (p *migrateSpyPage) IsLoading() bool {
	return false
}
func (p *migrateSpyPage) CanGoBack() bool    { return false }
func (p *migrateSpyPage) CanGoForward() bool { return false }
func (p *migrateSpyPage) SetAgentMode(bool)  {}
func (p *migrateSpyPage) SetSessionID(sid string) {
	p.sessionID.Store(sid)
}
func (p *migrateSpyPage) ReadSnapshot(_ context.Context, _ PageReadRequest) (PageSnapshot, error) {
	return PageSnapshot{URL: p.url, Title: p.title, Text: "GitHub Home Content", TotalChars: 19}, nil
}
func (p *migrateSpyPage) Act(_ context.Context, _ ActRequest) (ActOutcome, error) {
	return ActOutcome{OK: true}, nil
}
func (p *migrateSpyPage) SetViewport(_ context.Context, _ ViewportSpec) error { return nil }
func (p *migrateSpyPage) Screenshot(_ context.Context) (ScreenshotResult, error) {
	return ScreenshotResult{}, nil
}
func (p *migrateSpyPage) Close() { p.closed.Add(1) }

type migrateSpyDriver struct {
	pages []*migrateSpyPage
}

func (d *migrateSpyDriver) NewPage(_ context.Context, sessionID, _ string, target ResolvedTarget) (PageHandle, error) {
	p := newMigrateSpyPage(sessionID, target.URL, target.DisplayLabel)
	d.pages = append(d.pages, p)
	return p, nil
}

func TestManagerMigrateSessionTransfersTabsHandleAndApprovalsWithoutClosing(t *testing.T) {
	drv := &migrateSpyDriver{}
	mgr := NewManager(drv, NewSettingsStore(""))

	// 1. 欢迎页草稿（sessionID == ""）打开 GitHub 并授予站点审批。
	tab, _, err := mgr.OpenTab(context.Background(), "", ResolvedTarget{
		URL: "https://github.com/", DisplayLabel: "GitHub",
	}, true, false)
	if err != nil {
		t.Fatalf("草稿开页失败：%v", err)
	}
	mgr.ApproveOrigin("", "https://github.com")
	if len(drv.pages) != 1 {
		t.Fatalf("应仅创建 1 个句柄，实际 %d", len(drv.pages))
	}
	origHandle := drv.pages[0]

	// 2. 草稿转正过继到正式会话 sess-new-1。
	if !mgr.MigrateSession("", "sess-new-1") {
		t.Fatal("MigrateSession 应返回 true")
	}

	// 3. 断言旧草稿池已空、新正式会话完整承接原 tabID 与同一句柄（零 Close、零重建、sessionID 已同步）。
	if oldTabs := mgr.ListTabs(""); len(oldTabs) != 0 {
		t.Fatalf("过继后旧草稿池应清空，实际残余 %+v", oldTabs)
	}
	newTabs := mgr.ListTabs("sess-new-1")
	if len(newTabs) != 1 || newTabs[0].ID != tab.ID || newTabs[0].URL != "https://github.com/" || newTabs[0].SessionID != "sess-new-1" {
		t.Fatalf("新正式会话未完整承接草稿标签：got=%+v wantID=%q", newTabs, tab.ID)
	}
	if origHandle.closed.Load() != 0 {
		t.Fatalf("草稿过继严禁销毁已有页面句柄，closed=%d", origHandle.closed.Load())
	}
	if gotSID, _ := origHandle.sessionID.Load().(string); gotSID != "sess-new-1" {
		t.Fatalf("底层页面句柄 sessionID 应同步更新为 sess-new-1，实际 %q", gotSID)
	}
	if !mgr.IsOriginApproved("sess-new-1", "https://github.com") {
		t.Fatal("站点审批白名单应一并过继给新正式会话")
	}
	if mgr.IsOriginApproved("", "https://github.com") {
		t.Fatal("旧草稿池审批白名单应清理")
	}
}
