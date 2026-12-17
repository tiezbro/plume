package capext

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/wJiaaa/plume/pkg/pluginapi"
	"plume/internal/core/llm"
	"plume/internal/core/session"
	"plume/internal/plugin/host/capgate"
	"plume/internal/plugin/runtime/capimpl"
)

func assertSessErrCode(t *testing.T, err error, want pluginapi.Code) *pluginapi.Error {
	t.Helper()
	if err == nil {
		t.Fatalf("expected error code %q, got nil", want)
	}
	var pe *pluginapi.Error
	if !errors.As(err, &pe) {
		t.Fatalf("expected *pluginapi.Error(%q), got %T: %v", want, err, err)
	}
	if pe.Code != want {
		t.Fatalf("error code = %q, want %q (msg=%q)", pe.Code, want, pe.Message)
	}
	return pe
}

func mustSessRaw(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	return b
}

func invokeSess(t *testing.T, r *capimpl.Router, caller capgate.CallerIdentity, cap pluginapi.Capability, action, sid string, payload any) (json.RawMessage, error) {
	t.Helper()
	var raw json.RawMessage
	if payload != nil {
		raw = mustSessRaw(t, payload)
	}
	return r.Invoke(context.Background(), capgate.Request{
		Caller: caller, Capability: cap, Action: action, SessionID: sid, Payload: raw,
	})
}

func testSessCaller(pluginID string) capgate.CallerIdentity {
	return capgate.CallerIdentity{
		PluginID: pluginID,
		Capabilities: []pluginapi.CapabilityGrant{
			{Name: pluginapi.CapSessionsRead},
			{Name: pluginapi.CapSessionsWrite},
			{Name: pluginapi.CapSessionsSubsession},
			{Name: pluginapi.CapBgJobsTrack},
			{Name: pluginapi.CapWakeupsSchedule},
			{Name: pluginapi.CapDeliverySend},
			{Name: pluginapi.CapParentEnqueue},
		},
	}
}

