// chat_message_footer_locale_test.go 验证消息底部未完成待办续跑提示在中文与英文语言下正确切换且英文态零中文残留。
package transcript

import (
	"encoding/json"
	"testing"
	"unicode"

	"plume/internal/app/state"
	"plume/internal/core/agent/workflow"
	"plume/internal/infra/locales"
)

func TestResumeIncompleteTodosLocaleRoundTrip(t *testing.T) {
	det, err := json.Marshal(workflow.TodoDetails{
		Todos: []workflow.TodoItem{
			{ID: "1", Content: "Done step", Status: workflow.TodoCompleted},
			{ID: "2", Content: "Pending step A", Status: workflow.TodoPending},
			{ID: "3", Content: "Pending step B", Status: workflow.TodoInProgress},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	sv := &state.SessionView{
		Id: "sess-footer-locale",
		Messages: []*state.ChatMessage{
			{
				Id:   1,
				Done: true,
				ToolCalls: []*state.ToolCallEntry{
					{Id: "tc-1", Name: "todo_write", Done: true, Details: det},
				},
			},
		},
	}
	last := sv.Messages[0]

	zh := locales.In("zh-Hans")
	en := locales.In("en")
	gotZh := resumeNoteForStoppedTurn(zh, sv, last, false, false)
	if gotZh != zh.ResumeIncompleteTodos(2) {
		t.Fatalf("中文态未完成待办提示不符：got=%q want=%q", gotZh, zh.ResumeIncompleteTodos(2))
	}
	gotEn := resumeNoteForStoppedTurn(en, sv, last, false, false)
	if gotEn != en.ResumeIncompleteTodos(2) {
		t.Fatalf("英文态未完成待办提示不符：got=%q want=%q", gotEn, en.ResumeIncompleteTodos(2))
	}
	for _, r := range gotEn {
		if unicode.Is(unicode.Han, r) {
			t.Fatalf("英文态未完成待办提示残留中文字符: %q", gotEn)
		}
	}
	if gotBack := resumeNoteForStoppedTurn(zh, sv, last, false, false); gotBack != zh.ResumeIncompleteTodos(2) {
		t.Fatalf("切回中文后未完成待办提示未恢复：got=%q", gotBack)
	}
}
