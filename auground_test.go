package main

import (
	"testing"
	"time"
)

// Codex 的反例: 50/49/48 只有 50 那张能刷, 刷出 55 的概率八成、45 两成 → 刷它更好(有 49 兜底)
func TestRerollEVCounterexample(t *testing.T) {
	pool := []float64{0.55, 0.55, 0.55, 0.55, 0.55, 0.55, 0.55, 0.55, 0.45, 0.45}
	gain := rerollEV([]float64{0.50, 0.49, 0.48}, []bool{true, false, false}, pool, nil)
	if gain[0] < 0.03 { // 期望 0.8*0.55+0.2*0.49=0.538, 比 0.50 多 3.8 个点
		t.Errorf("推荐卡也应建议刷: gain=%v", gain)
	}
	// 平常情况: 非推荐卡能刷, 刷了只会更好或不变
	pool2 := []float64{0.44, 0.46, 0.48, 0.50, 0.52, 0.54, 0.56}
	g2 := rerollEV([]float64{0.53, 0.47, 0.45}, []bool{false, true, true}, pool2, nil)
	if g2[1] <= 0 || g2[2] <= 0 {
		t.Errorf("非推荐卡刷新期望应为正: %v", g2)
	}
	if g := rerollEV([]float64{0.53, 0.47, 0.45}, []bool{false, false, false}, pool2, nil); g[1] != 0 {
		t.Errorf("刷过的卡不该有收益: %v", g)
	}
}

func TestRerollEVSpeed(t *testing.T) {
	pool := make([]float64, 90)
	for i := range pool {
		pool[i] = 0.45 + float64(i)*0.001
	}
	t0 := time.Now()
	rerollEV([]float64{0.50, 0.49, 0.48}, []bool{true, true, true}, pool, nil)
	if d := time.Since(t0); d > 300*time.Millisecond {
		t.Errorf("三张都能刷、卡池 90 张算了 %v, 太慢", d)
	} else {
		t.Logf("三张都能刷、卡池 90 张: %v", d)
	}
}

func TestNoteScreen(t *testing.T) {
	session.setForTest(func(s *sessionState) {
		s.gameID, s.gameTime, s.myLevel = 4242, 20, 3
	})
	if r := noteScreen([]string{"a", "b", "c"}); r != 1 {
		t.Fatalf("第一屏 = %d", r)
	}
	if r := noteScreen([]string{"a", "b", "d"}); r != 1 { // 刷新了一张: 还是第一屏
		t.Fatalf("刷新后应还是第一屏, 得到 %d", r)
	}
	if r := noteScreen([]string{"e", "f", "g"}); r != 0 { // 等级 3 还不能有第二屏 → 不确定
		t.Fatalf("等级不够应为不确定, 得到 %d", r)
	}
	session.setForTest(func(s *sessionState) { s.myLevel = 8 })
	if r := noteScreen([]string{"e", "f", "h"}); r != 2 {
		t.Fatalf("第二屏 = %d", r)
	}
	if s := seenAugs(); len(s) != 8 {
		t.Errorf("见过的卡 %v", s)
	}
	// 三张全刷了(和之前都不重叠, 等级不够出新一屏): 先暂放, 3 秒后并进上一屏, 不会多数出一屏
	session.setForTest(func(s *sessionState) {
		s.gameID, s.gameTime, s.myLevel = 4244, 20, 3
	})
	noteScreen([]string{"a", "b", "c"})
	if r := noteScreen([]string{"p", "q", "r"}); r != 0 {
		t.Fatalf("全刷后应暂不确定, 得到 %d", r)
	}
	augScreens.Lock()
	augScreens.pendAt = time.Now().Add(-4 * time.Second)
	augScreens.Unlock()
	if r := noteScreen([]string{"p", "q", "r"}); r != 1 {
		t.Fatalf("等级一直没跟上: 应并进第一屏, 得到 %d", r)
	}
	session.setForTest(func(s *sessionState) { s.myLevel = 7 })
	if r := noteScreen([]string{"s", "t", "u"}); r != 2 {
		t.Fatalf("7 级的新一屏应是第二屏, 得到 %d", r)
	}
	// 中途打开程序(第一屏在开局 90 秒之后才看到): 不确定
	session.setForTest(func(s *sessionState) {
		s.gameID, s.gameTime = 4343, 600
	})
	if r := noteScreen([]string{"x", "y", "z"}); r != 0 {
		t.Fatalf("中途打开应不确定, 得到 %d", r)
	}
}