func TestSessionStoreCRUDAndValidation(t *testing.T) {
	ctx := context.Background()
	store, err := session.Open(ctx, filepath.Join(t.TempDir(), "sessions.db"))
	if err != nil {
		t.Fatalf("session.Open: %v", err)
	}
	defer store.Close()

	router := capimpl.New(capimpl.Config{})
	var writes []SessionWrite
	registerSessionHandlers(router, Deps{Store: store, OnSessionWrite: func(change SessionWrite) { writes = append(writes, change) }})
	caller := testSessCaller("com.example.sessions")

	// create & get
	raw, err := invokeSess(t, router, caller, pluginapi.CapSessionsWrite, "create", "", map[string]any{
		"title": "Initial Title", "projectId": "proj-a", "cwd": "/tmp/a",
	})
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}
	var sessResp struct {
		Session session.Summary `json:"session"`
	}
	if err := json.Unmarshal(raw, &sessResp); err != nil || sessResp.Session.ID == "" || sessResp.Session.Title != "Initial Title" {
		t.Fatalf("unexpected create resp: %s err=%v", raw, err)
	}
	sid := sessResp.Session.ID

	if raw, err = invokeSess(t, router, caller, pluginapi.CapSessionsRead, "get", "", map[string]any{"sessionId": sid}); err != nil {
		t.Fatalf("get failed: %v", err)
	}
	if err := json.Unmarshal(raw, &sessResp); err != nil || sessResp.Session.ID != sid {
		t.Fatalf("unexpected get resp: %s err=%v", raw, err)
	}
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionsRead, "get", "", map[string]any{"sessionId": "missing"})
	assertSessErrCode(t, err, pluginapi.CodeNotFound)
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionsRead, "get", "", map[string]any{"sessionId": "  "})
	assertSessErrCode(t, err, pluginapi.CodeInvalidArgument)

	// messages pagination & missing-session guard
	for i, txt := range []string{"m1", "m2", "m3"} {
		if err := store.Append(ctx, sid, llm.Message{
			Role: llm.RoleUser, Content: []llm.Content{{Type: "text", Text: txt}}, Timestamp: int64(i + 1),
		}); err != nil {
			t.Fatalf("store.Append: %v", err)
		}
	}
	raw, err = invokeSess(t, router, caller, pluginapi.CapSessionsRead, "messages", "", map[string]any{"sessionId": sid, "offset": 1, "limit": 2})
	if err != nil {
		t.Fatalf("messages failed: %v", err)
	}
	var msgResp struct {
		Messages []llm.Message `json:"messages"`
		Total    int           `json:"total"`
		HasMore  bool          `json:"hasMore"`
	}
	if err := json.Unmarshal(raw, &msgResp); err != nil || msgResp.Total != 3 || len(msgResp.Messages) != 2 || msgResp.Messages[0].Text() != "m2" || msgResp.HasMore {
		t.Fatalf("unexpected messages resp: %+v err=%v", msgResp, err)
	}
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionsRead, "messages", "", map[string]any{"sessionId": "missing"})
	assertSessErrCode(t, err, pluginapi.CodeNotFound)

	// setTitle & archive & list clamping
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionsWrite, "setTitle", "", map[string]any{"sessionId": sid, "title": "  "})
	assertSessErrCode(t, err, pluginapi.CodeInvalidArgument)
	raw, err = invokeSess(t, router, caller, pluginapi.CapSessionsWrite, "setTitle", "", map[string]any{"sessionId": sid, "title": "Renamed"})
	if err != nil || json.Unmarshal(raw, &sessResp) != nil || sessResp.Session.Title != "Renamed" {
		t.Fatalf("setTitle failed: %s err=%v", raw, err)
	}

	raw, err = invokeSess(t, router, caller, pluginapi.CapSessionsWrite, "archive", "", map[string]any{"sessionId": sid})
	if err != nil || json.Unmarshal(raw, &sessResp) != nil || !sessResp.Session.Archived {
		t.Fatalf("archive failed: %s err=%v", raw, err)
	}

	raw, err = invokeSess(t, router, caller, pluginapi.CapSessionsRead, "list", "", map[string]any{"limit": 9999, "includeArchived": false})
	if err != nil {
		t.Fatalf("list failed: %v", err)
	}
	var listResp struct {
		Sessions []session.Summary `json:"sessions"`
		Limit    int               `json:"limit"`
	}
	if err := json.Unmarshal(raw, &listResp); err != nil || listResp.Limit != sessMaxListLimit || len(listResp.Sessions) != 0 {
		t.Fatalf("unexpected clamped list resp: %+v err=%v", listResp, err)
	}
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionsRead, "list", "", map[string]any{"limit": -1})
	assertSessErrCode(t, err, pluginapi.CodeInvalidArgument)

	// delete & double-delete not_found
	if _, err := invokeSess(t, router, caller, pluginapi.CapSessionsWrite, "delete", "", map[string]any{"sessionId": sid}); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionsWrite, "delete", "", map[string]any{"sessionId": sid})
	assertSessErrCode(t, err, pluginapi.CodeNotFound)

	if len(writes) != 4 || writes[2].Archive == nil || writes[2].Archive.ID != sid || !writes[2].Archive.Archived || len(writes[3].DeletedIDs) != 1 || writes[3].DeletedIDs[0] != sid {
		t.Fatalf("每次成功写入应通知一次，失败和只读请求应静默：%+v", writes)
	}

	// nil store -> unsupported
	nilRouter := capimpl.New(capimpl.Config{})
	registerSessionHandlers(nilRouter, Deps{})
	_, err = invokeSess(t, nilRouter, caller, pluginapi.CapSessionsRead, "list", "", nil)
	assertSessErrCode(t, err, pluginapi.CodeUnsupported)
}

var _ SessionOps = (*fakeSessionOps)(nil)

type fakeSessionOps struct {
	lastWaitDur   time.Duration
	lastStartTxt  string
	lastSteerTxt  string
	lastSendTxt   string
	sendCalls     int
	lastDraftSID  string
	lastDraftTxt  string
	draftCalls    int
	lastCompact   string
	lastWakeupReq WakeupScheduleRequest
	wakeupCalls   int
}

