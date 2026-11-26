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
		lcuAuto.Lock()
		lcuAuto.BuildStyle = ""
		lcuAuto.Unlock()
	}()
	plan := func(style string, champ int) *itemPlan {
		lcuAuto.Lock()
		lcuAuto.BuildStyle = style
		lcuAuto.Unlock()
		reco.Lock()
		reco.variant = map[int]string{}
		reco.myChamp, reco.gameMode, reco.queueID, reco.augPicked = champ, "KIWI", 0, nil
		reco.ally, reco.enemy, reco.liveBoost, reco.liveReasons, reco.liveDmg = nil, nil, nil, nil, false
		reco.myItems, reco.myItemsOK, reco.myGold = []int{1001}, true, 500
		reco.liveOK, reco.liveAt = true, time.Now()
		reco.Unlock()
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
			if len(names) <= 3 && !curDB().Items[r.ID].Boots && itemDefShare(r.ID) >= 0.5 {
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
	lcuAuto.Lock()
	lcuAuto.BuildStyle = "safe"
	lcuAuto.Unlock()
	defer func() {
		lcuAuto.Lock()
		lcuAuto.BuildStyle = ""
		lcuAuto.Unlock()
	}()
	for _, items := range [][]int{{3031, 3046, 3094, 6672, 3006}, {3031, 3046, 3094, 6672}, {3031}} {
		reco.Lock()
		reco.myChamp, reco.gameMode, reco.queueID, reco.augPicked = 222, "KIWI", 0, nil
		reco.ally, reco.enemy, reco.liveBoost, reco.liveReasons, reco.liveDmg = nil, nil, nil, nil, false
		reco.myItems, reco.myItemsOK, reco.myGold = items, true, 0
		reco.liveOK, reco.liveAt = true, time.Now()
		reco.Unlock()
		if p := computeItemPlan(); p == nil {
			t.Fatalf("没有计划: %v", items)
		}
	}
}
