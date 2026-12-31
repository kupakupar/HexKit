package main

import (
	"testing"
	"time"
)

// 用内嵌推荐库核对: 钱够多件时连续标「可以买」, 第一件买不起的「还差」扣掉了前面的花费, 小件只抵扣一次
func TestItemPlanBudget(t *testing.T) {
	setDB(recoLoadDB())
	if curDB() == nil {
		t.Skip("没有推荐库")
	}
	session.setForTest(func(st *sessionState) {
		st.variant = map[int]string{}
	})
	setup := func(items []int, gold float64, mode string) *itemPlan {
		session.setForTest(func(st *sessionState) {
			st.myChamp, st.gameMode, st.queueID = 222, mode, 0
			st.myItems, st.myItemsOK, st.myGold = items, true, gold
			st.liveOK, st.liveAt = true, time.Now()
		})
		return computeItemPlan()
	}
	for _, tc := range []struct {
		name  string
		items []int
		gold  float64
		mode  string
	}{
		{"海克斯 开局 8000 金", nil, 8000, "KIWI"},
		{"海克斯 两把暴风大剑 3000 金", []int{1038, 1038}, 3000, "KIWI"},
		{"海克斯 已有一件成装+鞋 0 金", []int{3032, 3006}, 0, "KIWI"},
		{"训练模式 20000 金", nil, 20000, "PRACTICETOOL"},
		{"背包满(5 红水晶+1 暴风大剑) 20000 金", []int{1028, 1028, 1028, 1028, 1028, 1038}, 20000, "KIWI"},
	} {
		p := setup(tc.items, tc.gold, tc.mode)
		if p == nil {
			t.Fatalf("%s: 没有出装计划", tc.name)
		}
		t.Logf("== %s (来源 %s, live=%v, 备注 %q)", tc.name, p.Src, p.Live, p.Note)
		spent, blocked, sawFull := 0, false, false
		for _, r := range p.Rows {
			t.Logf("  %-6s %-10s cost=%-5d afford=%-5v short=%-5d full=%v", r.State, curDB().Items[r.ID].Name, r.Cost, r.Afford, r.Short, r.Full)
			if r.State == "owned" || r.State == "swap" {
				continue
			}
			switch {
			case r.Afford:
				if blocked {
					t.Errorf("%s: 买不起的后面又出现可以买", tc.name)
				}
				spent += r.Cost
			case !blocked:
				blocked = true
				if r.Full {
					sawFull = true
					continue
				}
				if want := spent + r.Cost - int(tc.gold); r.Short != want {
					t.Errorf("%s: 还差 %d, 应为 %d", tc.name, r.Short, want)
				}
			}
		}
		if len(tc.items) == 6 && !sawFull {
			t.Errorf("%s: 背包满时应该有一件标「背包满了」", tc.name)
		}
		if spent > int(tc.gold) {
			t.Errorf("%s: 累计花费 %d 超过金币 %d", tc.name, spent, int(tc.gold))
		}
	}
}

// 173 英雄 P0-1 不变量: 强插反制装绝不给纯 AD 塞法穿/纯 AP 装, 绝不给纯 AP 塞穿甲/纯 AD 装(如巨蛇之牙/无穷饥渴)
func TestItemPlanNoCrossDamageForceInsert(t *testing.T) {
	t.Setenv("HEXKIT_DATADIR", t.TempDir())
	prevAuto := lcuAutoGet()
	lcuAutoUpdate(func(f *lcuAutoFlags) { f.BuildStyle = "" })
	styleState.Lock()
	prevStyleGames, prevStyleLoaded := styleState.games, styleState.loaded
	styleState.games, styleState.loaded = nil, true
	styleState.Unlock()
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	defer func() {
		lcuAutoUpdate(func(f *lcuAutoFlags) { *f = prevAuto })
		styleState.Lock()
		styleState.games, styleState.loaded = prevStyleGames, prevStyleLoaded
		styleState.Unlock()
		session.setForTest(func(st *sessionState) {
			st.variant = map[int]string{}
			st.ally, st.enemy, st.liveBoost, st.liveReasons, st.liveDmg, st.liveThreat = nil, nil, nil, nil, false, nil
			st.myItems, st.augPicked = nil, nil
		})
	}()
	for _, c := range db.Champions {
		v := c.pickVariant("", true)
		if v == nil || len(v.Core) == 0 {
			continue
		}
		myDmg := coreDmg(c, v.Core[0].IDs)
		if myDmg != "ad" && myDmg != "ap" {
			continue
		}
		coreSet := map[string]bool{}
		for _, id := range v.Core[0].IDs {
			coreSet[id] = true
		}
		session.setForTest(func(st *sessionState) {
			st.variant = map[int]string{}
			st.myChamp, st.gameMode, st.queueID, st.augPicked = c.ID, "KIWI", 3270, nil
			st.myItems, st.myItemsOK, st.myGold = nil, true, 0
			st.ally = []int{222, 99, 61, 89}
			st.enemy = []int{32, 54, 16, 267, 89} // 多坦多控多回复
			st.liveBoost = map[string]float64{"mpen": 2.0, "armpen": 2.0, "tenacity": 2.0, "pctdmg": 2.0}
			st.liveReasons = nil
			st.liveDmg = true
			st.liveThreat = nil
			st.liveOK, st.liveAt = true, time.Now()
		})
		p := computeItemPlan()
		if p == nil {
			continue
		}
		for _, r := range p.Rows {
			if coreSet[r.ID] {
				continue
			}
			it := db.Items[r.ID]
			if it == nil || it.Boots {
				continue
			}
			if !itemMatchesDmg(it, myDmg) {
				// 仅当该装备不在本英雄常规流派榜单里(即被 forceBoost 强插出来的)才算跨系强插违规
				inVariant := false
				for _, vv := range c.Variants {
					for _, rows := range [][]statRow{vv.Core, vv.Next, vv.Situ} {
						for _, row := range rows {
							for _, id := range row.IDs {
								inVariant = inVariant || id == r.ID
							}
						}
					}
				}
				if !inVariant {
					t.Errorf("%s(myDmg=%s): 被强插了跨系装备 %s(%s, tags=%v)", c.Title, myDmg, r.ID, it.Name, it.Tags)
				}
			}
		}
	}
}