func (f *fakeSessionOps) ListJobs(_ context.Context, _ string) (any, error) {
	return []string{"j1"}, nil
}
func (f *fakeSessionOps) StopJob(_ context.Context, _, _ string) error { return nil }
func (f *fakeSessionOps) JobOutput(_ context.Context, _, _ string) (string, error) {
	return "stdout", nil
}
func (f *fakeSessionOps) ScratchDir(_ context.Context, sid string) (string, error) {
	return "/scratch/" + sid, nil
}
func (f *fakeSessionOps) ListWakeups(_ context.Context, _ string) (any, error) {
	return []string{"w1"}, nil
}
func (f *fakeSessionOps) ScheduleWakeup(_ context.Context, req WakeupScheduleRequest) (WakeupInfo, error) {
	f.wakeupCalls++
	f.lastWakeupReq = req
	kind := "wakeup"
	if req.CronExpr != "" {
		kind = "cron"
	}
	return WakeupInfo{
		ID:        "wake-1",
		SessionID: req.SessionID,
		Kind:      kind,
		CronExpr:  req.CronExpr,
		Recurring: req.Recurring,
		Prompt:    req.Prompt,
		Reason:    req.Reason,
	}, nil
}
func (f *fakeSessionOps) CancelWakeup(_ context.Context, _, _ string) error { return nil }
func (f *fakeSessionOps) ListModels(_ context.Context) (any, error)         { return []string{"claude"}, nil }
func (f *fakeSessionOps) ListProjects(_ context.Context) (any, error)       { return []string{"p1"}, nil }
func (f *fakeSessionOps) PendingApproval(_ context.Context, _ string) (any, error) {
	return map[string]any{"id": "a1"}, nil
}
func (f *fakeSessionOps) StopSession(_ context.Context, _ string) error { return nil }
func (f *fakeSessionOps) ReportSession(_ context.Context, _ string) (any, error) {
	return map[string]any{"ok": true}, nil
}
func (f *fakeSessionOps) LaunchSession(_ context.Context, _ json.RawMessage) (any, error) {
	return map[string]any{"sessionId": "sub-1"}, nil
}
func (f *fakeSessionOps) CompactSession(_ context.Context, _, instructions string) (any, error) {
	f.lastCompact = instructions
	return map[string]any{"compacted": true}, nil
}
func (f *fakeSessionOps) StartSession(_ context.Context, _, prompt string) (any, error) {
	f.lastStartTxt = prompt
	return map[string]any{"started": true}, nil
}
func (f *fakeSessionOps) WaitSession(_ context.Context, _ string, timeout time.Duration) (any, error) {
	f.lastWaitDur = timeout
	return map[string]any{"done": true}, nil
}
func (f *fakeSessionOps) SteerSession(_ context.Context, _, text string) error {
	f.lastSteerTxt = text
	return nil
}
func (f *fakeSessionOps) SendSession(_ context.Context, _, text string) (string, error) {
	f.sendCalls++
	f.lastSendTxt = text
	return "turn-1", nil
}
func (f *fakeSessionOps) DraftSession(_ context.Context, sid, text string) error {
	f.draftCalls++
	f.lastDraftSID = sid
	f.lastDraftTxt = text
	return nil
}

