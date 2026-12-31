package main

import (
	"strings"
	"testing"
	"time"
)

// 自动风格: 比同局同职业平均死得多 → 稳健; 少 → 激进; 不到 6 场 → 均衡
func TestStyleFromHistory(t *testing.T) {
	mk := func(myDeaths int) []styleGame {
		var gs []styleGame
		for i := 0; i < 10; i++ {
			g := styleGame{ID: int64(i), At: int64(1000 - i), Class: "marksman", Deaths: myDeaths, Minutes: 20}
			for j := 0; j < 9; j++ {
				cls := []string{"marksman", "tank", "mage"}[j%3]
				d := map[string]int{"marksman": 6, "tank": 9, "mage": 6}[cls]
				g.Others = append(g.Others, styleOther{cls, d})
			}
			gs = append(gs, g)
		}
		return gs
	}
	if r, why := styleFromHistory(mk(9)); r > -0.3 {
		t.Errorf("每局死 9 次(同职业平均 6)应偏稳健: %.2f %s", r, why)
	} else {
		t.Logf("死得多: %.2f %s", r, why)
	}
	if r, why := styleFromHistory(mk(3)); r < 0.3 {
		t.Errorf("每局死 3 次应偏激进: %.2f %s", r, why)
	} else {
		t.Logf("死得少: %.2f %s", r, why)
	}
	if r, _ := styleFromHistory(mk(9)[:4]); r != 0 {
		t.Errorf("不到 6 场应为 0: %.2f", r)
	}
}

// 手选风格: 稳健前三件里有防御/保命装, 激进的防御装更少
func TestItemPlanStyle(t *testing.T) {
	setDB(recoLoadDB())
	if curDB() == nil {
		t.Skip("没有推荐库")
	}
	defer func() {
		setBuildStyleForTest("")
	}()
	plan := func(style string, champ int) *itemPlan {
		setBuildStyleForTest(style)
		session.setForTest(func(st *sessionState) {
			st.variant = map[int]string{}
			st.myChamp, st.gameMode, st.queueID, st.augPicked = champ, "KIWI", 0, nil
			st.ally, st.enemy, st.liveBoost, st.liveReasons, st.liveDmg = nil, nil, nil, nil, false
			st.myItems, st.myItemsOK, st.myGold = []int{1001}, true, 500
			st.liveOK, st.liveAt = true, time.Now()
		})
		return computeItemPlan()
	}
	defIn3 := func(p *itemPlan) (int, []string) {
		n := 0
		var names []string
		for _, r := range p.Rows {
			if r.State == "owned" || len(names) >= 4 {
				continue
			}
			names = append(names, itemName(r.ID))
			if len(names) <= 3 && !curDB().Items[r.ID].Boots && (itemDefShare(r.ID) >= 0.5 || itemIsSelfProtect(r.ID, curDB().Items[r.ID])) {
				n++
			}
		}
		return n, names
	}
	for _, champ := range []int{222, 145, 103, 240} { // 金克丝 卡莎 阿狸 克烈
		ps, pa := plan("safe", champ), plan("aggr", champ)
		ns, ls := defIn3(ps)
		na, la := defIn3(pa)
		t.Logf("%s 稳健(%s; %s): %v | 激进: %v", champByID(champ).Title, ps.Style, ps.StyleNote, ls, la)
		if ns == 0 {
			t.Errorf("%s 稳健前三件应有防御/保命装: %v", champByID(champ).Title, ls)
		}
		if na > ns {
			t.Errorf("%s 激进的防御装不该比稳健多: %v vs %v", champByID(champ).Title, la, ls)
		}
	}
}

