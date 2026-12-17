// draft.go 维护按挂载隔离的表单草稿身份、字段编辑序列状态机、权威回显协调、安全字段清零与脏态复位逻辑。
package pluginsurface

import (
	"github.com/egoist/mygo/ui"

	"github.com/wJiaaa/plume/pkg/uischema"
)

type surfaceIdentity struct {
	owner      string
	generation string
	surfaceID  string
	sessionID  string
	docID      string
}

func surfaceIdentityOf(surf Surface) surfaceIdentity {
	return surfaceIdentity{
		owner:      surf.Owner,
		generation: surf.Generation,
		surfaceID:  surf.SurfaceID,
		sessionID:  surf.SessionID,
		docID:      surf.Document.ID,
	}
}

type draftIdentity struct {
	owner      string
	generation string
	surfaceID  string
	sessionID  string
	docID      string
	mountID    string
}

func draftIdentityFor(surf Surface, mountID string) draftIdentity {
	return draftIdentity{
		owner:      surf.Owner,
		generation: surf.Generation,
		surfaceID:  surf.SurfaceID,
		sessionID:  surf.SessionID,
		docID:      surf.Document.ID,
		mountID:    mountID,
	}
}

func (d draftIdentity) surface() surfaceIdentity {
	return surfaceIdentity{
		owner:      d.owner,
		generation: d.generation,
		surfaceID:  d.surfaceID,
		sessionID:  d.sessionID,
		docID:      d.docID,
	}
}

type draftFieldKey struct {
	id   string
	kind uischema.NodeKind
}

type draftField struct {
	key           draftFieldKey
	secret        bool
	textSig       *ui.Signal[string]
	boolSig       *ui.Signal[bool]
	errSig        *ui.Signal[string]
	publishedText string
	publishedBool bool
	editSeq       uint64
	submittedRev  uint64
	submittedSeq  uint64
	submittedText string
	submittedBool bool
	hasSubmitted  bool
	dirty         bool
	composingFn   func() bool
	composingFlag bool
}

type submittedFieldSnapshot struct {
	editSeq uint64
	textVal string
	boolVal bool
}

type draftState struct {
	id              draftIdentity
	revision        uint64
	subDialogID     string
	fields          map[draftFieldKey]*draftField
	dirtyRev        *ui.Signal[uint64]
	validationError *ui.Signal[string]
}

func newDraftState(id draftIdentity, surf Surface) *draftState {
	subID := ""
	if surf.Document.SubDialog != nil {
		subID = surf.Document.SubDialog.ID
	}
	d := &draftState{
		id:              id,
		revision:        surf.Revision,
		subDialogID:     subID,
		fields:          make(map[draftFieldKey]*draftField),
		dirtyRev:        ui.NewSignal(uint64(0)),
		validationError: ui.NewSignal(""),
	}
	initDraftNodes(d, surf.Document.Nodes)
	if surf.Document.SubDialog != nil {
		initDraftNodes(d, surf.Document.SubDialog.Nodes)
	}
	return d
}

func newDraftField(n uischema.Node) *draftField {
	f := &draftField{
		key:    draftFieldKey{id: n.ID, kind: n.Kind},
		secret: n.Secret,
		errSig: ui.NewSignal(""),
	}
	if n.Kind == uischema.NodeToggle {
		v, _ := n.BoolValue()
		f.publishedBool = v
		f.boolSig = ui.NewSignal(v)
		return f
	}
	v, _ := n.StringValue()
	f.publishedText = v
	f.textSig = ui.NewSignal(v)
	return f
}

func initDraftNodes(d *draftState, nodes []uischema.Node) {
	for _, n := range nodes {
		if isDraftFieldKind(n.Kind) {
			k := draftFieldKey{id: n.ID, kind: n.Kind}
			d.fields[k] = newDraftField(n)
		}
		if len(n.Children) > 0 {
			initDraftNodes(d, n.Children)
		}
	}
}

func isDraftFieldKind(k uischema.NodeKind) bool {
	switch k {
	case uischema.NodeInput, uischema.NodeShortcut, uischema.NodeToggle, uischema.NodeSelect:
		return true
	default:
		return false
	}
}

func (f *draftField) isComposing() bool {
	if f == nil {
		return false
	}
	return f.composingFlag || (f.composingFn != nil && f.composingFn())
}