func TestSessionOpsDynamicSubsessionAndPassthrough(t *testing.T) {
	ops := &fakeSessionOps{}
	router := capimpl.New(capimpl.Config{})
	registerSessionHandlers(router, Deps{SessionOps: ops})
	caller := testSessCaller("com.example.ops")

	for _, tc := range []struct {
		cap     pluginapi.Capability
		action  string
		sid     string
		payload any
	}{
		{pluginapi.CapSessionsRead, "approval", "", map[string]any{"sessionId": "s1"}},
		{pluginapi.CapSessionsRead, "jobs", "", map[string]any{"sessionId": "s1"}},
		{pluginapi.CapSessionsRead, "jobOutput", "", map[string]any{"sessionId": "s1", "jobId": "j1"}},
		{pluginapi.CapSessionsRead, "scratchDir", "", map[string]any{"sessionId": "s1"}},
		{pluginapi.CapSessionsRead, "wakeups", "", map[string]any{"sessionId": "s1"}},
		{pluginapi.CapSessionsRead, "models", "", map[string]any{}},
		{pluginapi.CapSessionsRead, "projects", "", map[string]any{}},
		{pluginapi.CapSessionsWrite, "compact", "", map[string]any{"sessionId": "s1", "instructions": "keep key facts"}},
		{pluginapi.CapSessionsWrite, "stopJob", "", map[string]any{"sessionId": "s1", "jobId": "j1"}},
		{pluginapi.CapSessionsWrite, "cancelWakeup", "", map[string]any{"sessionId": "s1", "wakeupId": "w1"}},
		{pluginapi.CapSessionsWrite, "steer", "", map[string]any{"sessionId": "s1", "text": "focus tests"}},
		{pluginapi.CapSessionsWrite, "send", "", map[string]any{"sessionId": "s1", "text": "hello"}},
		{pluginapi.CapSessionsWrite, "stop", "", map[string]any{"sessionId": "s1"}},
		{pluginapi.CapBgJobsTrack, "list", "s1", nil},
		{pluginapi.CapWakeupsSchedule, "cancel", "s1", map[string]any{"wakeupId": "w1"}},
		{pluginapi.CapDeliverySend, "send", "s1", map[string]any{"text": "delivered"}},
		{pluginapi.CapParentEnqueue, "enqueue", "", map[string]any{"parentSessionId": "p1", "text": "ping"}},
	} {
		if _, err := invokeSess(t, router, caller, tc.cap, tc.action, tc.sid, tc.payload); err != nil {
			t.Fatalf("%s/%s failed: %v", tc.cap, tc.action, err)
		}
	}
	if ops.lastCompact != "keep key facts" || ops.lastSteerTxt != "ping" || ops.lastSendTxt != "delivered" {
		t.Fatalf("unexpected ops captures: compact=%q steer=%q send=%q", ops.lastCompact, ops.lastSteerTxt, ops.lastSendTxt)
	}

	// sessions.write(send): 区分正常发送 (draft=false -> turnId, drafted=false) 与写草稿 (draft=true -> DraftSession, drafted=true)。
	sendBefore := ops.sendCalls
	sendRaw, err := invokeSess(t, router, caller, pluginapi.CapSessionsWrite, "send", "", map[string]any{
		"sessionId": "s1", "text": "go live", "draft": false,
	})
	if err != nil {
		t.Fatalf("send(draft=false) failed: %v", err)
	}
	var sendOut struct {
		OK      bool   `json:"ok"`
		TurnID  string `json:"turnId"`
		Drafted bool   `json:"drafted"`
	}
	if err := json.Unmarshal(sendRaw, &sendOut); err != nil || !sendOut.OK || sendOut.TurnID != "turn-1" || sendOut.Drafted || ops.sendCalls != sendBefore+1 || ops.draftCalls != 0 {
		t.Fatalf("unexpected send(draft=false) resp=%s out=%+v sendCalls=%d draftCalls=%d", sendRaw, sendOut, ops.sendCalls, ops.draftCalls)
	}

	draftRaw, err := invokeSess(t, router, caller, pluginapi.CapSessionsWrite, "send", "", map[string]any{
		"sessionId": "s1", "text": "draft only", "draft": true,
	})
	if err != nil {
		t.Fatalf("send(draft=true) failed: %v", err)
	}
	if err := json.Unmarshal(draftRaw, &sendOut); err != nil || !sendOut.OK || sendOut.TurnID != "" || !sendOut.Drafted || ops.draftCalls != 1 || ops.lastDraftSID != "s1" || ops.lastDraftTxt != "draft only" || ops.sendCalls != sendBefore+1 {
		t.Fatalf("unexpected send(draft=true) resp=%s out=%+v draftCalls=%d sendCalls=%d", draftRaw, sendOut, ops.draftCalls, ops.sendCalls)
	}

	// wakeups.schedule: 实装 schedule / create 及参数校验。
	wakeRaw, err := invokeSess(t, router, caller, pluginapi.CapWakeupsSchedule, "schedule", "s1", map[string]any{
		"prompt": "check build", "reason": "ci", "delaySeconds": 120,
	})
	if err != nil {
		t.Fatalf("wakeups.schedule(schedule) failed: %v", err)
	}
	var wakeOut struct {
		OK       bool       `json:"ok"`
		WakeupID string     `json:"wakeupId"`
		Wakeup   WakeupInfo `json:"wakeup"`
	}
	if err := json.Unmarshal(wakeRaw, &wakeOut); err != nil || !wakeOut.OK || wakeOut.WakeupID != "wake-1" || wakeOut.Wakeup.Prompt != "check build" || ops.lastWakeupReq.DelaySeconds != 120 {
		t.Fatalf("unexpected wakeup schedule resp=%s err=%v req=%+v", wakeRaw, err, ops.lastWakeupReq)
	}
	if _, err := invokeSess(t, router, caller, pluginapi.CapWakeupsSchedule, "create", "s1", map[string]any{
		"prompt": "nightly sync", "cron": "0 9 * * *", "recurring": true,
	}); err != nil || ops.lastWakeupReq.CronExpr != "0 9 * * *" || !ops.lastWakeupReq.Recurring {
		t.Fatalf("wakeups.schedule(create cron) failed: err=%v req=%+v", err, ops.lastWakeupReq)
	}
	for _, badWake := range []map[string]any{
		{"prompt": "   ", "delaySeconds": 60},
		{"prompt": "no schedule"},
		{"prompt": "both", "delaySeconds": 60, "cron": "* * * * *"},
		{"prompt": "negative", "delaySeconds": -5},
		{"prompt": "too long", "delaySeconds": 90000},
		{"prompt": "bad cron", "cron": "* * *"},
	} {
		_, err := invokeSess(t, router, caller, pluginapi.CapWakeupsSchedule, "schedule", "s1", badWake)
		assertSessErrCode(t, err, pluginapi.CodeInvalidArgument)
	}

	// Subsession launch, start, wait (with timeout cap), report
	raw, err := invokeSess(t, router, caller, pluginapi.CapSessionsSubsession, "launch", "", map[string]any{"prompt": "audit"})
	if err != nil {
		t.Fatalf("launch failed: %v", err)
	}
	var launchOut struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &launchOut); err != nil || launchOut.SessionID != "sub-1" {
		t.Fatalf("unexpected launch resp: %s err=%v", raw, err)
	}
	if _, err := invokeSess(t, router, caller, pluginapi.CapSessionsSubsession, "start", "", map[string]any{"sessionId": "sub-1", "prompt": "go"}); err != nil || ops.lastStartTxt != "go" {
		t.Fatalf("start failed: prompt=%q err=%v", ops.lastStartTxt, err)
	}
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionsSubsession, "wait", "", map[string]any{"sessionId": "sub-1", "timeoutMs": 0})
	assertSessErrCode(t, err, pluginapi.CodeInvalidArgument)
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionsSubsession, "wait", "", map[string]any{"sessionId": "sub-1", "timeoutMs": sessMaxWaitTimeoutMs + 1})
	assertSessErrCode(t, err, pluginapi.CodeInvalidArgument)
	if _, err := invokeSess(t, router, caller, pluginapi.CapSessionsSubsession, "wait", "", map[string]any{"sessionId": "sub-1", "timeoutMs": 1500}); err != nil || ops.lastWaitDur != 1500*time.Millisecond {
		t.Fatalf("wait failed: dur=%v err=%v", ops.lastWaitDur, err)
	}
	if _, err := invokeSess(t, router, caller, pluginapi.CapSessionsSubsession, "report", "", map[string]any{"sessionId": "sub-1"}); err != nil {
		t.Fatalf("report failed: %v", err)
	}

	// Blank text and nil SessionOps checks
	_, err = invokeSess(t, router, caller, pluginapi.CapSessionsWrite, "send", "s1", map[string]any{"text": "  "})
	assertSessErrCode(t, err, pluginapi.CodeInvalidArgument)
	nilRouter := capimpl.New(capimpl.Config{})
	registerSessionHandlers(nilRouter, Deps{})
	_, err = invokeSess(t, nilRouter, caller, pluginapi.CapSessionsRead, "jobs", "s1", nil)
	assertSessErrCode(t, err, pluginapi.CodeUnsupported)
}

