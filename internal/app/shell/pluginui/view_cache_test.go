// view_cache_test.go 验证宿主托管的原生视图快照缓存跨切页卸载重挂复用、窗口/代际隔离以及停用与关闭清空契约。
package pluginui

import (
	"testing"

	"github.com/wJiaaa/plume/pkg/pluginapi"

	"plume/internal/ui/engines/pluginsurface"
)

func TestManagerViewCacheReusesAcrossRemountAndClearsOnLifecycle(t *testing.T) {
	mgr := NewManager(ManagerConfig{})
	defer mgr.Close()

	nvCtx := NativeViewContext{
		PluginID:   "plume.ssh",
		Generation: "g1",
		SlotID:     "ssh",
		SurfaceID:  "ext:plume.ssh:ssh",
		Slot:       pluginapi.UISlotPage,
		WindowID:   "win-main",
		Shown:      true,
	}
	seq1, ok := mgr.EnsureNativeViewMounted(nvCtx)
	if !ok {
		t.Fatal("首次挂载原生视图应成功")
	}
	view1 := mgr.buildNativeView(nvCtx, seq1, nil, nil)
	if view1.Cache == nil {
		t.Fatal("Manager 构造的原生视图必须绑定宿主 ViewCache")
	}
	view1.Cache.Save("ssh-ws", "cached-snap-v1")

	// 模拟切页卸载后再重挂：相同 (PluginID, Generation, WindowID) 必须命中快照。
	if !mgr.ReleaseNativeViewMount(nvCtx.SurfaceID, seq1, "tab_switch") {
		t.Fatal("卸载首次挂载实例应成功")
	}
	seq2, ok := mgr.EnsureNativeViewMounted(nvCtx)
	if !ok {
		t.Fatal("重挂原生视图应成功")
	}
	view2 := mgr.buildNativeView(nvCtx, seq2, nil, nil)
	got, found := view2.Cache.Load("ssh-ws")
	if !found || got != "cached-snap-v1" {
		t.Fatalf("切页重挂后应命中宿主快照缓存，got=%v found=%v", got, found)
	}

	// 不同窗口与不同代际必须严格隔离，绝不串用。
	otherWin := mgr.bindViewCache("plume.ssh", "g1", "win-secondary")
	if _, hit := otherWin.Load("ssh-ws"); hit {
		t.Fatal("不同 WindowID 不得共享同一快照缓存")
	}
	otherGen := mgr.bindViewCache("plume.ssh", "g2", "win-main")
	if _, hit := otherGen.Load("ssh-ws"); hit {
		t.Fatal("不同插件 Generation 不得命中旧代际快照")
	}

	// 其他插件的快照不受 ClearNativeMounts / UnmountPlugin 误伤。
	otherPlugin := mgr.bindViewCache("plume.pull-requests", "g1", "win-main")
	otherPlugin.Save("pr-ws", "pr-snap")

	mgr.ClearNativeMounts("plume.ssh", 0, 0)
	if _, hit := view2.Cache.Load("ssh-ws"); hit {
		t.Fatal("ClearNativeMounts 后必须清空该插件的视图快照缓存")
	}
	if val, hit := otherPlugin.Load("pr-ws"); !hit || val != "pr-snap" {
		t.Fatalf("清理 plume.ssh 不得误伤其他插件快照，got=%v hit=%v", val, hit)
	}

	mgr.UnmountPlugin("plume.pull-requests", UnmountAllMountSeq)
	if _, hit := otherPlugin.Load("pr-ws"); hit {
		t.Fatal("UnmountPlugin 后必须清空该插件的视图快照缓存")
	}

	// Close 后缓存清空且拒绝写入。
	otherPlugin.Save("pr-ws", "before-close")
	mgr.Close()
	if _, hit := otherPlugin.Load("pr-ws"); hit {
		t.Fatal("Manager.Close 后必须清空全部快照缓存")
	}
	otherPlugin.Save("pr-ws", "after-close")
	if _, hit := otherPlugin.Load("pr-ws"); hit {
		t.Fatal("Manager.Close 后不得再写入快照缓存")
	}

	// 核验独立的内存测试缓存也能正常读写删。
	mem := pluginsurface.NewMemoryViewCache()
	mem.Save("k", 42)
	if v, ok := mem.Load("k"); !ok || v != 42 {
		t.Fatalf("NewMemoryViewCache 读回失败: v=%v ok=%v", v, ok)
	}
	mem.Save("k", nil)
	if _, ok := mem.Load("k"); ok {
		t.Fatal("写入 nil 应删除对应缓存键")
	}
}