func TestStageAdj(t *testing.T) {
	a := &dbAug{Stage: &[4]float64{0.02, 0.01, -0.01, -0.03}, StageW: &[4]float64{0.4, 0.3, 0.2, 0.1}}
	// 平均 = 0.008+0.003-0.002-0.003 = 0.006 → 第 1 屏 +0.014, 第 4 屏 -0.036
	if d := stageAdj(a, 1); d < 0.0139 || d > 0.0141 {
		t.Errorf("第 1 屏修正 %v", d)
	}
	if d := stageAdj(a, 4); d > -0.0359 || d < -0.0361 {
		t.Errorf("第 4 屏修正 %v", d)
	}
	if stageAdj(a, 0) != 0 || stageAdj(nil, 1) != 0 {
		t.Error("不确定第几屏/没数据应为 0")
	}
}

// 心之钢贴纸跟着卡位走: 刷带贴纸的卡, 刷出来的新卡也带贴纸, 不能当成刷掉了贴纸
func TestRerollEVSticker(t *testing.T) {
	pool := []float64{0.47, 0.48, 0.49, 0.50, 0.51, 0.52, 0.48, 0.49}
	vals := []float64{0.49 + 0.012, 0.505, 0.50} // 第一张带伊泽瑞尔贴纸(估值已含 +1.2)
	can := []bool{true, false, false}
	plain := rerollEV(vals, can, pool, nil)
	slot := rerollEVSlots(vals, can, pool, nil, []float64{0.012, 0, 0})
	if slot[0] <= plain[0] {
		t.Errorf("贴纸跟着卡位时刷新收益应更大: %v vs %v", slot, plain)
	}
}

// 16.22「超级粉丝」(Worlds): 等级上限 21, 21 级会多出第 5 屏, 首帧就要稳定认出第 5 屏而不是卡 3 秒才并进上一屏
func TestNoteScreenWorlds(t *testing.T) {
	defer func() {
		headliner.Lock()
		headliner.game, headliner.band = 0, ""
		headliner.Unlock()
	}()
	session.setForTest(func(s *sessionState) {
		s.gameID, s.gameTime, s.myLevel = 5151, 20, 3
	})
	headliner.Lock()
	headliner.game, headliner.band = 5151, "Worlds"
	headliner.Unlock()

	noteScreen([]string{"a1", "a2", "a3"})
	session.setForTest(func(s *sessionState) { s.myLevel = 7 })
	noteScreen([]string{"b1", "b2", "b3"})
	session.setForTest(func(s *sessionState) { s.myLevel = 11 })
	noteScreen([]string{"c1", "c2", "c3"})
	session.setForTest(func(s *sessionState) { s.myLevel = 15 })
	noteScreen([]string{"d1", "d2", "d3"})

	// 20 级时还没解锁第 5 屏: 不确定
	session.setForTest(func(s *sessionState) { s.myLevel = 20 })
	if r := noteScreen([]string{"e1", "e2", "e3"}); r != 0 {
		t.Fatalf("20 级未满 21 级不应算第 5 屏, 得到 %d", r)
	}
	// 到 21 级首帧立即解锁第 5 屏(分轮修正返回 4, 屏记录有 5 屏供计分板第 5 格匹配)
	session.setForTest(func(s *sessionState) { s.myLevel = 21 })
	if r := noteScreen([]string{"e1", "e2", "e3"}); r != 4 {
		t.Fatalf("超级粉丝 21 级第 5 屏分轮修正应按 4 算, 得到 %d", r)
	}
	screens, rel, _ := screenCards()
	if !rel || len(screens) != 5 {
		t.Fatalf("超级粉丝 21 级应可靠记录 5 屏: rel=%v len=%d", rel, len(screens))
	}
	// 非超级粉丝局仍以 4 屏为上限
	headliner.Lock()
	headliner.game, headliner.band = 5152, ""
	headliner.Unlock()
	session.setForTest(func(s *sessionState) {
		s.gameID, s.gameTime, s.myLevel = 5152, 20, 21
	})
	noteScreen([]string{"a1", "a2", "a3"})
	noteScreen([]string{"b1", "b2", "b3"})
	noteScreen([]string{"c1", "c2", "c3"})
	noteScreen([]string{"d1", "d2", "d3"})
	if r := noteScreen([]string{"e1", "e2", "e3"}); r != 0 {
		t.Fatalf("普通局 21 级不应超出 4 屏, 得到 %d", r)
	}
}