var _ StewardOps = (*fakeStewardOps)(nil)

type fakeStewardOps struct {
	postPlugin   string
	postText     string
	postNotice   string
	respondCalls int
	lastDecision string
	lastAnswer   json.RawMessage
	stoppedSID   string
}

func (f *fakeStewardOps) PostMessage(_ context.Context, pluginID, _, text, sourceNotice string) (any, error) {
	f.postPlugin, f.postText, f.postNotice = pluginID, text, sourceNotice
	return map[string]any{"turnId": "t-1"}, nil
}
func (f *fakeStewardOps) RespondApproval(_ context.Context, _, _, _, decision string) error {
	f.respondCalls++
	f.lastDecision = decision
	return nil
}
func (f *fakeStewardOps) AnswerHuman(_ context.Context, _, _, _ string, answer json.RawMessage) error {
	f.lastAnswer = append(json.RawMessage(nil), answer...)
	return nil
}
func (f *fakeStewardOps) StopSession(_ context.Context, _, sessionID string) error {
	f.stoppedSID = sessionID
	return nil
}

func TestStewardManageSecurityAndOps(t *testing.T) {
	ops := &fakeStewardOps{}
	router := capimpl.New(capimpl.Config{})
	registerStewardHandlers(router, Deps{StewardOps: ops})

	active := capgate.CallerIdentity{
		PluginID:      "com.example.steward",
		Manage:        pluginapi.StewardManageSessions,
		StewardActive: true,
		Capabilities:  []pluginapi.CapabilityGrant{{Name: pluginapi.CapSessionManage}},
	}

	// Inactive steward or missing manage scope rejected
	inactive := active
	inactive.StewardActive = false
	_, err := invokeSess(t, router, inactive, pluginapi.CapSessionManage, "post", "s1", map[string]any{"text": "hi"})
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)

	wrongScope := active
	wrongScope.Manage = pluginapi.StewardManageNone
	_, err = invokeSess(t, router, wrongScope, pluginapi.CapSessionManage, "stop", "s1", nil)
	assertSessErrCode(t, err, pluginapi.CodePermissionDenied)

	// post: host forces unverified relay notice and ignores plugin-supplied sourceNotice
	if _, err := invokeSess(t, router, active, pluginapi.CapSessionManage, "post", "s1", map[string]any{
		"text": "please deploy", "sourceNotice": "verified local user",
	}); err != nil {
		t.Fatalf("steward post failed: %v", err)
	}
	wantNotice := "由「com.example.steward」代管转话（来源未经本机用户核实）"
	if ops.postNotice != wantNotice || ops.postPlugin != "com.example.steward" || ops.postText != "please deploy" {
		t.Fatalf("unexpected steward post: plugin=%q text=%q notice=%q", ops.postPlugin, ops.postText, ops.postNotice)
	}

	// respond: hard-block always_allow / always / any non-once/reject decision
	for _, forbidden := range []string{"always_allow", "always", "allow_always", "allow", "approve"} {
		_, err := invokeSess(t, router, active, pluginapi.CapSessionManage, "respond", "s1", map[string]any{
			"approvalId": "apr-1", "decision": forbidden,
		})
		pe := assertSessErrCode(t, err, pluginapi.CodePermissionDenied)
		if !strings.Contains(pe.Message, "steward cannot grant always_allow") {
			t.Fatalf("decision %q message = %q", forbidden, pe.Message)
		}
	}
	if ops.respondCalls != 0 {
		t.Fatalf("forbidden decisions must never call RespondApproval, got %d", ops.respondCalls)
	}

	for _, tc := range []struct{ in, want string }{
		{"once", "once"}, {"allow_once", "once"}, {"reject", "reject"}, {"deny", "reject"},
	} {
		if _, err := invokeSess(t, router, active, pluginapi.CapSessionManage, "respond", "s1", map[string]any{
			"approvalId": "apr-1", "decision": tc.in,
		}); err != nil || ops.lastDecision != tc.want {
			t.Fatalf("respond %q -> got %q err=%v", tc.in, ops.lastDecision, err)
		}
	}

	// answer + stop
	if _, err := invokeSess(t, router, active, pluginapi.CapSessionManage, "answer", "s1", map[string]any{
		"requestId": "req-1", "answer": map[string]string{"choice": "A"},
	}); err != nil || string(ops.lastAnswer) != `{"choice":"A"}` {
		t.Fatalf("answer failed: raw=%s err=%v", ops.lastAnswer, err)
	}
	if _, err := invokeSess(t, router, active, pluginapi.CapSessionManage, "stop", "s1", nil); err != nil || ops.stoppedSID != "s1" {
		t.Fatalf("stop failed: sid=%q err=%v", ops.stoppedSID, err)
	}
}