func (f *draftField) bindComposing(fn func() bool) {
	if f != nil {
		f.composingFn = fn
	}
}

func (f *draftField) unbindComposing() {
	if f != nil {
		f.composingFn = nil
	}
}

func (f *draftField) clearError() {
	if f != nil && f.errSig != nil && f.errSig.Peek() != "" {
		f.errSig.Set("")
	}
}

func (f *draftField) wipeSecret() {
	if f == nil || !f.secret {
		return
	}
	// 安全凭据字段仅在控件存活期内短暂驻留，成功、重置或卸载时立即清零。
	if f.textSig != nil && f.textSig.Peek() != "" {
		f.textSig.Set("")
	}
	f.publishedText = ""
	f.clearPendingSubmission()
	f.dirty = false
}

func (f *draftField) clearPendingSubmission() {
	if f == nil {
		return
	}
	f.hasSubmitted = false
	f.submittedRev = 0
	f.submittedSeq = 0
	f.submittedText = ""
	f.submittedBool = false
}

func (st *State) ensureDraft(surf Surface, mountID string) *draftState {
	if st == nil {
		return newDraftState(draftIdentityFor(surf, mountID), surf)
	}
	if st.drafts == nil {
		st.drafts = make(map[draftIdentity]*draftState)
	}
	id := draftIdentityFor(surf, mountID)
	if existing := st.drafts[id]; existing != nil {
		return existing
	}
	d := newDraftState(id, surf)
	st.drafts[id] = d
	return d
}

func (st *State) removeDraft(id draftIdentity) {
	if st == nil || st.drafts == nil {
		return
	}
	if d := st.drafts[id]; d != nil {
		d.wipeSecrets()
		delete(st.drafts, id)
	}
}

func (d *draftState) bumpDirty() {
	if d != nil && d.dirtyRev != nil {
		d.dirtyRev.Set(d.dirtyRev.Peek() + 1)
	}
}

func (d *draftState) wipeSecrets() {
	if d == nil {
		return
	}
	for _, f := range d.fields {
		f.wipeSecret()
	}
}

func (d *draftState) fieldFor(n uischema.Node) *draftField {
	if d == nil {
		return newDraftField(n)
	}
	if d.fields == nil {
		d.fields = make(map[draftFieldKey]*draftField)
	}
	k := draftFieldKey{id: n.ID, kind: n.Kind}
	if f := d.fields[k]; f != nil {
		return f
	}
	f := newDraftField(n)
	d.fields[k] = f
	return f
}

func (d *draftState) textSignal(n uischema.Node) *ui.Signal[string] {
	return d.fieldFor(n).textSig
}

func (d *draftState) boolSignal(n uischema.Node) *ui.Signal[bool] {
	return d.fieldFor(n).boolSig
}

func (d *draftState) selectSignal(n uischema.Node) *ui.Signal[string] {
	return d.fieldFor(n).textSig
}

func (d *draftState) errorSignal(k draftFieldKey) *ui.Signal[string] {
	if d == nil {
		return nil
	}
	if f := d.fields[k]; f != nil {
		return f.errSig
	}
	return nil
}

func (d *draftState) markFieldEdited(k draftFieldKey) {
	if d == nil {
		return
	}
	if f := d.fields[k]; f != nil {
		f.editSeq++
		f.dirty = true
		f.clearError()
	}
	if d.validationError != nil && d.validationError.Peek() != "" {
		d.validationError.Set("")
	}
	d.bumpDirty()
}

func (d *draftState) clearAllErrors() {
	if d == nil {
		return
	}
	for _, f := range d.fields {
		f.clearError()
	}
	if d.validationError != nil && d.validationError.Peek() != "" {
		d.validationError.Set("")
	}
}

func (d *draftState) setFieldError(k draftFieldKey, msg string) {
	if d == nil {
		return
	}
	if f := d.fields[k]; f != nil && f.errSig != nil {
		f.errSig.Set(msg)
	}
}

