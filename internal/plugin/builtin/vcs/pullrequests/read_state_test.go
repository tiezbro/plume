package pullrequests

import (
	"testing"
	"time"

	"plume/internal/plugin/builtin/vcs/pullrequests/forge"
)

func TestReadStatePersistsAcrossReloadAndReopensOnUpdate(t *testing.T) {
	dir := t.TempDir()
	baseTime := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	pr := forge.PRSummary{
		AccountID:    "acc-1",
		RepoFullName: "org/repo",
		Number:       42,
		Title:        "Add compare selector",
		UpdatedAt:    baseTime,
		HeadSHA:      "abc111",
		CommentCount: 1,
		Groups:       []forge.PRGroup{forge.GroupWaitingReview},
	}

	rs := NewReadState(dir)
	if !rs.IsUnread(pr) {
		t.Fatal("首次未查看的 PR 应为未读态")
	}
	if err := rs.MarkRead(pr); err != nil {
		t.Fatalf("MarkRead 失败: %v", err)
	}
	if rs.IsUnread(pr) {
		t.Fatal("MarkRead 后同版本 PR 不应再为未读")
	}

	// 模拟应用重启重新加载磁盘文件：已读态应持久保持。
	reloaded := NewReadState(dir)
	if reloaded.IsUnread(pr) {
		t.Fatal("重启重载后已读 PR 不应重新变回未读")
	}

	// 收到新提交或新评论后，签名改变应重新变为未读。
	prUpdated := pr
	prUpdated.HeadSHA = "def222"
	prUpdated.CommentCount = 2
	if !reloaded.IsUnread(prUpdated) {
		t.Fatal("PR 出现新提交/评论后应重新恢复未读小点")
	}

	// Prune 应移除已不在最新列表中的历史 PR 键。
	if err := reloaded.Prune(map[string]bool{}); err != nil {
		t.Fatalf("Prune 失败: %v", err)
	}
	afterPrune := NewReadState(dir)
	if !afterPrune.IsUnread(pr) {
		t.Fatal("Prune 清理后旧键不应残留在磁盘")
	}
}