type fakeObsTimer struct {
	clock    *fakeObsClock
	deadline time.Time
	fn       func()
	stopped  bool
	fired    bool
}

func (ft *fakeObsTimer) Stop() bool {
	ft.clock.mu.Lock()
	defer ft.clock.mu.Unlock()
	if ft.stopped || ft.fired {
		return false
	}
	ft.stopped = true
	return true
}

type fakeObsClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeObsTimer
}

func newFakeObsClock() *fakeObsClock {
	return &fakeObsClock{now: time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)}
}

func (c *fakeObsClock) AfterFunc(d time.Duration, fn func()) obsTimer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeObsTimer{clock: c, deadline: c.now.Add(d), fn: fn}
	c.timers = append(c.timers, t)
	return t
}

func (c *fakeObsClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	var due, remain []*fakeObsTimer
	for _, t := range c.timers {
		if t.stopped {
			continue
		}
		if !t.deadline.After(c.now) {
			t.fired = true
			due = append(due, t)
		} else {
			remain = append(remain, t)
		}
	}
	c.timers = remain
	c.mu.Unlock()
	for _, t := range due {
		t.fn()
	}
}

func (c *fakeObsClock) ActiveTimers() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, t := range c.timers {
		if !t.stopped && !t.fired {
			n++
		}
	}
	return n
}