// 逐局算同局同职业的预期(Codex 的反例: 跨局合并会把同职业扎堆的局放大)
func TestStylePerGameExpectation(t *testing.T) {
	var gs []styleGame
	for i := 0; i < 3; i++ { // 同职业只有一个对照: 对方死 2 次, 我死 4 次
		g := styleGame{ID: int64(i), Class: "mage", Deaths: 4, Minutes: 10}
		g.Others = append(g.Others, styleOther{"mage", 2})
		for j := 0; j < 8; j++ {
			g.Others = append(g.Others, styleOther{"tank", 5})
		}
		gs = append(gs, g)
	}
	for i := 3; i < 6; i++ { // 四个同职业对照, 每人死 10 次, 我死 9 次
		g := styleGame{ID: int64(i), Class: "mage", Deaths: 9, Minutes: 10}
		for j := 0; j < 4; j++ {
			g.Others = append(g.Others, styleOther{"mage", 10})
		}
		for j := 0; j < 5; j++ {
			g.Others = append(g.Others, styleOther{"tank", 5})
		}
		gs = append(gs, g)
	}
	r, why := styleFromHistory(gs)
	t.Logf("%.3f %s", r, why)
	if !strings.Contains(why, "1.08") {
		t.Errorf("逐局预期 = 3×2+3×10 = 36, 我 = 39, 比值应为 1.08: %s", why)
	}
}

// 稳健 + 待买只剩一两件: 不能越界(Codex 审出的 todoIdx[3:])
func TestItemPlanStyleFewLeft(t *testing.T) {
	setDB(recoLoadDB())
	if curDB() == nil {
		t.Skip("没有推荐库")
	}
	setBuildStyleForTest("safe")
	defer func() {
		setBuildStyleForTest("")
	}()
	for _, items := range [][]int{{3031, 3046, 3094, 6672, 3006}, {3031, 3046, 3094, 6672}, {3031}} {
		session.setForTest(func(st *sessionState) {
			st.myChamp, st.gameMode, st.queueID, st.augPicked = 222, "KIWI", 0, nil
			st.ally, st.enemy, st.liveBoost, st.liveReasons, st.liveDmg = nil, nil, nil, nil, false
			st.myItems, st.myItemsOK, st.myGold = items, true, 0
			st.liveOK, st.liveAt = true, time.Now()
		})
		if p := computeItemPlan(); p == nil {
			t.Fatalf("没有计划: %v", items)
		}
	}
}

// 时长归一 + 前排实时阵亡门槛: 单场 30 分钟长局不应主导 5 场 10 分钟局; 前排 4 死/均 2.5 不误拉稳健
func TestStyleDurationNormAndFrontlineGate(t *testing.T) {
	setDB(recoLoadDB())
	if curDB() == nil {
		t.Skip("没有推荐库")
	}
	setBuildStyleForTest("")
	// 5 场 10 分钟局: 我 2 死, 同职业 5 死(每10分比值远 < 1); 1 场 30 分钟局: 我 18 死, 同职业 15 死
	// 未按时长归一时总死 28 vs 40 (0.70); 按每10分归一后我 10+6=16 vs 25+5=30 (0.53), 不被单场长局大幅拉偏
	var gs []styleGame
	for i := 0; i < 5; i++ {
		gs = append(gs, styleGame{ID: int64(i + 1), Class: "mage", Deaths: 2, Minutes: 10, Others: []styleOther{{"mage", 5}}})
	}
	gs = append(gs, styleGame{ID: 6, Class: "mage", Deaths: 18, Minutes: 30, Others: []styleOther{{"mage", 15}}})
	rho, why := styleFromHistory(gs)
	if rho < 0.30 {
		t.Errorf("按每 10 分钟归一后 5 场低死应显著偏激进(>=0.30): rho=%.3f %s", rho, why)
	}
	// 前排坦克(阿木木 32) 开局 8 分钟死 4 次(全场均 2.5, 比值 1.6): 不应触发 -0.3; 后排(拉克丝 99) 同数据应触发
	styleState.Lock()
	origGames, origLoaded := styleState.games, styleState.loaded
	styleState.games, styleState.loaded = nil, true
	styleState.Unlock()
	defer func() {
		styleState.Lock()
		styleState.games, styleState.loaded = origGames, origLoaded
		styleState.Unlock()
	}()
	rTank, _ := buildStyleFor(champByID(32), 4, 2.5, 480)
	rMage, _ := buildStyleFor(champByID(99), 4, 2.5, 480)
	if rTank != 0 {
		t.Errorf("前排 4 死/均 2.5(1.6x) 不应被误拉稳健: %.2f", rTank)
	}
	if rMage > -0.25 {
		t.Errorf("后排 4 死/均 2.5(1.6x) 应拉向稳健: %.2f", rMage)
	}
}