func (d *draftState) syncFromSurface(surf Surface) {
	if d == nil {
		return
	}
	d.revision = surf.Revision
	nextSubID := ""
	if surf.Document.SubDialog != nil {
		nextSubID = surf.Document.SubDialog.ID
	}
	if nextSubID != d.subDialogID {
		d.subDialogID = nextSubID
		d.clearAllErrors()
	}
	if d.fields == nil {
		d.fields = make(map[draftFieldKey]*draftField)
	}
	seen := make(map[draftFieldKey]uischema.Node)
	collectFieldNodes(surf.Document.Nodes, seen)
	if surf.Document.SubDialog != nil {
		collectFieldNodes(surf.Document.SubDialog.Nodes, seen)
	}

	dirtyChanged := false
	for k, n := range seen {
		f := d.fields[k]
		if f == nil {
			d.fields[k] = newDraftField(n)
			continue
		}
		f.secret = n.Secret
		if k.kind == uischema.NodeToggle {
			pub, _ := n.BoolValue()
			f.publishedBool = pub
			if f.hasSubmitted && f.editSeq == f.submittedSeq && pub == f.submittedBool {
				// 权威回显命中最近一次提交的精确编辑序列与提交值，清除脏标记。
				f.dirty = false
				f.clearPendingSubmission()
				f.clearError()
				dirtyChanged = true
			}
			if !f.dirty && f.boolSig != nil && f.boolSig.Peek() != pub {
				f.boolSig.Set(pub)
			}
			continue
		}
		pub, _ := n.StringValue()
		f.publishedText = pub
		if f.hasSubmitted && f.editSeq == f.submittedSeq && pub == f.submittedText {
			// 权威回显命中最近一次提交的精确编辑序列与提交值，清除脏标记并立即清零安全字段。
			f.dirty = false
			f.clearPendingSubmission()
			f.clearError()
			dirtyChanged = true
			if f.secret && f.textSig != nil && f.textSig.Peek() != "" {
				f.textSig.Set("")
			}
		}
		// 仅干净且未处于 IME 预编辑态的字段跟随发布值；脏字段与预编辑保持本地值。
		if !f.dirty && !f.isComposing() && f.textSig != nil && f.textSig.Peek() != pub {
			f.textSig.Set(pub)
		}
	}

	for k, f := range d.fields {
		if _, ok := seen[k]; !ok {
			f.wipeSecret()
			delete(d.fields, k)
			dirtyChanged = true
		}
	}
	if dirtyChanged {
		d.bumpDirty()
	}
}

func (d *draftState) recordSubmission(revision uint64, captured map[draftFieldKey]submittedFieldSnapshot) {
	if d == nil || revision == 0 || len(captured) == 0 {
		return
	}
	for k, snap := range captured {
		f := d.fields[k]
		if f == nil {
			continue
		}
		f.submittedRev = revision
		f.submittedSeq = snap.editSeq
		f.submittedText = snap.textVal
		f.submittedBool = snap.boolVal
		f.hasSubmitted = true
	}
}

func (d *draftState) revertSubmission(revision uint64, captured map[draftFieldKey]submittedFieldSnapshot) {
	if d == nil || revision == 0 || len(captured) == 0 {
		return
	}
	for k, snap := range captured {
		f := d.fields[k]
		if f == nil || !f.hasSubmitted || f.submittedRev != revision || f.submittedSeq != snap.editSeq {
			continue
		}
		f.clearPendingSubmission()
	}
}

// AckActionResult 在主 UI 线程消费宿主动作派发的真实业务回执，按完整表面身份与提交修订号协调全部匹配挂载草稿。
// 成功时仅清除 editSeq 仍与该次提交一致的字段脏标记，并立即清零 Secret 凭据输入与明文副本；
// 若期间用户继续编辑或本次提交失败，均立即清空旧 submittedText 明文副本与待确认标记，保留当前草稿脏态。
func (st *State) AckActionResult(owner, generation, surfaceID, sessionID, docID string, revision uint64, success bool) {
	if st == nil || revision == 0 || len(st.drafts) == 0 {
		return
	}
	target := surfaceIdentity{
		owner:      owner,
		generation: generation,
		surfaceID:  surfaceID,
		sessionID:  sessionID,
		docID:      docID,
	}
	for id, d := range st.drafts {
		if id.surface() != target || d == nil {
			continue
		}
		d.ackRevision(revision, success)
	}
}