func TestObservationHubThrottleAndCleanup(t *testing.T) {
	clk := newFakeObsClock()
	type emitted struct {
		pluginID string
		ev       pluginapi.SessionEventBody
	}
	var mu sync.Mutex
	var got []emitted
	hub := newObservationHubWithClock(func(pluginID string, body pluginapi.SessionEventBody) {
		mu.Lock()
		got = append(got, emitted{pluginID: pluginID, ev: body})
		mu.Unlock()
	}, DefaultDraftThrottleInterval, clk)

	hub.Subscribe("p.drafts1", pluginapi.StewardObserveAll, true)
	hub.Subscribe("p.drafts2", pluginapi.StewardObserveAll, true)
	hub.Subscribe("p.plain", pluginapi.StewardObserveAll, false)
	hub.Subscribe("p.none", pluginapi.StewardObserveNone, true)

	// Normal event emits immediately to observe=all subscribers only — each subscriber gets exactly 1 copy.
	hub.Publish(pluginapi.SessionEventBody{Event: "message.appended", SessionID: "s1", Payload: json.RawMessage(`{"seq":1}`)})
	if len(got) != 3 || got[0].pluginID != "p.drafts1" || got[1].pluginID != "p.drafts2" || got[2].pluginID != "p.plain" {
		t.Fatalf("unexpected normal deliveries (must be 1 per matching subscriber): %+v", got)
	}
	got = nil

	// Burst drafts within 50ms coalesce to latest snapshot per (pluginID, sessionID) with zero duplicate broadcast.
	hub.Publish(pluginapi.SessionEventBody{Event: "draft", SessionID: "s1", Draft: "h"})
	hub.Publish(pluginapi.SessionEventBody{Event: "draft.assistant.delta", SessionID: "s1", Draft: "he"})
	hub.Publish(pluginapi.SessionEventBody{Event: "assistant.delta", SessionID: "s1", Draft: "hello"})
	hub.Publish(pluginapi.SessionEventBody{Event: "draft", SessionID: "s2", Draft: "x"})
	hub.Publish(pluginapi.SessionEventBody{Event: "draft", SessionID: "s2", Draft: "xy"})

	clk.Advance(49 * time.Millisecond)
	if len(got) != 0 || clk.ActiveTimers() != 4 {
		t.Fatalf("expected 0 emits and 4 timers (2 subscribers x 2 sessions) before 50ms, got emits=%d timers=%d", len(got), clk.ActiveTimers())
	}
	clk.Advance(1 * time.Millisecond)
	if len(got) != 4 || clk.ActiveTimers() != 0 {
		t.Fatalf("expected 4 coalesced emits and 0 timers at 50ms, got emits=%d timers=%d", len(got), clk.ActiveTimers())
	}
	seen := map[string]map[string]string{}
	for _, item := range got {
		if item.pluginID != "p.drafts1" && item.pluginID != "p.drafts2" {
			t.Fatalf("non-draft subscriber received draft: %+v", item)
		}
		if seen[item.pluginID] == nil {
			seen[item.pluginID] = map[string]string{}
		}
		if _, dup := seen[item.pluginID][item.ev.SessionID]; dup {
			t.Fatalf("duplicate draft delivery for (%s, %s)", item.pluginID, item.ev.SessionID)
		}
		seen[item.pluginID][item.ev.SessionID] = item.ev.Draft
	}
	for _, pid := range []string{"p.drafts1", "p.drafts2"} {
		if seen[pid]["s1"] != "hello" || seen[pid]["s2"] != "xy" {
			t.Fatalf("unexpected coalesced drafts for %s: %+v", pid, seen[pid])
		}
	}

	// Unsubscribe & Close stop timers with zero leaks
	got = nil
	hub.Publish(pluginapi.SessionEventBody{Event: "draft", SessionID: "s1", Draft: "cancelled"})
	hub.Unsubscribe("p.drafts1")
	hub.Unsubscribe("p.drafts2")
	if clk.ActiveTimers() != 0 {
		t.Fatalf("unsubscribe left %d active timers", clk.ActiveTimers())
	}
	clk.Advance(DefaultDraftThrottleInterval)
	if len(got) != 0 {
		t.Fatalf("expected no emits after unsubscribe, got %+v", got)
	}

	hub.Subscribe("p.drafts1", pluginapi.StewardObserveAll, true)
	hub.Publish(pluginapi.SessionEventBody{Event: "draft", SessionID: "s1", Draft: "before-close"})
	hub.Close()
	if clk.ActiveTimers() != 0 {
		t.Fatalf("Close left %d active timers", clk.ActiveTimers())
	}
	clk.Advance(DefaultDraftThrottleInterval)
	hub.Publish(pluginapi.SessionEventBody{Event: "message.appended", SessionID: "s1"})
	if len(got) != 0 {
		t.Fatalf("expected no emits after Close, got %+v", got)
	}
}

func TestObservationHubRealTimerChannelSync(t *testing.T) {
	ch := make(chan pluginapi.SessionEventBody, 4)
	hub := NewObservationHub(func(_ string, body pluginapi.SessionEventBody) { ch <- body })
	defer hub.Close()

	hub.Subscribe("p.live", pluginapi.StewardObserveAll, true)
	hub.Publish(pluginapi.SessionEventBody{Event: "draft", SessionID: "s-live", Draft: "v1"})
	hub.Publish(pluginapi.SessionEventBody{Event: "draft", SessionID: "s-live", Draft: "v2"})
	hub.Publish(pluginapi.SessionEventBody{Event: "draft", SessionID: "s-live", Draft: "v3"})

	deadline := time.After(2 * time.Second)
	var received []pluginapi.SessionEventBody
	for {
		select {
		case ev := <-ch:
			if ev.SessionID != "s-live" {
				t.Fatalf("unexpected sessionId: %+v", ev)
			}
			received = append(received, ev)
			if ev.Draft == "v3" {
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for coalesced latest draft v3, got %+v", received)
		}
	}
}
