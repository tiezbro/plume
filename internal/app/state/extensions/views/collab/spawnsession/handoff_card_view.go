// handoff_card_view.go 实现 hand_off_to_session 移交卡片、已启动无框 24px 过程行回跳与工具错误行渲染。
package spawnsession

import (
	"encoding/json"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"plume/internal/ui/engines/pluginsurface"
	"plume/internal/ui/tokens/theme"
)

func buildHandOffToolCard(
	r ui.Reader[theme.Palette],
	v pluginsurface.View,
	ctx toolCardContext,
	cardKey string,
) {
	if ctx.Done && ctx.IsError {
		buildToolErrorRow(
			r,
			cardKey,
			textHandOffTitle,
			extractStreamedTitle(ctx.Input, ctx.Partial),
			firstNonEmpty(ctx.Result, ctx.Summary),
		)
		return
	}

	initDet := parseHandOffDetails(ctx)
	detSig := ui.NewSignal(initDet)
	streamingSig := ui.NewSignal(!ctx.Done || ctx.Pending)
	openErrSig := ui.NewSignal("")
	disposed := false

	var unsub func()
	if v.Subscribe != nil {
		unsub = v.Subscribe(func(topic string, payload json.RawMessage) {
			if disposed || strings.TrimSpace(topic) != topicCardUpdated {
				return
			}
			var incoming handOffToolDetails
			if !decodeJSON(payload, &incoming) {
				return
			}
			cur := detSig.Peek()
			incProp := strings.TrimSpace(incoming.ProposalID)
			incStarted := strings.TrimSpace(incoming.StartedSessionID)
			curProp := firstNonEmpty(cur.ProposalID, ctx.CallID)
			matched := (incProp != "" && curProp != "" && incProp == curProp) ||
				(incStarted != "" && cur.StartedSessionID != "" && incStarted == cur.StartedSessionID)
			if !matched {
				return
			}
			cur.Title = firstNonEmpty(incoming.Title, cur.Title)
			cur.StartedSessionID = firstNonEmpty(incoming.StartedSessionID, cur.StartedSessionID)
			cur.WorktreePath = firstNonEmpty(incoming.WorktreePath, cur.WorktreePath)
			cur.WorktreeBranch = firstNonEmpty(incoming.WorktreeBranch, cur.WorktreeBranch)
			cur.StartedStatus = strings.TrimSpace(incoming.StartedStatus)
			cur.ErrorText = strings.TrimSpace(incoming.ErrorText)
			detSig.Set(cur)
			streamingSig.Set(false)
		})
	}
	ui.OnCleanup(func() {
		disposed = true
		if unsub != nil {
			unsub()
		}
	})

	type handOffKey struct {
		streaming bool
		title     string
		startedID string
		running   bool
		failed    bool
	}

	ui.DynamicOn(func() handOffKey {
		det := detSig.Get()
		running, failed := inspectStartedStatus(det.StartedStatus)
		return handOffKey{
			streaming: streamingSig.Get(),
			title:     strings.TrimSpace(det.Title),
			startedID: strings.TrimSpace(det.StartedSessionID),
			running:   running,
			failed:    failed,
		}
	}, func(hk handOffKey) {
		if hk.streaming {
			title := firstNonEmpty(extractStreamedTitle(ctx.Input, ctx.Partial), hk.title)
			buildFlowRow(r, spawnFlowRowSpec{
				key:     cardKey + "-writing",
				verb:    textHandOffTitle,
				summary: title,
				running: true,
			})
			return
		}
		det := detSig.Peek()
		buildStartedSpawnRow(
			r, v, cardKey, textHandOffTitle, hk.title,
			hk.startedID, det.ProposalID, hk.running, hk.failed, openErrSig, &disposed,
		)
	})
}

func buildStartedSpawnRow(
	r ui.Reader[theme.Palette],
	v pluginsurface.View,
	cardKey string,
	verbFn func() string,
	title, targetID, proposalID string,
	running, failed bool,
	openErrSig *ui.Signal[string],
	disposed *bool,
) {
	targetID = strings.TrimSpace(targetID)
	title = strings.TrimSpace(title)
	var trailingFn func() string
	if failed {
		trailingFn = textCardFailed
	}
	labelFn := func() string {
		if failed {
			f := textCardFailed()
			if title != "" {
				return title + " · " + f
			}
			return f
		}
		if title != "" {
			return title
		}
		return verbFn()
	}

	var onClick func()
	if targetID != "" {
		onClick = func() {
			if disposed != nil && *disposed {
				return
			}
			openErrSig.Set("")
			invokeOpenSession(v, targetID, proposalID, func(msg string) {
				if disposed == nil || !*disposed {
					openErrSig.Set(msg)
				}
			})
		}
	}

	ui.Column().Style(s.AlignSelf(s.Start), s.MaxWidth(s.Percent(100)), s.Gap(theme.Space2)).Children(func() {
		buildFlowRow(r, spawnFlowRowSpec{
			key:            cardKey + "-started",
			verb:           verbFn,
			summary:        title,
			trailing:       trailingFn,
			trailingDanger: failed,
			running:        running,
			showChevron:    targetID != "",
			label:          labelFn,
			onClick:        onClick,
		})
		ui.Show(func() bool { return openErrSig.Get() != "" }, func() {
			ui.Text(openErrSig.Get).Style(
				s.FontSize(theme.FontCaption),
				s.TextColor(theme.ColorOf(r, func(cur theme.Palette) s.Color { return cur.Danger })),
			)
		})
	})
}

func buildToolErrorRow(r ui.Reader[theme.Palette], cardKey string, verbFn func() string, title, errText string) {
	errMsg := strings.TrimSpace(errText)
	if errMsg == "" {
		errMsg = textCardFailed()
	}
	buildFlowRow(r, spawnFlowRowSpec{
		key:            cardKey + "-err",
		verb:           verbFn,
		summary:        strings.TrimSpace(title),
		trailing:       func() string { return errMsg },
		trailingDanger: true,
	})
}

func inspectStartedStatus(raw string) (running, failed bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "running", "working", "active":
		return true, false
	case "failed", "error":
		return false, true
	default:
		return false, false
	}
}
