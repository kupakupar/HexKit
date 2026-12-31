package main

import (
	"testing"
	"time"
)

func TestItemPlanExclusiveRules(t *testing.T) {
	setDB(recoLoadDB())
	if curDB() == nil {
		t.Skip("没有推荐库")
	}
	defer func() {
		session.setForTest(func(st *sessionState) {
			st.liveThreat = nil
			st.augPicked = nil
			st.ally, st.enemy = nil, nil
			st.liveBoost, st.liveReasons, st.liveDmg = nil, nil, false
		})
	}()

	setup := func(champ int, owned, enemy, picked []int, th *liveThreat) *itemPlan {
		session.setForTest(func(st *sessionState) {
			st.variant = map[int]string{}
			st.myChamp, st.gameMode, st.queueID = champ, "KIWI", 3270
			st.myItems, st.myItemsOK, st.myGold = owned, true, 0
			st.ally = []int{222, 99, 61, 89}
			st.enemy = enemy
			st.liveBoost, st.liveReasons, st.liveDmg = nil, nil, false
			st.liveThreat = th
			st.augPicked = nil
			for _, p := range picked {
				st.augPicked = append(st.augPicked, itoa(p))
			}
			st.liveOK, st.liveAt = true, time.Now()
		})
		return computeItemPlan()
	}

	// 1. 格雷福斯核心含 3036 多米尼克领主的致意, 对面强回复需要重伤 → 强插重伤不应选互斥的 3033 凡性的提醒
	p := setup(104, nil, []int{16, 267, 222, 99, 89}, nil, nil)
	hasGrievous, has3033 := false, false
	for _, r := range p.Rows {
		if r.ID == "3033" {
			has3033 = true
		}
		if it := curDB().Items[r.ID]; it != nil && hasTag(it.Tags, "grievous") {
			hasGrievous = true
		}
	}
	if has3033 || !hasGrievous {
		t.Errorf("核心含 3036 时反制重伤不应推互斥的 3033, 且应补上别的重伤装: has3033=%v hasGrievous=%v", has3033, hasGrievous)
	}

	// 2. 身上有 3155 海克斯饮魔刀 → 放行 3156 玛莫提乌斯之噬, 但过滤 6673/3053/2525/3003 等同组不可买装备
	p = setup(222, []int{3155}, nil, nil, nil)
	for _, r := range p.Rows {
		if r.State != "owned" && (r.ID == "6673" || r.ID == "3053" || r.ID == "2525" || r.ID == "3003") {
			t.Errorf("已有小件 3155 海克斯饮魔刀时不应再推荐同组其它成装 %s", itemName(r.ID))
		}
	}
	// 确认 3156 本身未被 3155 拦截
	if exclBlockedByOwned("3156", map[string]int{"3155": 1}, activeExclGroups(nil, map[string]int{"3155": 1})) {
		t.Error("3156 由 3155 合成, 不应被 3155 锁死")
	}

	// 3. 金克丝身上已有 6673 不朽盾弓 对阵超神 AP 刺客乐芙兰 → urgentDefense 不得推 3156 玛莫提乌斯之噬
	leblanc := &liveThreat{AP: 0.75, AD: 0.2, Name: "乐芙兰", Class: "assassin", Magic: true, Ratio: 2.6, Kills: 10, Deaths: 1, KDA: "10/1/3"}
	p = setup(222, []int{6673, 3006}, []int{7, 99, 103, 134, 89}, nil, leblanc)
	for _, r := range p.Rows {
		if r.State != "owned" && r.ID == "3156" {
			t.Errorf("已有 6673 不朽盾弓时不应把互斥的 3156 玛莫提乌斯之噬提到待买: %+v", r)
		}
	}

	// 4. 「终极九头蛇」(2141) 任务未完成前保留三把九头蛇; 合成 226668 后不再推九头蛇
	p = setup(240, []int{3074}, nil, []int{2141}, nil)
	todoCleaves := 0
	for _, r := range p.Rows {
		if r.State != "owned" && (r.ID == "3748" || r.ID == "6698") {
			todoCleaves++
		}
	}
	if todoCleaves < 2 {
		t.Errorf("未完成终极九头蛇任务时应保留多把九头蛇待买, 实际=%d", todoCleaves)
	}
	p = setup(240, []int{226668}, nil, []int{2141}, nil)
	for _, r := range p.Rows {
		if r.State != "owned" && (r.ID == "3074" || r.ID == "3748" || r.ID == "6698" || r.ID == "6631") {
			t.Errorf("合成 226668 终极九头蛇后不应再推同组顺劈装 %s", itemName(r.ID))
		}
	}

	// 5. 合成 228002 沃格勒特的巫师帽后不再推 3157 中娅和 3089 死亡之帽
	p = setup(99, []int{228002}, nil, []int{1156}, nil)
	for _, r := range p.Rows {
		if r.State != "owned" && (r.ID == "3157" || r.ID == "3089") {
			t.Errorf("已有沃格勒特的巫师帽时不应再推 %s", itemName(r.ID))
		}
	}

	// 6. 首件待买本身已是对口防装(pos=1 且 seq[0]=3157 中娅): 不应再多插第二件防装
	lux := champByID(99)
	midLeblanc := &liveThreat{AP: 0.75, AD: 0.2, Name: "乐芙兰", Class: "assassin", Magic: true, Ratio: 1.8, Kills: 8, Deaths: 2, KDA: "8/2/3"}
	if id, _, _ := urgentDefense(lux, []string{"6655", "3089", "3135"}, 0, midLeblanc, map[string]int{}, []string{"3157", "6655", "3089", "3102"}, map[string]float64{}, nil, false); id != "" {
		t.Errorf("第一件待买已是中娅(3157)时不应再提前第二件防装, 得到 %s", itemName(id))
	}

	// 7. 赠鞋状态(hasBoots=true, pos=1): 鞋 3006 不占 todo 槽位, 6673 算第一件待买 → 不再推荐同救主灵刃组的 3156
	jinx := champByID(222)
	if id, _, _ := urgentDefense(jinx, []string{"6672", "6673", "3031"}, 0, midLeblanc, map[string]int{}, []string{"3006", "6673", "3156", "3139", "3102"}, map[string]float64{}, nil, true); id == "3156" {
		t.Errorf("赠鞋时 6673 是第一件待买, 不应再把互斥的 3156 提到第二件")
	}

	// 8. 黑切联盟(7002) 豁免 3071 黑色切割者离开 lastwhisper 互斥组(但 3033 与 3036 仍保持互斥), 7011 放行 6657
	if !augAllowsMultiItem([]string{"7002"}, "3071") || !augAllowsMultiItem([]string{"7011"}, "6657") {
		t.Error("7002/7011 应允许对应同名装备多件")
	}
	got7002 := filterExclSeq([]string{"3071", "3036", "3033"}, map[string]int{"3071": 1}, []string{"7002"})
	has3036, has3033 := false, false
	for _, id := range got7002 {
		has3036 = has3036 || id == "3036"
		has3033 = has3033 || id == "3033"
	}
	if !has3036 || has3033 {
		t.Errorf("选 7002 黑切联盟且已有 3071 时应放行 3036 且仍拦截同组冲突的 3033: %v", got7002)
	}
}