// P1-6: 800 金便宜重伤小件先挂 + 1 行局势摘要 + 6 格满时二级配件合成预购
func TestItemPlanGrievousThreatAndFullBagCombine(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	defer func() {
		session.setForTest(func(st *sessionState) {
			st.variant = map[int]string{}
			st.ally, st.enemy, st.liveBoost, st.liveReasons, st.liveDmg, st.liveThreat = nil, nil, nil, nil, false, nil
			st.myItems, st.augPicked = nil, nil
		})
	}()
	// 1. 拉克丝(AP) 面对索拉卡+娜美, 队友无重伤, 900 金 → GrievousNow 提示先挂 800 金湮灭宝珠(3916) + ThreatNote
	session.setForTest(func(st *sessionState) {
		st.variant = map[int]string{}
		st.myChamp, st.gameMode, st.queueID, st.augPicked = 99, "KIWI", 3270, nil
		st.ally, st.enemy = []int{222, 61, 89, 54}, []int{16, 267, 7, 103, 54}
		st.liveBoost, st.liveReasons, st.liveDmg = nil, nil, false
		st.liveThreat = &liveThreat{AP: 0.72, AD: 0.25, Name: "乐芙兰", Class: "assassin", Magic: true, Ratio: 1.8, Kills: 8, Deaths: 2, KDA: "8/2/3", Healers: 2}
		st.myItems, st.myItemsOK, st.myGold = []int{3020}, true, 900
		st.liveOK, st.liveAt = true, time.Now()
	})
	p := computeItemPlan()
	if p == nil || p.GrievousNow == "" || p.ThreatNote == "" {
		t.Fatalf("应输出 GrievousNow 与 ThreatNote: griev=%q threat=%q", p.GrievousNow, p.ThreatNote)
	}
	// 身上已有湮灭宝珠(3916) 后不再提示
	session.setForTest(func(st *sessionState) { st.myItems = []int{3020, 3916} })
	if p2 := computeItemPlan(); p2.GrievousNow != "" {
		t.Errorf("已有湮灭宝珠不应再提示挂重伤小件: %q", p2.GrievousNow)
	}
	// 队友已有重伤时不再提示
	session.setForTest(func(st *sessionState) {
		st.myItems = []int{3020}
		st.liveThreat.AllyGrievous = true
	})
	if p3 := computeItemPlan(); p3.GrievousNow != "" {
		t.Errorf("队友已有重伤不应再提示挂重伤小件: %q", p3.GrievousNow)
	}

	// 2. 6 格满但身上有 3157(中娅) 或 6655(卢登) 的初级小件: 合成二级配件(遗失的章节 3802, 配方含 1052/1027/2022) 会消耗小件不超 6 格 → 应提示可先买
	// 找一个含二级配件(有 From 子小件)的成装直接测 buyNowFit
	var targetID, midComp, leafComp string
	for id, it := range db.Items {
		if !it.Final || len(it.From) == 0 {
			continue
		}
		for _, c := range it.From {
			if ci := db.Items[c]; ci != nil && !ci.Final && len(ci.From) >= 2 && ci.Gold >= 800 {
				if lf := db.Items[ci.From[0]]; lf != nil && lf.Gold > 0 {
					targetID, midComp, leafComp = id, c, ci.From[0]
					break
				}
			}
		}
		if targetID != "" {
			break
		}
	}
	if targetID != "" {
		pool := map[string]int{leafComp: 1, "1028": 5}
		owned := map[string]int{leafComp: 1, "1028": 5}
		needCost := db.Items[midComp].Gold - db.Items[leafComp].Gold
		buy, buyAt := buyNowFit(targetID, pool, float64(needCost+100), 6, owned, nil)
		if buy == "" || buyAt > needCost+100 {
			t.Errorf("6 格满但消耗 %s 合成 %s(used>=1) 不超格, 应提示可先买: got buy=%q at=%d", leafComp, midComp, buy, buyAt)
		}
	}
}