func (d *draftState) ackRevision(revision uint64, success bool) {
	if d == nil || revision == 0 {
		return
	}
	dirtyChanged := false
	for k, f := range d.fields {
		if f == nil || !f.hasSubmitted || f.submittedRev != revision {
			continue
		}
		subSeq := f.submittedSeq
		subText := f.submittedText
		subBool := f.submittedBool
		// 无论成功、失败或期间继续编辑，先清空待确认态与 submittedText 明文副本，杜绝安全凭据滞留。
		f.clearPendingSubmission()
		if !success {
			continue
		}
		// 仅清除编辑序列仍与本次成功回执一致的字段；提交后继续编辑的字段保留脏态与本地值。
		if f.editSeq != subSeq {
			continue
		}
		if f.dirty {
			f.dirty = false
			dirtyChanged = true
		}
		f.clearError()
		if f.secret {
			if f.textSig != nil && f.textSig.Peek() != "" {
				f.textSig.Set("")
				dirtyChanged = true
			}
			f.publishedText = ""
		} else if k.kind == uischema.NodeToggle {
			f.publishedBool = subBool
		} else {
			f.publishedText = subText
		}
	}
	if dirtyChanged {
		d.bumpDirty()
	}
}

func collectFieldNodes(nodes []uischema.Node, out map[draftFieldKey]uischema.Node) {
	for _, n := range nodes {
		if isDraftFieldKind(n.Kind) {
			out[draftFieldKey{id: n.ID, kind: n.Kind}] = n
		}
		if len(n.Children) > 0 {
			collectFieldNodes(n.Children, out)
		}
	}
}

// draftIsDirty 递归检查本地草稿态是否存在未确认修改（同时订阅 dirtyRev 与字段信号，确保保存栏响应式显隐）。
func draftIsDirty(nodes []uischema.Node, draft *draftState) bool {
	if draft == nil {
		return false
	}
	if draft.dirtyRev != nil {
		_ = draft.dirtyRev.Get()
	}
	return draftNodesDirty(nodes, draft)
}

func draftNodesDirty(nodes []uischema.Node, draft *draftState) bool {
	for _, n := range nodes {
		if isDraftFieldKind(n.Kind) {
			k := draftFieldKey{id: n.ID, kind: n.Kind}
			if f := draft.fields[k]; f != nil {
				if n.Kind == uischema.NodeToggle {
					cur := f.publishedBool
					if f.boolSig != nil {
						cur = f.boolSig.Get()
					}
					if f.dirty || cur != f.publishedBool {
						return true
					}
				} else {
					cur := f.publishedText
					if f.textSig != nil {
						cur = f.textSig.Get()
					}
					if f.dirty || cur != f.publishedText {
						return true
					}
				}
			}
		}
		if len(n.Children) > 0 && draftNodesDirty(n.Children, draft) {
			return true
		}
	}
	return false
}

// resetDraftToDoc 将本地草稿态原地还原为文档快照发布值，清除脏标记、待确认提交态、安全输入值与校验错误。
func resetDraftToDoc(nodes []uischema.Node, draft *draftState) {
	if draft == nil {
		return
	}
	if draft.fields == nil {
		draft.fields = make(map[draftFieldKey]*draftField)
	}
	resetDraftNodes(nodes, draft)
	draft.clearAllErrors()
	draft.bumpDirty()
}

func resetDraftNodes(nodes []uischema.Node, draft *draftState) {
	for _, n := range nodes {
		if isDraftFieldKind(n.Kind) {
			k := draftFieldKey{id: n.ID, kind: n.Kind}
			f := draft.fields[k]
			if f == nil {
				draft.fields[k] = newDraftField(n)
			} else {
				f.secret = n.Secret
				f.dirty = false
				f.clearPendingSubmission()
				if n.Kind == uischema.NodeToggle {
					orig, _ := n.BoolValue()
					f.publishedBool = orig
					if f.boolSig != nil {
						f.boolSig.Set(orig)
					} else {
						f.boolSig = ui.NewSignal(orig)
					}
				} else {
					orig, _ := n.StringValue()
					if n.Secret {
						orig = ""
					}
					f.publishedText = orig
					if f.textSig != nil {
						f.textSig.Set(orig)
					} else {
						f.textSig = ui.NewSignal(orig)
					}
				}
			}
		}
		if len(n.Children) > 0 {
			resetDraftNodes(n.Children, draft)
		}
	}
}
