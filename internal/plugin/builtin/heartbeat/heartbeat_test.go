package heartbeat

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"wen/internal/cue"
	"wen/internal/plugin"
	"wen/internal/session"
)

// mustStore 打开一个会话存储，供直接构造 InitContext 的用例使用。
func mustStore(t *testing.T, dir string) *session.Store {
	t.Helper()
	s, err := session.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func newInited(t *testing.T, runTurn plugin.RunTurnFunc, cfg map[string]any) (*Plugin, *session.Store) {
	t.Helper()
	sessDir := t.TempDir()
	store, err := session.NewStore(sessDir)
	if err != nil {
		t.Fatal(err)
	}
	p := New()
	ictx := plugin.InitContext{
		StateDir:   t.TempDir(),
		Sessions:   store,
		RunTurn:    runTurn,
		NewSession: func() (string, error) { m, err := store.Create(); return m.ID, err },
	}
	if err := p.Init(ictx, cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	// Init 起的后台循环立刻停掉：本包的用例都是直接调内部方法来驱动的，循环留着跑
	// 只会和它们抢同一份状态。它第一轮什么时候被调度是不确定的——本地通常在这里就
	// 算好了下一次到期时刻然后 park 住，CI 机器忙时会晚一步，那时用例已经把「早就
	// 到期」的状态塞了进去，于是循环立刻多跑一次，断言的计数就多了一。
	// 要测循环本身的话另起一个不停的 helper，别把这里改回去。
	p.Stop()
	// 测试大多在模拟「已经有节奏」的插件，不需要首拍见面礼。
	p.mu.Lock()
	p.firstBeatAt = time.Time{}
	p.mu.Unlock()
	return p, store
}

func noTurn(context.Context, string, string) (string, error) { return "", nil }

// 心跳循环要等运行时就绪：重启时状态可能早就到期，不能对着尚未发布的 Agent 跑轮次。
func TestLoopWaitsForReady(t *testing.T) {
	store, err := session.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	ran := make(chan struct{}, 1)
	p := New()
	ictx := plugin.InitContext{
		StateDir: t.TempDir(), Sessions: store, Ready: ready,
		RunTurn: func(context.Context, string, string) (string, error) {
			ran <- struct{}{}
			return "", nil
		},
		NewSession: func() (string, error) { m, err := store.Create(); return m.ID, err },
	}
	if err := p.Init(ictx, map[string]any{"interval_minutes": 30, "dynamic": false}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	// 模拟重启时已经过期的一拍；循环此刻还在等就绪，不会先算出下一拍。
	p.mu.Lock()
	p.lastBeat = time.Now().Add(-time.Hour)
	p.firstBeatAt = time.Time{}
	p.mu.Unlock()

	select {
	case <-ran:
		t.Fatal("未就绪就跑了心跳")
	case <-time.After(150 * time.Millisecond):
	}

	close(ready)
	select {
	case <-ran:
	case <-time.After(3 * time.Second):
		t.Fatal("就绪后应发一次心跳")
	}
}

// 间隔配置必须满足 最快 ≤ 基础 ≤ 最慢。
func TestInitValidatesIntervals(t *testing.T) {
	p := New()
	err := p.Init(plugin.InitContext{StateDir: t.TempDir(), Sessions: mustStore(t, t.TempDir()), RunTurn: noTurn},
		map[string]any{"interval_minutes": 3, "min_minutes": 5, "max_minutes": 120})
	if err == nil {
		t.Fatal("基础间隔小于最快间隔应报错")
	}
}

// Init 可重入：重复 Init 后旧循环被停掉，Stop 幂等。
func TestInitReentrant(t *testing.T) {
	p, store := newInited(t, noTurn, nil)
	ictx := plugin.InitContext{
		StateDir: t.TempDir(), Sessions: mustStore(t, t.TempDir()), RunTurn: noTurn,
		NewSession: func() (string, error) { m, err := store.Create(); return m.ID, err },
	}
	if err := p.Init(ictx, map[string]any{"interval_minutes": 10}); err != nil {
		t.Fatal(err)
	}
	p.Stop()
	p.Stop() // 幂等
}

// pickSession 挑最近活跃的会话；旧会话没有 LastActiveAt 时回落创建时间；没有会话则新建。
func TestPickSession(t *testing.T) {
	p, store := newInited(t, noTurn, nil)

	old, _ := store.Create()
	time.Sleep(1100 * time.Millisecond) // 会话 ID 精确到秒，隔开保证新会话排后
	fresh, _ := store.Create()

	// 都没有 LastActiveAt：回落创建时间挑后建的，但「上次对话时间」仍是未知
	sid, active, err := p.pickSession()
	if err != nil {
		t.Fatal(err)
	}
	if sid != fresh.ID {
		t.Fatalf("应挑最近创建的 %s，得到 %s", fresh.ID, sid)
	}
	if !active.IsZero() {
		t.Fatalf("没有 LastActiveAt 时不该拿创建时间充数，得到 %v", active)
	}

	// 老会话被真人使用过后应反超，并带回该会话的真人对话时间
	used := time.Now().Add(time.Hour).Round(time.Second)
	_ = store.SetLastActive(old.ID, used)
	sid, active, err = p.pickSession()
	if err != nil {
		t.Fatal(err)
	}
	if sid != old.ID {
		t.Fatalf("应挑最近活跃的 %s，得到 %s", old.ID, sid)
	}
	if !active.Equal(used) {
		t.Fatalf("应带回该会话的真人对话时间 %v，得到 %v", used, active)
	}
}

// 没有任何会话时心跳自己新建一个。
func TestPickSessionCreates(t *testing.T) {
	p, store := newInited(t, noTurn, nil)
	sid, active, err := p.pickSession()
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Get(sid); err != nil {
		t.Fatalf("新建的会话应存在: %v", err)
	}
	if !active.IsZero() {
		t.Fatalf("刚建的会话没有「上次对话」可言，得到 %v", active)
	}
}

// 心跳轮次带一次性输入标记。
func TestBeatMarksEphemeral(t *testing.T) {
	var sawEphemeral bool
	turn := func(ctx context.Context, _, _ string) (string, error) {
		sawEphemeral = plugin.IsEphemeralInput(ctx)
		return "ok", nil
	}
	p, store := newInited(t, turn, nil)
	_, _ = store.Create()
	p.beat(context.Background())
	if !sawEphemeral {
		t.Fatal("心跳轮次应标记为一次性输入")
	}
}

// beat 在会话忙时静默跳过，不算错误。
func TestBeatSkipsBusy(t *testing.T) {
	called := 0
	busyTurn := func(context.Context, string, string) (string, error) {
		called++
		return "", plugin.ErrSessionBusy
	}
	p, store := newInited(t, busyTurn, nil)
	_, _ = store.Create()
	p.beat(context.Background())
	if called != 1 {
		t.Fatalf("RunTurn 应被调用一次，实际 %d", called)
	}
}

// 空闲衰减：超过一个间隔没有真人交互时放缓 1.5 倍，到最慢间隔封顶；动态关闭时不衰减。
func TestMaybeDecay(t *testing.T) {
	p := &Plugin{dynamic: true, minIv: 5 * time.Minute, maxIv: 60 * time.Minute, cur: 30 * time.Minute}
	p.lastActive = time.Now().Add(-time.Hour)

	p.maybeDecay()
	if p.cur != 45*time.Minute {
		t.Fatalf("衰减后 cur = %v，期望 45m", p.cur)
	}
	p.maybeDecay()
	if p.cur != 60*time.Minute {
		t.Fatalf("衰减应封顶在最慢间隔，得到 %v", p.cur)
	}

	// 刚聊过天：不衰减
	p.cur = 30 * time.Minute
	p.lastActive = time.Now()
	p.maybeDecay()
	if p.cur != 30*time.Minute {
		t.Fatalf("活跃期内不该衰减，得到 %v", p.cur)
	}

	// 动态关闭：不衰减
	p.dynamic = false
	p.lastActive = time.Now().Add(-time.Hour)
	p.maybeDecay()
	if p.cur != 30*time.Minute {
		t.Fatalf("动态关闭时不该衰减，得到 %v", p.cur)
	}

	// 暂停期间：不衰减——这段安静是模型自己定的，不是「没人想聊」的证据
	p.dynamic = true
	p.pausedUntil = time.Now().Add(time.Hour)
	p.maybeDecay()
	if p.cur != 30*time.Minute {
		t.Fatalf("暂停期间不该衰减，得到 %v", p.cur)
	}

	// 暂停到期后：又是自然安静，衰减照常恢复
	p.pausedUntil = time.Now().Add(-time.Minute)
	p.maybeDecay()
	if p.cur != 45*time.Minute {
		t.Fatalf("暂停到期后应恢复衰减，得到 %v", p.cur)
	}
}

// setTool 造一个能直接调用的工具与它所属的插件。
func setTool(t *testing.T, cur time.Duration, dynamic bool) (*Plugin, plugin.Tool) {
	t.Helper()
	p := &Plugin{
		dynamic: dynamic, minIv: 5 * time.Minute, maxIv: 120 * time.Minute, cur: cur,
		stateDir: t.TempDir(), wake: make(chan struct{}, 1),
	}
	return p, p.Tools()[0]
}

func callSet(t *testing.T, tl plugin.Tool, minutes int, reason string) (string, error) {
	t.Helper()
	args, _ := json.Marshal(map[string]any{"minutes": minutes, "reason": reason})
	return tl.Execute(context.Background(), args)
}

// 模型自己定节奏：报几分钟就是几分钟，并且倒计时从此刻重算。
func TestSetIntervalTool(t *testing.T) {
	p, tl := setTool(t, 30*time.Minute, true)
	before := time.Now()

	out, err := callSet(t, tl, 90, "她说去忙了")
	if err != nil {
		t.Fatal(err)
	}
	if p.cur != 90*time.Minute {
		t.Fatalf("cur = %v，期望 90m", p.cur)
	}
	if !p.adjusted {
		t.Fatal("模型定过的节奏要标记为 adjusted，否则重启就丢了")
	}
	if p.lastBeat.Before(before) {
		t.Fatal("倒计时应从此刻重算")
	}
	if !strings.Contains(out, "1 小时 30 分钟") {
		t.Errorf("回执应说明实际生效的间隔: %q", out)
	}
	select {
	case <-p.wake:
	default:
		t.Fatal("改完间隔要唤醒循环重算下次心跳时刻")
	}
}

// 超出配置范围时限幅，并且要把规则告诉模型——否则它只会换个数字再试一次。
func TestSetIntervalToolClamps(t *testing.T) {
	p, tl := setTool(t, 30*time.Minute, true)
	out, err := callSet(t, tl, 1, "话题正热")
	if err != nil {
		t.Fatal(err)
	}
	if p.cur != 5*time.Minute {
		t.Fatalf("低于最快间隔应限幅到 5m，得到 %v", p.cur)
	}
	if !strings.Contains(out, "1 分钟") || !strings.Contains(out, "收到") {
		t.Errorf("限幅生效时要说明原报值与范围: %q", out)
	}

	p2, tl2 := setTool(t, 30*time.Minute, true)
	if _, err := callSet(t, tl2, 10000, "她要出差一周"); err != nil {
		t.Fatal(err)
	}
	if p2.cur != 120*time.Minute {
		t.Fatalf("高于最慢间隔应限幅到 120m，得到 %v", p2.cur)
	}
}

// 关掉动态心跳时工具要拒绝，并说明为什么——固定节奏就是「固定」的意思。
func TestSetIntervalToolRefusedWhenStatic(t *testing.T) {
	p, tl := setTool(t, 30*time.Minute, false)
	_, err := callSet(t, tl, 10, "话题正热")
	if err == nil {
		t.Fatal("固定节奏下应拒绝调整")
	}
	if !strings.Contains(err.Error(), "动态心跳") {
		t.Errorf("拒绝时要指明怎么才能放开: %v", err)
	}
	if p.cur != 30*time.Minute {
		t.Fatalf("拒绝之后不该改动间隔: %v", p.cur)
	}
}

func TestSetIntervalToolRejectsBadInput(t *testing.T) {
	_, tl := setTool(t, 30*time.Minute, true)
	for _, m := range []int{0, -5} {
		if _, err := callSet(t, tl, m, "随便"); err == nil {
			t.Errorf("%d 分钟应被拒绝", m)
		}
	}
	if _, err := tl.Execute(context.Background(), []byte("{")); err == nil {
		t.Error("坏参数应报错")
	}
}

// 工具返回时状态必须已经落盘。写盘若另起 goroutine，就会脱离插件的生命周期——
// 停掉插件之后才写，甚至在测试的临时目录被清理之后才写（CI 上表现为
// 「TempDir RemoveAll cleanup: directory not empty」，且只在 Linux 上偶发）。
func TestSetIntervalToolSavesBeforeReturning(t *testing.T) {
	p, tl := setTool(t, 30*time.Minute, true)
	if _, err := callSet(t, tl, 15, "跟进一下"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(p.stateDir, "state.json"))
	if err != nil {
		t.Fatalf("工具返回时状态还没落盘: %v", err)
	}
	var st state
	if err := json.Unmarshal(raw, &st); err != nil {
		t.Fatalf("状态文件解析失败: %v", err)
	}
	if st.IntervalSeconds != int(15*time.Minute/time.Second) {
		t.Errorf("落盘的间隔 = %d 秒，期望 900", st.IntervalSeconds)
	}
	if !st.Adjusted {
		t.Error("落盘时应带上 adjusted")
	}
}

// 真人交互的轮次结束后心跳时钟重置：下一次心跳从这一刻起重新计时，聊天途中不会被心跳打断。
func TestTurnEndResetsClock(t *testing.T) {
	p, _ := newInited(t, noTurn, map[string]any{"interval_minutes": 30, "dynamic": false})

	p.mu.Lock()
	p.lastBeat = time.Now().Add(-29 * time.Minute) // 差一分钟就要心跳了
	p.mu.Unlock()

	end := time.Now()
	p.OnTurnEnd(context.Background(), plugin.TurnEndEvent{Interactive: true, StartedAt: end.Add(-time.Minute), EndedAt: end})

	p.mu.Lock()
	beat, active := p.lastBeat, p.lastActive
	p.mu.Unlock()
	if !beat.Equal(end) {
		t.Fatalf("真人轮次结束后心跳时钟应重置到 %v，得到 %v", end, beat)
	}
	if !active.Equal(end) {
		t.Fatalf("活跃时间应刷新到 %v，得到 %v", end, active)
	}
	select { // 循环挂在旧的到期时刻上，必须被叫醒重算
	case <-p.wake:
	default:
		t.Fatal("重置心跳时钟后应唤醒循环重算下一次心跳时刻")
	}
}

// 后台轮次（心跳自己、定时任务等）不重置心跳时钟，否则背景活动会把心跳无限推后。
func TestTurnEndBackgroundKeepsClock(t *testing.T) {
	p, _ := newInited(t, noTurn, map[string]any{"dynamic": false})
	before := time.Now().Add(-20 * time.Minute)
	p.mu.Lock()
	p.lastBeat = before
	p.mu.Unlock()

	p.OnTurnEnd(context.Background(), plugin.TurnEndEvent{Origin: "scheduler", EndedAt: time.Now()})
	p.OnTurnEnd(context.Background(), plugin.TurnEndEvent{EndedAt: time.Now()}) // 非交互

	p.mu.Lock()
	beat := p.lastBeat
	p.mu.Unlock()
	if !beat.Equal(before) {
		t.Fatalf("后台轮次不该重置心跳时钟，得到 %v", beat)
	}
}

// 时钟只前推不回拨：时间戳缺失或落后于当前起点时保持原值。
func TestResetClockNeverRewinds(t *testing.T) {
	now := time.Now()
	p := &Plugin{lastBeat: now, wake: make(chan struct{}, 1)}

	p.resetClockLocked(now.Add(-time.Hour))
	if !p.lastBeat.Equal(now) {
		t.Fatalf("过去的时间戳不该回拨时钟，得到 %v", p.lastBeat)
	}

	p.lastBeat = time.Time{}
	p.resetClockLocked(time.Time{}) // 零值当作「现在」
	if p.lastBeat.IsZero() {
		t.Fatal("零值时间戳应回落到当前时刻")
	}
}

// earnRhythm 让插件处在「动态判定已经把节奏调整成 iv」的状态并落盘，
// 模拟聊了一阵之后的样子。
func earnRhythm(t *testing.T, p *Plugin, iv time.Duration) {
	t.Helper()
	p.mu.Lock()
	p.cur = iv
	p.adjusted = true
	dir, st := p.snapshotStateLocked()
	p.mu.Unlock()
	persistState(dir, st)
}

func curOf(t *testing.T, p *Plugin) time.Duration {
	t.Helper()
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cur
}

// 动态判定挣来的节奏在重启后生效并按新配置限幅。
func TestIntervalPersistence(t *testing.T) {
	stateDir := t.TempDir()
	sessDir := t.TempDir()
	ictx := plugin.InitContext{StateDir: stateDir, Sessions: mustStore(t, sessDir), RunTurn: noTurn}

	p := New()
	if err := p.Init(ictx, nil); err != nil {
		t.Fatal(err)
	}
	earnRhythm(t, p, 10*time.Minute)
	p.Stop()

	p2 := New()
	if err := p2.Init(ictx, nil); err != nil {
		t.Fatal(err)
	}
	defer p2.Stop()
	if cur := curOf(t, p2); cur != 10*time.Minute {
		t.Fatalf("重启后应恢复持久化间隔 10m，得到 %v", cur)
	}
}

// 关掉动态心跳后，间隔必须跟随基础间隔。
//
// 回归：状态文件只存了间隔，没存「它是怎么来的」。静态模式下 cur 恒等于 base，
// 于是落盘的是一份「当时的基础间隔」的副本；下次 Init 又把这份副本读回来盖住新配
// 的值——用户在设置页把基础间隔从 30 改成 45，心跳照旧 30 分钟一次，且永远改不动。
func TestStaticIntervalFollowsBase(t *testing.T) {
	ictx := plugin.InitContext{
		StateDir: t.TempDir(), Sessions: mustStore(t, t.TempDir()), RunTurn: noTurn,
	}
	p := New()
	if err := p.Init(ictx, map[string]any{"interval_minutes": 30, "dynamic": false}); err != nil {
		t.Fatal(err)
	}
	p.Stop()

	if err := p.Init(ictx, map[string]any{"interval_minutes": 45, "dynamic": false}); err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	if cur := curOf(t, p); cur != 45*time.Minute {
		t.Errorf("静态心跳应跟随基础间隔：cur=%v，want 45m", cur)
	}
}

// 开着动态心跳时，改基础间隔不得抹掉已经调整出来的节奏。
func TestDynamicRhythmSurvivesBaseChange(t *testing.T) {
	ictx := plugin.InitContext{
		StateDir: t.TempDir(), Sessions: mustStore(t, t.TempDir()), RunTurn: noTurn,
	}
	p := New()
	if err := p.Init(ictx, map[string]any{"interval_minutes": 30, "dynamic": true}); err != nil {
		t.Fatal(err)
	}
	earnRhythm(t, p, 60*time.Minute)
	p.Stop()

	if err := p.Init(ictx, map[string]any{"interval_minutes": 45, "dynamic": true}); err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	if cur := curOf(t, p); cur != 60*time.Minute {
		t.Errorf("动态节奏应当保住：cur=%v，want 60m", cur)
	}
}

// 开着动态心跳但一次都没调整过时，间隔同样跟随基础间隔——
// 那个持久化值不是节奏，只是上一次基础间隔的副本，没什么可保的。
func TestUnadjustedIntervalFollowsBase(t *testing.T) {
	ictx := plugin.InitContext{
		StateDir: t.TempDir(), Sessions: mustStore(t, t.TempDir()), RunTurn: noTurn,
	}
	p := New()
	if err := p.Init(ictx, map[string]any{"interval_minutes": 30, "dynamic": true}); err != nil {
		t.Fatal(err)
	}
	p.Stop()

	if err := p.Init(ictx, map[string]any{"interval_minutes": 45, "dynamic": true}); err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	if cur := curOf(t, p); cur != 45*time.Minute {
		t.Errorf("没挣来过节奏时应跟随基础间隔：cur=%v，want 45m", cur)
	}
}

// 关掉动态心跳会把已有节奏丢掉，而不是存着等下次打开时复活：
// 关掉期间跑的是基础间隔，再打开时该从那里继续。
func TestDisablingDynamicDropsRhythm(t *testing.T) {
	ictx := plugin.InitContext{
		StateDir: t.TempDir(), Sessions: mustStore(t, t.TempDir()), RunTurn: noTurn,
	}
	p := New()
	if err := p.Init(ictx, map[string]any{"interval_minutes": 30, "dynamic": true}); err != nil {
		t.Fatal(err)
	}
	earnRhythm(t, p, 60*time.Minute)
	p.Stop()

	if err := p.Init(ictx, map[string]any{"interval_minutes": 30, "dynamic": false}); err != nil {
		t.Fatal(err)
	}
	p.Stop()
	if cur := curOf(t, p); cur != 30*time.Minute {
		t.Fatalf("关掉动态后应跟随基础间隔：cur=%v", cur)
	}

	if err := p.Init(ictx, map[string]any{"interval_minutes": 30, "dynamic": true}); err != nil {
		t.Fatal(err)
	}
	defer p.Stop()
	if cur := curOf(t, p); cur != 30*time.Minute {
		t.Errorf("重新打开动态后不该复活旧节奏：cur=%v，want 30m", cur)
	}
}

// 心跳提示词末尾附上距上次真人对话的时长；时间未知或不足一分钟时不附。
func TestGapNote(t *testing.T) {
	now := time.Date(2026, 8, 18, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name       string
		lastActive time.Time
		want       string
	}{
		{"未知不附", time.Time{}, "提示词"},
		{"不足一分钟不附", now.Add(-30 * time.Second), "提示词"},
		{"分钟", now.Add(-20 * time.Minute), "提示词\n\n【距上次对话】20 分钟"},
		{"跨天附冷唤醒提示", now.Add(-30 * time.Hour), "提示词\n\n【距上次对话】1 天 6 小时\n" + coldWakeNoteZH},
	}
	for _, c := range cases {
		if got := gapNote("", "提示词", c.lastActive, time.Time{}, now, 30*time.Minute); got != c.want {
			t.Errorf("%s: gapNote = %q，期望 %q", c.name, got, c.want)
		}
	}
}

// 心跳实际发出的输入带上了时长注记，且仍是一次性输入。
func TestBeatSendsGap(t *testing.T) {
	var sent string
	turn := func(_ context.Context, _, input string) (string, error) {
		sent = input
		return "ok", nil
	}
	p, store := newInited(t, turn, map[string]any{"prompt": "心跳内容"})
	m, _ := store.Create()
	_ = store.SetLastActive(m.ID, time.Now().Add(-2*time.Hour))

	p.beat(context.Background())
	want := "心跳内容\n\n【距上次对话】2 小时"
	if sent != want {
		t.Fatalf("心跳输入 = %q，期望 %q", sent, want)
	}
}

// 重启后倒计时接着上次走，而不是从零重算。
//
// 这是「重启比心跳间隔更频繁时，心跳一次都不会触发」那个毛病的回归测试：
// 起点若每次 Init 都取 now，下一次心跳就被无限推迟。
func TestLastBeatSurvivesRestart(t *testing.T) {
	stateDir := t.TempDir()
	sessDir := t.TempDir()
	ictx := plugin.InitContext{StateDir: stateDir, Sessions: mustStore(t, sessDir), RunTurn: noTurn}

	p := New()
	if err := p.Init(ictx, map[string]any{"interval_minutes": 60, "dynamic": false}); err != nil {
		t.Fatal(err)
	}
	// 假装 40 分钟前心跳过一次
	beatAt := time.Now().Add(-40 * time.Minute)
	p.mu.Lock()
	p.lastBeat = beatAt
	p.lastBeatAt = beatAt
	p.firstBeatAt = time.Time{}
	dir, st := p.snapshotStateLocked()
	p.mu.Unlock()
	persistState(dir, st)
	p.Stop()

	p2 := New()
	if err := p2.Init(ictx, map[string]any{"interval_minutes": 60, "dynamic": false}); err != nil {
		t.Fatal(err)
	}
	defer p2.Stop()
	p2.mu.Lock()
	got := p2.lastBeat
	p2.mu.Unlock()

	if diff := got.Sub(beatAt); diff < -time.Minute || diff > time.Minute {
		t.Errorf("重启后倒计时起点 = %v，应接着上次的 %v（相差 %v）", got, beatAt, diff)
	}
	// 还剩约 20 分钟，不该立刻心跳
	if left := time.Until(got.Add(60 * time.Minute)); left < 19*time.Minute {
		t.Errorf("下次心跳只剩 %v，应还有约 20 分钟", left)
	}
}

// 重启补跳会把倒计时起点拽进宽限期，但「距上次心跳」要给真实的上次心跳时刻：
// 否则停机一整天后，模型看到的是「距上次心跳 28 分钟」，把很长一段空白当成刚醒过。
func TestBeatGapUsesRealLastBeatAfterRestart(t *testing.T) {
	stateDir := t.TempDir()
	store := mustStore(t, t.TempDir())
	m, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetLastActive(m.ID, time.Now().Add(-48*time.Hour)); err != nil {
		t.Fatal(err)
	}
	realBeat := time.Now().Add(-9 * time.Hour)
	persistState(stateDir, state{
		IntervalSeconds: int(60 * time.Minute / time.Second),
		LastBeat:        realBeat,
		LastBeatAt:      realBeat,
	})

	var sent string
	turn := func(_ context.Context, _, input string) (string, error) {
		sent = input
		return "ok", nil
	}
	p := New()
	if err := p.Init(plugin.InitContext{StateDir: stateDir, Sessions: store, RunTurn: turn},
		map[string]any{"interval_minutes": 60, "dynamic": false}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)

	if err := p.beatAt(context.Background(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sent, "距上次心跳") || !strings.Contains(sent, "9 小时") {
		t.Errorf("距上次心跳应报真实的 9 小时，而不是宽限期里的倒计时起点：%q", sent)
	}
}

// 首次启用时 Init 会把倒计时起点写进 LastBeat，但那一刻还没有真正心跳过。
// 首拍前重启或保存配置，不能把这个起点当成「上次心跳」。
func TestNoFakeLastBeatBeforeFirstBeat(t *testing.T) {
	stateDir := t.TempDir()
	store := mustStore(t, t.TempDir())
	// 模拟首次启用后、首拍前落下的状态：只有倒计时起点，没有 LastBeatAt。
	persistState(stateDir, state{
		IntervalSeconds: int(60 * time.Minute / time.Second),
		LastBeat:        time.Now().Add(-time.Minute),
	})

	p := New()
	if err := p.Init(plugin.InitContext{StateDir: stateDir, Sessions: store, RunTurn: noTurn},
		map[string]any{"interval_minutes": 60, "dynamic": false}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)

	p.mu.Lock()
	got := p.lastBeatAt
	p.mu.Unlock()
	if !got.IsZero() {
		t.Fatalf("首拍前不该有上次心跳，实际 %v", got)
	}
}

// 热重载（保存配置）要接着内存里的最新状态：暂停已更新内存、快照还没落盘时，
// 不能从磁盘读回暂停前的旧值，也不能让随后到达的旧快照把暂停抹掉。
func TestHotReloadKeepsUnpersistedPause(t *testing.T) {
	store := mustStore(t, t.TempDir())
	ictx := plugin.InitContext{
		StateDir: t.TempDir(), Sessions: store, RunTurn: noTurn,
	}
	p := New()
	if err := p.Init(ictx, map[string]any{"interval_minutes": 60, "dynamic": true}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	p.Stop()

	now := time.Now()
	p.mu.Lock()
	p.pausedUntil = now.Add(time.Hour)
	p.pausedAt = now
	dir, stale := p.snapshotStateLocked() // 暂停已取快照，尚未写盘
	p.mu.Unlock()

	ictx.Reload = true // 保存配置触发的热重载
	if err := p.Init(ictx, map[string]any{"interval_minutes": 90, "dynamic": true}); err != nil {
		t.Fatalf("热重载 = %v", err)
	}
	p.Stop()

	p.commitState(dir, stale) // 旧快照后到，不能覆盖热重载提交的新状态

	p.mu.Lock()
	until, cur := p.pausedUntil, p.cur
	p.mu.Unlock()
	if !until.After(now) {
		t.Fatalf("热重载丢了尚未落盘的暂停：%v", until)
	}
	if cur != 90*time.Minute {
		t.Fatalf("新配置没有作用到该状态上：cur=%v", cur)
	}
	if st := p.loadStateLocked(); !st.PausedUntil.After(now) {
		t.Fatalf("旧快照覆盖了落盘的暂停状态：%+v", st)
	}
}

// 停用期间不会有解锁通知来清撞忙重试；重新启用必须丢掉旧重试，否则它会绕过
// 新配置的最快间隔。
func TestReenableDropsOldBusyRetry(t *testing.T) {
	cue.Reset()
	defer cue.Reset()
	store := mustStore(t, t.TempDir())
	ictx := plugin.InitContext{StateDir: t.TempDir(), Sessions: store, RunTurn: noTurn}
	p := New()
	if err := p.Init(ictx, map[string]any{
		"interval_minutes": 60, "min_minutes": 5, "max_minutes": 120,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	p.Stop()

	sess, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}
	_ = store.SetLastActive(sess.ID, time.Now().Add(-time.Minute))
	now := time.Now()
	p.mu.Lock()
	p.lastBeat = now.Add(-5 * time.Minute)
	p.beatRetryAt = now.Add(30 * time.Second) // 停用前留下的撞忙重试
	p.beatRetrySession = sess.ID
	p.mu.Unlock()

	if err := p.Init(ictx, map[string]any{
		"interval_minutes": 60, "min_minutes": 30, "max_minutes": 120,
	}); err != nil {
		t.Fatalf("重新启用 = %v", err)
	}
	p.Stop()

	cue.Post(cue.Cue{Source: "agenda", Key: "x", Text: "催", Expire: now.Add(time.Hour)})
	p.mu.Lock()
	retry, lb, next := p.beatRetryAt, p.lastBeat, p.nextBeatLocked()
	p.mu.Unlock()
	if !retry.IsZero() {
		t.Fatalf("重新启用应丢掉旧重试：%v", retry)
	}
	if want := lb.Add(30 * time.Minute); !next.Equal(want) {
		t.Fatalf("下一拍应按新的最快间隔：next=%v want=%v", next, want)
	}
}

// 停用期间人格可能已经切换；重新启用不能沿用停用前的可见域缓存，否则停用期间
// 投递的提醒会被旧人格过滤掉。
func TestReenableRefreshesPersonaCache(t *testing.T) {
	cue.Reset()
	defer cue.Reset()
	store := mustStore(t, t.TempDir())
	ictx := plugin.InitContext{StateDir: t.TempDir(), Sessions: store, RunTurn: noTurn}
	cfg := map[string]any{"interval_minutes": 60, "min_minutes": 5, "max_minutes": 120}
	p := New()
	if err := p.Init(ictx, cfg); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	p.Stop()

	sess, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}
	_ = store.SetLastActive(sess.ID, time.Now().Add(-time.Minute))
	p.takeCues(turnCueCtx("outer", []string{"outer"}), sess.ID) // 停用前是表人格
	now := time.Now()
	p.mu.Lock()
	p.lastBeat = now.Add(-time.Minute)
	p.firstBeatAt = time.Time{} // 模拟上一次心跳已经发生
	p.mu.Unlock()
	cue.Post(cue.Cue{Source: "agenda", Key: "inner", Domain: "inner", Text: "里", Expire: now.Add(10 * time.Minute)})
	p.mu.Lock()
	lb, before := p.lastBeat, p.nextBeatLocked()
	p.mu.Unlock()
	if !before.Equal(lb.Add(60 * time.Minute)) {
		t.Fatalf("停用前里人格提醒不该提前：%v", before)
	}

	// 停用期间切到里人格：心跳没有机会观察，缓存仍是表人格。
	if err := p.Init(ictx, cfg); err != nil {
		t.Fatalf("重新启用 = %v", err)
	}
	p.Stop()

	p.mu.Lock()
	pulled, lb := p.nextBeatLocked(), p.lastBeat
	p.mu.Unlock()
	if want := lb.Add(5 * time.Minute); !pulled.Equal(want) {
		t.Fatalf("重新启用后应按里人格读到提醒：next=%v want=%v", pulled, want)
	}
}

// 运行中保存配置不是停用：仍有效的人格缓存要保留，否则其他人格的提醒会被
// 当成「可见域未知」，把心跳提前到最快间隔。
func TestConfigReloadKeepsPersonaCache(t *testing.T) {
	cue.Reset()
	defer cue.Reset()
	store := mustStore(t, t.TempDir())
	ictx := plugin.InitContext{StateDir: t.TempDir(), Sessions: store, RunTurn: noTurn}
	p := New()
	if err := p.Init(ictx, map[string]any{
		"interval_minutes": 60, "min_minutes": 5, "max_minutes": 120,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	p.Stop()

	sess, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}
	_ = store.SetLastActive(sess.ID, time.Now().Add(-time.Minute))
	p.takeCues(turnCueCtx("outer", []string{"outer"}), sess.ID) // 目标一直是表人格
	now := time.Now()
	p.mu.Lock()
	p.lastBeat = now.Add(-time.Minute)
	p.firstBeatAt = time.Time{} // 模拟上一次心跳已经发生
	p.mu.Unlock()
	cue.Post(cue.Cue{Source: "agenda", Key: "inner", Domain: "inner", Text: "里", Expire: now.Add(10 * time.Minute)})

	ictx.Reload = true
	if err := p.Init(ictx, map[string]any{
		"interval_minutes": 60, "min_minutes": 5, "max_minutes": 120, "prompt": "换过的提示词",
	}); err != nil {
		t.Fatalf("保存配置 = %v", err)
	}
	p.Stop()

	p.mu.Lock()
	next, lb := p.nextBeatLocked(), p.lastBeat
	p.mu.Unlock()
	if want := lb.Add(60 * time.Minute); !next.Equal(want) {
		t.Fatalf("热重载不该让其他人格的提醒提前心跳：next=%v want=%v", next, want)
	}
}

// 热重载保留待执行的重试，但要让新的最快间隔生效：调大最快间隔后，旧的 30 秒
// 退避不能继续把下一拍放在最快间隔之前。
func TestConfigReloadRecomputesBusyRetry(t *testing.T) {
	cue.Reset()
	defer cue.Reset()
	store := mustStore(t, t.TempDir())
	ictx := plugin.InitContext{StateDir: t.TempDir(), Sessions: store, RunTurn: noTurn}
	p := New()
	if err := p.Init(ictx, map[string]any{
		"interval_minutes": 60, "min_minutes": 5, "max_minutes": 120,
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	p.Stop()

	sess, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	oldRetry := now.Add(30 * time.Second) // 旧最快间隔下安排的撞忙重试
	_ = store.SetLastActive(sess.ID, now.Add(-5*time.Minute))
	p.mu.Lock()
	p.lastBeat = now.Add(-5 * time.Minute)
	p.firstBeatAt = time.Time{} // 模拟已有上一次心跳
	p.beatRetryAt = oldRetry
	p.beatRetrySession = sess.ID
	p.mu.Unlock()
	cue.Post(cue.Cue{Source: "agenda", Key: "x", Text: "催", Expire: now.Add(time.Hour)})

	ictx.Reload = true
	if err := p.Init(ictx, map[string]any{
		"interval_minutes": 60, "min_minutes": 30, "max_minutes": 120,
	}); err != nil {
		t.Fatalf("保存配置 = %v", err)
	}
	p.Stop()

	p.mu.Lock()
	retry, lb, next := p.beatRetryAt, p.lastBeat, p.nextBeatLocked()
	p.mu.Unlock()
	if !retry.Equal(oldRetry) {
		t.Fatalf("原始退避截止时间不该被改写：retry=%v want=%v", retry, oldRetry)
	}
	want := lb.Add(30 * time.Minute)
	if !next.Equal(want) {
		t.Fatalf("下一拍应按新的最快间隔取较晚值：next=%v want=%v", next, want)
	}

	// 再把最快间隔调回去：重试应回到原来的短截止时间，而不是停在调大期间。
	if err := p.Init(ictx, map[string]any{
		"interval_minutes": 60, "min_minutes": 5, "max_minutes": 120,
	}); err != nil {
		t.Fatalf("再次保存配置 = %v", err)
	}
	p.Stop()
	p.mu.Lock()
	next = p.nextBeatLocked()
	p.mu.Unlock()
	if !next.Equal(oldRetry) {
		t.Fatalf("最快间隔调回后应按原始退避截止时间：next=%v want=%v", next, oldRetry)
	}
}

// 关机太久导致「早就该心跳了」时补一次，但要等过宽限期，
// 免得服务刚起来的那一秒角色就抢先开口。
func TestOverdueBeatWaitsForGrace(t *testing.T) {
	p := &Plugin{cur: 60 * time.Minute}
	now := time.Now()

	got := p.resumeLastBeat(now.Add(-5*time.Hour), time.Time{}, now)
	next := got.Add(p.cur)
	if d := next.Sub(now); d < startupGrace-time.Second || d > startupGrace+time.Second {
		t.Errorf("过期后下次心跳在 %v 后，应正好是宽限期 %v", d, startupGrace)
	}
}

// 真人对话会重置心跳时钟，这个时刻记在会话元数据里，
// 因此重启后要认它——否则刚聊完就重启，会比预期更早心跳。
func TestResumeUsesLaterOfBeatAndActive(t *testing.T) {
	p := &Plugin{cur: 60 * time.Minute}
	now := time.Now()
	beat := now.Add(-50 * time.Minute)
	active := now.Add(-10 * time.Minute) // 聊完才 10 分钟

	got := p.resumeLastBeat(beat, active, now)
	if !got.Equal(active) {
		t.Errorf("起点 = %v，应取较晚的上次对话时刻 %v", got, active)
	}
}

// 首次启用没有任何先前状态，第一拍给一次短延迟，而不是等满一个完整间隔。
func TestFreshInstallHasShortFirstBeat(t *testing.T) {
	p := &Plugin{cur: 60 * time.Minute}
	now := time.Now()

	if got := p.resumeLastBeat(time.Time{}, time.Time{}, now); !got.Equal(now) {
		t.Errorf("倒计时起点 = %v，首拍应保持真实起点 %v", got, now)
	}
	got := p.resumeFirstBeat(state{}, time.Time{}, now)
	if d := got.Sub(now); d != firstBeatDelay {
		t.Errorf("首次启用后的第一拍在 %v 后，应为 %v", d, firstBeatDelay)
	}
}

// 基础间隔比见面礼还短时，第一拍不能反过来把间隔拉长。
func TestFreshInstallFirstBeatCappedByInterval(t *testing.T) {
	p := &Plugin{cur: 2 * time.Minute}
	now := time.Now()

	got := p.resumeFirstBeat(state{}, time.Time{}, now)
	if d := got.Sub(now); d != p.cur {
		t.Errorf("第一拍在 %v 后，应不超过间隔 %v", d, p.cur)
	}
}

// 用户设的「最快间隔」同样是别太频繁，第一拍不该绕过它。
func TestFreshInstallFirstBeatHonoursMinInterval(t *testing.T) {
	p := &Plugin{cur: 60 * time.Minute, minIv: 10 * time.Minute}
	now := time.Now()

	got := p.resumeFirstBeat(state{}, time.Time{}, now)
	if d := got.Sub(now); d != 10*time.Minute {
		t.Errorf("第一拍在 %v 后，应不短于最快间隔 %v", d, 10*time.Minute)
	}
}

// 首拍不能因为公告板有待发理由而被拉到最快间隔之前。
func TestFirstBeatNotPulledBeforeMinInterval(t *testing.T) {
	p := &Plugin{cur: 30 * time.Minute, minIv: 5 * time.Minute, dynamic: true}
	now := time.Now()
	p.lastBeat = now
	p.firstBeatAt = now.Add(5 * time.Minute)

	cue.Reset()
	t.Cleanup(cue.Reset)
	cue.Post(cue.Cue{Source: "test", Key: "k", Text: "有事", Expire: now.Add(time.Hour)})

	got, _, _, _ := p.nextBeatAt(now)
	if got.Before(now.Add(p.minIv)) {
		t.Errorf("首拍被拉到 %v，早于最快间隔 %v", got, now.Add(p.minIv))
	}
}

// 过期首拍补的宽限期也是调度下限：待发理由不能把它拉到过去、立刻开口。
func TestExpiredFirstBeatHonoursGraceWithCue(t *testing.T) {
	p := &Plugin{cur: 30 * time.Minute, minIv: 5 * time.Minute, dynamic: true}
	now := time.Now()
	p.lastBeat = now.Add(-10 * time.Minute)
	p.firstBeatAt = now.Add(startupGrace) // resumeFirstBeat 对过期首拍算出的宽限期

	cue.Reset()
	t.Cleanup(cue.Reset)
	cue.Post(cue.Cue{Source: "test", Key: "k", Text: "有事", Expire: now.Add(time.Hour)})

	got, _, _, _ := p.nextBeatAt(now)
	if got.Before(now.Add(startupGrace)) {
		t.Errorf("过期首拍被理由拉到 %v，早于宽限期 %v", got, now.Add(startupGrace))
	}
}

// 真人开口会取消首拍：之后按正常间隔走，而不是仍在 5 分钟后开口。
func TestResetClockCancelsFirstBeat(t *testing.T) {
	p := &Plugin{cur: 30 * time.Minute, minIv: 5 * time.Minute}
	now := time.Now()
	p.lastBeat = now
	p.firstBeatAt = now.Add(5 * time.Minute)

	spoken := now.Add(time.Minute)
	p.resetClockLocked(spoken)
	if !p.firstBeatAt.IsZero() {
		t.Errorf("真人开口后首拍仍待发: %v", p.firstBeatAt)
	}
	got, _, _, _ := p.nextBeatAt(spoken)
	if want := spoken.Add(p.cur); !got.Equal(want) {
		t.Errorf("下一拍 = %v，按正常间隔应为 %v", got, want)
	}
}

// 远程 IM 的真人轮次也带 Origin；它仍应取消首拍，只是不在锁内重置 lastBeat/重试。
func TestIMTurnCancelsFirstBeat(t *testing.T) {
	p, _ := newInited(t, noTurn, map[string]any{
		"interval_minutes": 30, "min_minutes": 5, "max_minutes": 120,
	})
	now := time.Now()
	prevBeat := now.Add(-10 * time.Minute)
	p.mu.Lock()
	p.lastBeat = prevBeat
	p.firstBeatAt = now.Add(5 * time.Minute)
	p.beatRetryAt = now.Add(time.Minute)
	p.beatRetrySession = "s"
	p.mu.Unlock()

	p.OnTurnEnd(context.Background(), plugin.TurnEndEvent{
		SessionID: "s", Origin: "telegram_bot", Interactive: true, EndedAt: now,
	})

	p.mu.Lock()
	first, retry := p.firstBeatAt, p.beatRetryAt
	next, _, _, _ := p.nextBeatAt(now)
	p.mu.Unlock()
	if !first.IsZero() {
		t.Errorf("IM 真人轮次后首拍仍待发: %v", first)
	}
	if retry.IsZero() {
		t.Error("IM 轮次在锁内，重试不应在这里被清掉")
	}
	// 待重置期间调度已经按 IM 对话结束的时刻算，不再用旧的 lastBeat。
	if want := now.Add(30 * time.Minute); !next.Equal(want) {
		t.Errorf("下一拍 = %v，want %v", next, want)
	}
	st := p.loadStateLocked()
	if !st.FirstBeatAt.IsZero() {
		t.Errorf("首拍取消没有落盘: %v", st.FirstBeatAt)
	}
	if !st.LastBeat.Equal(prevBeat) {
		t.Errorf("OnTurnEnd 不该在锁内重置 lastBeat: %v", st.LastBeat)
	}

	// 锁释放后补上倒计时重置，并把它落盘。
	p.OnSessionIdle(context.Background(), "s")
	st = p.loadStateLocked()
	if !st.LastBeat.Equal(now) || !st.FirstBeatAt.IsZero() {
		t.Errorf("会话空闲后未重置并落盘: lastBeat=%v firstBeatAt=%v", st.LastBeat, st.FirstBeatAt)
	}
}

// 会话空闲通知执行之前，调度就要按待重置的起点算，不能用旧 lastBeat 算出过期的一拍。
func TestPendingResetDrivesScheduleBeforeIdle(t *testing.T) {
	p, store := newInited(t, noTurn, map[string]any{
		"interval_minutes": 30, "min_minutes": 5, "max_minutes": 120,
	})
	sess, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}
	_ = store.SetLastActive(sess.ID, time.Now().Add(-time.Minute))

	now := time.Now()
	p.mu.Lock()
	p.lastBeat = now.Add(-time.Hour)
	p.pendingResetSession = "s"
	p.pendingResetAt = now
	p.mu.Unlock()

	next, _, _, _ := p.nextBeatAt(now)
	if want := now.Add(30 * time.Minute); !next.Equal(want) {
		t.Errorf("待重置期间下一拍 = %v，want %v", next, want)
	}

	cue.Reset()
	t.Cleanup(cue.Reset)
	cue.Post(cue.Cue{Source: "test", Key: "k", Text: "有事", Expire: now.Add(time.Hour)})
	next, _, _, _ = p.nextBeatAt(now)
	if want := now.Add(5 * time.Minute); !next.Equal(want) {
		t.Errorf("待重置 + 理由的下一拍 = %v，want %v", next, want)
	}

	p.mu.Lock()
	p.beatRetryAt = now.Add(time.Second)
	p.beatRetrySession = sess.ID
	p.mu.Unlock()
	next, _, _, _ = p.nextBeatAt(now)
	if want := now.Add(5 * time.Minute); !next.Equal(want) {
		t.Errorf("待重置 + 重试的下一拍 = %v，want %v", next, want)
	}

	// 另一条真人轮次把 lastBeat 推得更晚时，不能用更早的待重置时间回拨。
	p.mu.Lock()
	p.lastBeat = now.Add(time.Minute)
	p.pendingResetSession = "s"
	p.pendingResetAt = now
	p.mu.Unlock()
	next, _, _, _ = p.nextBeatAt(now)
	if want := now.Add(6 * time.Minute); !next.Equal(want) {
		t.Errorf("并发真人轮次后下一拍 = %v，want %v", next, want)
	}
}

// IM 真人轮次也要更新新鲜度、恢复基础间隔、解除旧暂停——这些不需要等会话解锁。
func TestIMTurnAppliesInteractiveState(t *testing.T) {
	p, _ := newInited(t, noTurn, map[string]any{
		"interval_minutes": 30, "min_minutes": 5, "max_minutes": 120, "dynamic": true,
	})
	now := time.Now()
	p.mu.Lock()
	p.lastBeat = now.Add(-10 * time.Minute)
	p.lastActive = now.Add(-time.Hour)
	p.cur = 45 * time.Minute
	p.adjusted = true
	p.base = 30 * time.Minute
	p.pausedUntil = now.Add(time.Hour)
	p.pausedAt = now.Add(-time.Hour)
	p.mu.Unlock()

	p.OnTurnEnd(context.Background(), plugin.TurnEndEvent{
		SessionID: "s", Origin: "telegram_bot", Interactive: true,
		StartedAt: now.Add(-time.Minute), EndedAt: now,
	})

	p.mu.Lock()
	cur, adjusted, paused, lastActive := p.cur, p.adjusted, p.pausedUntil, p.lastActive
	p.mu.Unlock()
	if cur != 30*time.Minute || adjusted {
		t.Errorf("IM 后节奏 = %v adjusted=%v，应恢复到基础间隔", cur, adjusted)
	}
	if !paused.IsZero() {
		t.Errorf("IM 后旧暂停仍在: %v", paused)
	}
	if !lastActive.Equal(now) {
		t.Errorf("IM 后 lastActive = %v，want %v", lastActive, now)
	}
	st := p.loadStateLocked()
	if st.IntervalSeconds != 1800 || st.Adjusted || !st.PausedUntil.IsZero() {
		t.Errorf("状态未落盘: interval=%d adjusted=%v paused=%v", st.IntervalSeconds, st.Adjusted, st.PausedUntil)
	}
}

// ErrTurnNotStarted 的回滚必须落盘：否则重启后这一拍像是发生过了，首拍一起消失。
func TestTurnNotStartedRollbackPersists(t *testing.T) {
	turn := func(context.Context, string, string) (string, error) {
		return "", plugin.ErrTurnNotStarted
	}
	p, store := newInited(t, turn, map[string]any{
		"interval_minutes": 60, "min_minutes": 5, "max_minutes": 120,
	})
	sess, err := store.Create()
	if err != nil {
		t.Fatal(err)
	}
	_ = store.SetLastActive(sess.ID, time.Now().Add(-time.Minute))

	now := time.Now()
	prevBeat, prevFirst := now.Add(-time.Minute), now.Add(4*time.Minute)
	p.mu.Lock()
	p.lastBeat = prevBeat
	p.firstBeatAt = prevFirst
	p.mu.Unlock()

	if err := p.beatAt(context.Background(), now); !errors.Is(err, plugin.ErrTurnNotStarted) {
		t.Fatalf("beatAt = %v，want ErrTurnNotStarted", err)
	}

	p.mu.Lock()
	lb, first := p.lastBeat, p.firstBeatAt
	p.mu.Unlock()
	if !lb.Equal(prevBeat) || !first.Equal(prevFirst) {
		t.Errorf("内存未回滚: lastBeat=%v firstBeatAt=%v", lb, first)
	}
	st := p.loadStateLocked()
	if !st.LastBeat.Equal(prevBeat) || !st.FirstBeatAt.Equal(prevFirst) {
		t.Errorf("磁盘未回滚: lastBeat=%v firstBeatAt=%v", st.LastBeat, st.FirstBeatAt)
	}
}

// 重启后首拍截止时刻仍在未来就保留；已过期则至少等宽限期，且不能早于当前最快间隔。
func TestResumeFirstBeatAcrossRestart(t *testing.T) {
	now := time.Now()
	p := &Plugin{cur: 30 * time.Minute, minIv: 5 * time.Minute}
	st := state{LastBeat: now.Add(-time.Minute), FirstBeatAt: now.Add(4 * time.Minute)}
	if got := p.resumeFirstBeat(st, time.Time{}, now); !got.Equal(st.FirstBeatAt) {
		t.Errorf("首拍截止时刻 = %v，want %v", got, st.FirstBeatAt)
	}

	// 首拍已过期，但最快间隔是 5 分钟、上次起点在 1 分钟前：至少等到 now+4m。
	st.FirstBeatAt = now.Add(-time.Minute)
	if got := p.resumeFirstBeat(st, time.Time{}, now); !got.Equal(now.Add(4 * time.Minute)) {
		t.Errorf("过期首拍 = %v，应不早于 now+4m", got)
	}

	// 起点已经远了：宽限期成立。
	st.LastBeat = now.Add(-10 * time.Minute)
	if got := p.resumeFirstBeat(st, time.Time{}, now); !got.Equal(now.Add(startupGrace)) {
		t.Errorf("过期首拍 = %v，应等宽限期 %v", got, startupGrace)
	}

	// 装好之后已经有人说过话：首拍过期，交回正常间隔。
	st = state{LastBeat: now.Add(-time.Minute), FirstBeatAt: now.Add(4 * time.Minute)}
	if got := p.resumeFirstBeat(st, now.Add(-30*time.Second), now); !got.IsZero() {
		t.Errorf("有人说话后首拍 = %v，want 零值", got)
	}
}

// 热重载把最快间隔调大后，旧的 5 分钟截止要按新下限重算。
func TestResumeFirstBeatRevalidatesMinInterval(t *testing.T) {
	now := time.Now()
	p := &Plugin{cur: 30 * time.Minute, minIv: 15 * time.Minute}
	st := state{LastBeat: now.Add(-time.Minute), FirstBeatAt: now.Add(4 * time.Minute)}
	got := p.resumeFirstBeat(st, time.Time{}, now)
	if want := now.Add(14 * time.Minute); !got.Equal(want) {
		t.Errorf("最快间隔调大后首拍 = %v，want %v", got, want)
	}
}

// 基础间隔调小后，首拍也不能晚于当前间隔。
func TestResumeFirstBeatCappedByCurrentInterval(t *testing.T) {
	now := time.Now()
	p := &Plugin{cur: 2 * time.Minute, minIv: 5 * time.Minute}
	st := state{LastBeat: now.Add(-time.Minute), FirstBeatAt: now.Add(4 * time.Minute)}
	got := p.resumeFirstBeat(st, time.Time{}, now)
	if want := now.Add(time.Minute); !got.Equal(want) {
		t.Errorf("基础间隔调小后首拍 = %v，want %v", got, want)
	}
}

// 间隔一律取整到分钟：三个间隔配置项的单位都是分钟，亚分钟的精度用户表达不出来。
func TestNormalizeRoundsToMinutes(t *testing.T) {
	p := &Plugin{minIv: 5 * time.Minute, maxIv: 120 * time.Minute}
	cases := []struct {
		in   time.Duration
		want time.Duration
	}{
		{16*time.Minute + 52*time.Second + 500*time.Millisecond, 17 * time.Minute},
		{37*time.Minute + 58*time.Second + 125*time.Millisecond, 38 * time.Minute},
		{7*time.Minute + 30*time.Second, 8 * time.Minute}, // 半分钟向上取
		{30 * time.Minute, 30 * time.Minute},
		{time.Second, 5 * time.Minute},         // 取整后小于下限，限幅
		{300 * time.Minute, 120 * time.Minute}, // 超过上限，限幅
	}
	for _, c := range cases {
		if got := p.normalize(c.in); got != c.want {
			t.Errorf("normalize(%v) = %v，期望 %v", c.in, got, c.want)
		}
	}
}

// 空闲衰减每次乘 1.5，而 Duration 是纳秒精度的整数：不取整的话
// 5m → 7m30s → 11m15s → 16m52.5s → 37m58.125s，越衰减越"精确"，
// 最后落到一个谁也没配过的数上。这是实际跑出来的回归。
func TestDecayStaysOnWholeMinutes(t *testing.T) {
	p := &Plugin{dynamic: true, minIv: 5 * time.Minute, maxIv: 120 * time.Minute, cur: 5 * time.Minute}
	p.lastActive = time.Now().Add(-24 * time.Hour)

	seen := []time.Duration{p.cur}
	for range 20 {
		p.maybeDecay()
		if p.cur%time.Minute != 0 {
			t.Fatalf("衰减出了不足一分钟的零头：%v（路径 %v）", p.cur, seen)
		}
		seen = append(seen, p.cur)
	}
	if p.cur != p.maxIv {
		t.Fatalf("衰减最终应封顶在最慢间隔，得到 %v", p.cur)
	}
}

// 见人恢复常态：真人轮次把衰减或调慢出来的节奏拉回基础值并落盘；
// 比基础值快的设定保留——热聊中调快的节奏不该被一条新消息打回去。
func TestTurnEndRestoresBaseline(t *testing.T) {
	p, _ := newInited(t, noTurn, map[string]any{"interval_minutes": 30})

	p.mu.Lock()
	p.cur, p.adjusted = 90*time.Minute, true
	p.mu.Unlock()
	p.OnTurnEnd(context.Background(), plugin.TurnEndEvent{Interactive: true, EndedAt: time.Now()})
	p.mu.Lock()
	cur, adjusted := p.cur, p.adjusted
	st := p.loadStateLocked()
	p.mu.Unlock()
	if cur != 30*time.Minute || adjusted {
		t.Fatalf("真人轮次后应恢复基础节奏，得到 %v adjusted=%v", cur, adjusted)
	}
	if st.IntervalSeconds != int(30*time.Minute/time.Second) || st.Adjusted {
		t.Fatalf("恢复基础节奏要落盘，state=%+v", st)
	}

	p.mu.Lock()
	p.cur, p.adjusted = 10*time.Minute, true
	p.mu.Unlock()
	p.OnTurnEnd(context.Background(), plugin.TurnEndEvent{Interactive: true, EndedAt: time.Now()})
	p.mu.Lock()
	cur, adjusted = p.cur, p.adjusted
	p.mu.Unlock()
	if cur != 10*time.Minute || !adjusted {
		t.Fatalf("快于基础值的设定不该被打回，得到 %v adjusted=%v", cur, adjusted)
	}
}

// 暂停到点后的第一拍是「睡醒」：节奏恢复基础值（快慢都不保留），暂停记录清除。
func TestBeatWakesFromPauseToBaseline(t *testing.T) {
	p, _ := newInited(t, noTurn, map[string]any{"interval_minutes": 30})
	p.mu.Lock()
	p.cur, p.adjusted = 15*time.Minute, true
	p.pausedUntil, p.pausedAt = time.Now().Add(-time.Minute), time.Now().Add(-8*time.Hour)
	p.mu.Unlock()

	p.beat(context.Background())

	p.mu.Lock()
	cur, adjusted, paused := p.cur, p.adjusted, p.pausedUntil
	p.mu.Unlock()
	if cur != 30*time.Minute || adjusted {
		t.Fatalf("睡醒应恢复基础节奏，得到 %v adjusted=%v", cur, adjusted)
	}
	if !paused.IsZero() {
		t.Fatal("睡醒后暂停记录应清除")
	}
}

// 停机期间暂停到点：重启等同睡醒，节奏回基础值，不让睡前的节奏越过暂停期存活。
func TestInitWakesFromExpiredPause(t *testing.T) {
	store := mustStore(t, t.TempDir())
	stateDir := t.TempDir()
	ictx := plugin.InitContext{
		StateDir: stateDir, Sessions: store, RunTurn: noTurn,
		NewSession: func() (string, error) { m, err := store.Create(); return m.ID, err },
	}
	persistState(stateDir, state{
		IntervalSeconds: int(90 * time.Minute / time.Second),
		Adjusted:        true,
		LastBeat:        time.Now().Add(-9 * time.Hour),
		PausedUntil:     time.Now().Add(-time.Hour),
		PausedAt:        time.Now().Add(-9 * time.Hour),
	})

	p := New()
	if err := p.Init(ictx, map[string]any{"interval_minutes": 30}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Stop)
	p.Stop()

	p.mu.Lock()
	cur, adjusted, paused := p.cur, p.adjusted, p.pausedUntil
	p.mu.Unlock()
	if cur != 30*time.Minute || adjusted {
		t.Fatalf("停机期间暂停到点，重启应恢复基础节奏，得到 %v adjusted=%v", cur, adjusted)
	}
	if !paused.IsZero() {
		t.Fatal("已到点的暂停不该复活")
	}
}

// TurnPrompt 亮出当前节奏；暂停时改报暂停；固定节奏不注入（调整会被拒绝，
// 亮出来只会诱导模型去调）。
func TestTurnPrompt(t *testing.T) {
	p, _ := newInited(t, noTurn, map[string]any{"interval_minutes": 30})
	out, err := p.TurnPrompt(context.Background(), plugin.TurnEvent{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "30 分钟") || !strings.Contains(out, "set_heartbeat_interval") {
		t.Fatalf("应亮出当前节奏与调整途径: %q", out)
	}

	p.mu.Lock()
	p.pausedUntil = time.Now().Add(2 * time.Hour)
	p.mu.Unlock()
	out, _ = p.TurnPrompt(context.Background(), plugin.TurnEvent{})
	if !strings.Contains(out, "暂停") {
		t.Fatalf("暂停期间应报暂停: %q", out)
	}

	ps, _ := newInited(t, noTurn, map[string]any{"interval_minutes": 30, "dynamic": false})
	out, _ = ps.TurnPrompt(context.Background(), plugin.TurnEvent{})
	if out != "" {
		t.Fatalf("固定节奏不该注入: %q", out)
	}
}