// TestItemPlanNoExclusiveConflict 全英雄扫描: 无任务豁免时, 待买清单里同互斥组绝不出现两件以上装备
func TestItemPlanNoExclusiveConflict(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	defer func() {
		session.setForTest(func(st *sessionState) {
			st.liveThreat = nil
			st.augPicked = nil
			st.ally, st.enemy = nil, nil
			st.liveBoost, st.liveReasons, st.liveDmg = nil, nil, false
		})
	}()
	enemies := [][]int{
		{32, 54, 89, 16, 412},  // 多坦多回复
		{1, 99, 103, 134, 61},  // 全 AP
		{222, 22, 51, 21, 104}, // 全 AD
	}
	th := &liveThreat{AP: 0.7, AD: 0.25, Name: "乐芙兰", Class: "assassin", Magic: true, Ratio: 2.6, Kills: 10, Deaths: 1, KDA: "10/1/3"}
	groups := activeExclGroups(nil, nil)
	for _, c := range db.Champions {
		for k, en := range enemies {
			session.setForTest(func(st *sessionState) {
				st.variant = map[int]string{}
				st.myChamp, st.gameMode, st.queueID = c.ID, "KIWI", 3270
				st.myItems, st.myItemsOK, st.myGold = nil, true, 0
				st.ally, st.enemy = []int{222, 99, 61, 89}, en
				st.augPicked = nil
				st.liveBoost, st.liveReasons, st.liveDmg = nil, nil, false
				st.liveThreat = nil
				if k == 1 {
					st.liveThreat = th
				}
				st.liveOK, st.liveAt = true, time.Now()
			})
			p := computeItemPlan()
			if p == nil {
				continue
			}
			seenGrp := map[string]string{}
			for _, r := range p.Rows {
				for _, g := range groups {
					if g.finals[r.ID] {
						if prev, ok := seenGrp[g.name]; ok && prev != r.ID {
							t.Errorf("英雄 %s 场景 %d 同时推荐了互斥组 %s 的 %s(%s) 和 %s(%s)",
								c.Title, k, g.name, itemName(prev), prev, itemName(r.ID), r.ID)
						}
						seenGrp[g.name] = r.ID
					}
				}
			}
		}
	}
}