// K/DA 乐队(4.0): 集齐 4 小卡多得一个海克斯, 允许超当前等级常规上限 1 屏并支持第 5 屏; 开局接口稍晚(gt<=180 && lvl<=6)仍可靠
func TestNoteScreenKDAAndEarlyFallback(t *testing.T) {
	defer func() {
		headliner.Lock()
		headliner.game, headliner.band = 0, ""
		headliner.Unlock()
	}()
	// K/DA 在 15 级即可解锁第 5 屏
	session.setForTest(func(s *sessionState) {
		s.gameID, s.gameTime, s.myLevel = 5252, 20, 3
	})
	headliner.Lock()
	headliner.game, headliner.band = 5252, "KDA"
	headliner.Unlock()

	if r := noteScreen([]string{"k1", "k2", "k3"}); r != 1 {
		t.Fatalf("K/DA 第 1 屏应为 1, 得到 %d", r)
	}
	// 7 级集齐 4 小卡提前拿到第 3 屏(常规 7 级只有 2 屏, K/DA 允许 +1 屏)
	session.setForTest(func(s *sessionState) { s.myLevel = 7 })
	if r := noteScreen([]string{"k4", "k5", "k6"}); r != 2 {
		t.Fatalf("K/DA 第 2 屏应为 2, 得到 %d", r)
	}
	if r := noteScreen([]string{"k7", "k8", "k9"}); r != 3 {
		t.Fatalf("K/DA 7 级额外屏应立即算第 3 屏, 得到 %d", r)
	}
	session.setForTest(func(s *sessionState) { s.myLevel = 15 })
	if r := noteScreen([]string{"k10", "k11", "k12"}); r != 4 {
		t.Fatalf("K/DA 第 4 屏应为 4, 得到 %d", r)
	}
	if r := noteScreen([]string{"k13", "k14", "k15"}); r != 4 {
		t.Fatalf("K/DA 15 级第 5 屏分轮修正应按 4 算, 得到 %d", r)
	}
	screens, rel, _ := screenCards()
	if !rel || len(screens) != 5 {
		t.Fatalf("K/DA 应可靠记录 5 屏: rel=%v len=%d", rel, len(screens))
	}

	// 开局接口稍晚(gt=120s, lvl=5 <= 6): 仍应判定为可靠第 1 屏
	headliner.Lock()
	headliner.game, headliner.band = 5253, ""
	headliner.Unlock()
	session.setForTest(func(s *sessionState) {
		s.gameID, s.gameTime, s.myLevel = 5253, 120, 5
	})
	if r := noteScreen([]string{"e1", "e2", "e3"}); r != 1 {
		t.Fatalf("gt=120s lvl=5 应兜底判为可靠第 1 屏, 得到 %d", r)
	}
}
