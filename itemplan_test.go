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
