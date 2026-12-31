package main

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

func augIDByName(t *testing.T, name string) string {
	for id, a := range curDB().Augments {
		if a.Name == name {
			return id
		}
	}
	t.Fatalf("没有海克斯 %s", name)
	return ""
}

// 用几组设定局面检查推理: 打印过程供人工核对, 并卡住不变量
func TestAugThink(t *testing.T) {
	setDB(recoLoadDB())
	if len(kb.Augments) == 0 || len(kb.Champions) == 0 {
		t.Skip("没有知识库")
	}
	session.setForTest(func(s *sessionState) { s.variant = map[int]string{} })
	type scene struct {
		name         string
		me           int
		ally, enemy  []int
		offer        []string
		picked       []string
		wantNotBest  string // 这张不应被推荐(吃不到收益)
		wantExcluded string // 这张应被排除
	}
	for _, sc := range []scene{
		{name: "截图那组: 萨勒芬妮, 对面两坦一奶", me: 147, ally: []int{222, 24, 89, 99}, enemy: []int{32, 54, 16, 11, 1},
			offer: []string{"升级：中娅", "双生火焰", "加固护盾"}},
		{name: "安妮拿到靠普攻的卡", me: 1, ally: []int{222, 24, 89, 99}, enemy: []int{32, 54, 16, 11, 147},
			offer: []string{"灵巧", "尤里卡", "回归基本功"}, wantNotBest: "灵巧"},
		{name: "对面阵容未知", me: 222, offer: []string{"双生火焰", "尤里卡", "泰坦的坚决"}},
	} {
		session.setForTest(func(s *sessionState) {
			s.myChamp, s.gameMode, s.augPicked = sc.me, "KIWI", nil
			s.ally, s.enemy = sc.ally, sc.enemy
		})
		var cs []augChoice
		for _, n := range sc.offer {
			cs = append(cs, augChoiceOf(augIDByName(t, n), sc.me))
		}
		markBest(cs)
		ctx := augContextNow(sc.me)
		th := augThink(cs, ctx, ctx.ally, ctx.enemy)
		t.Logf("== %s (覆盖 %v, 推荐 %s, 得分 %v, 排除 %v)", sc.name, th.Covered, cs[th.Best].Name, th.Score, th.Excluded)
		for _, st := range th.Steps {
			var m []string
			for _, x := range st.Marks {
				s, _ := markText(x)
				m = append(m, s)
			}
			t.Logf("   %-6s %v  %s", st.Label, m, st.Why)
		}
		if th.Conflict != "" {
			t.Logf("   分歧: %s", th.Conflict)
		}
		for i, c := range cs {
			if th.Excluded[i] && i == th.Best && !allExcludedButBest(th, -1) {
				t.Errorf("%s: 推荐了被排除的 %s", sc.name, c.Name)
			}
		}
		if sc.wantNotBest != "" && cs[th.Best].Name == sc.wantNotBest {
			t.Errorf("%s: 不该推荐 %s", sc.name, sc.wantNotBest)
		}
		if len(sc.enemy) == 0 && !strings.Contains(th.Steps[3].Why, "未知") {
			t.Errorf("%s: 对面阵容未知时第 4 步应说明", sc.name)
		}
	}
}

// 全量扫描: 推理和数据的一致率、数据推翻推理的比例、被排除的比例(看机制推理是否过度偏离数据)
func TestAugThinkSweep(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if len(kb.Augments) == 0 || db == nil {
		t.Skip("没有知识库")
	}
	session.setForTest(func(s *sessionState) { s.variant = map[int]string{} })
	comps := [][]int{{32, 54, 89, 16, 412}, {1, 99, 103, 134, 61}, {222, 22, 51, 21, 81}} // 坦克多 / 法师多 / 射手多
	total, agree, override, conflict, excl := 0, 0, 0, 0, 0
	for _, c := range db.Champions {
		session.setForTest(func(s *sessionState) {
			s.myChamp, s.gameMode, s.augPicked = c.ID, "KIWI", nil
		})
		for k, rar := range []string{"prismatic", "gold", "silver"} {
			var ids []string
			for id := range c.AWR {
				if a := db.Augments[id]; a != nil && a.Rarity == rar {
					ids = append(ids, id)
				}
			}
			sortStrings(ids)
			for i := 0; i+3 <= len(ids) && i < 30; i += 3 {
				var cs []augChoice
				for _, id := range ids[i : i+3] {
					cs = append(cs, augChoiceOf(id, c.ID))
				}
				markBest(cs)
				ctx := augContextNow(c.ID)
				th := augThink(cs, ctx, nil, comps[k%3])
				if !th.Covered {
					continue
				}
				total++
				if cs[th.Best].Best {
					agree++
				}
				if th.SwitchOf >= 0 {
					override++
				}
				if th.Conflict != "" {
					conflict++
				}
				for _, e := range th.Excluded {
					if e {
						excl++
					}
				}
				if th.Excluded[th.Best] && !allExcludedButBest(th, -1) {
					n := 0
					for _, e := range th.Excluded {
						if !e {
							n++
						}
					}
					// 统一估值(10-20)起「吃不到收益」只扣 2 个点: 数据领先更多时仍推荐它, 但横幅必须说明(Conflict)
					if n > 0 && th.Conflict == "" {
						var d []string
						for j, x := range cs {
							d = append(d, fmt.Sprintf("%s est=%.4f V=%.4f 排除=%v(%s)", x.Name, x.Est, th.V[j], th.Excluded[j], th.Steps[0].Whys[j]))
						}
						t.Errorf("%s: 推荐了被排除的卡 %s 却没说明: %s", c.Title, cs[th.Best].Name, strings.Join(d, " | "))
					}
				}
			}
		}
	}
	t.Logf("三选一 %d 组: 推荐 = 胜率最高 %.0f%%, 胜率差不到 1 个点按本局情况改推 %.1f%%, 提示「机制上另一张更顺」 %.1f%%, 被排除的卡 %d 张(%.1f%%)",
		total, 100*float64(agree)/float64(total), 100*float64(override)/float64(total), 100*float64(conflict)/float64(total), excl, 100*float64(excl)/float64(3*total))
}

// P0-3/P0-4/P1-5/P1-7: argmax(V) 不变量、1154 奖励装零误罚、Step 3 不重复计算、AdjParts、LiveThreatSnap、贴纸双修/轮次微调
func TestAugThinkValuationUpgrades(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if db == nil || len(kb.Augments) == 0 {
		t.Skip("没有推荐库或知识库")
	}
	defer session.setForTest(func(s *sessionState) {
		s.liveThreat, s.liveOK = nil, false
	})

	// 1. 1154 海牛阿福的勇士(奖励金铲铲 994403 不可买): Step 3 必须为 0 分, 不得误扣 -0.5pp
	if db.Augments["1154"] != nil {
		ctx := augCtx{champ: champByID(222), owned: map[string]bool{}, plan: map[string]bool{"6672": true}}
		cs := []augChoice{augChoiceOf("1154", 222), augChoiceOf("1048", 222), augChoiceOf("1328", 222)}
		r := augThink(cs, ctx, nil, nil)
		if r.AdjParts[0].Item != 0 {
			t.Errorf("1154 奖励金铲铲不应在 Step 3 被扣分: item=%.4f why=%q", r.AdjParts[0].Item, r.Steps[2].Whys[0])
		}
	}

	// 2. Step 3 不重复计算: 已有中娅(+0.5pp) > 换路线计划里有中娅(+0.3pp) > 默认核心未买(0pp) > 出装里没有(-0.5pp)
	ekko := champByID(245) // 艾克默认核心不含中娅时可测 plan, 若默认核心含中娅也能验证 owned vs defCore
	if ekko != nil && db.Augments["1318"] != nil {
		defC := defaultCoreSet(ekko)
		cOwned := augThink([]augChoice{augChoiceOf("1318", 245), augChoiceOf("1030", 245)},
			augCtx{champ: ekko, owned: map[string]bool{"3157": true}, plan: map[string]bool{}}, nil, nil)
		if cOwned.AdjParts[0].Item != 0.005 {
			t.Errorf("已持有中娅应加 +0.5pp, 实际 %.4f", cOwned.AdjParts[0].Item)
		}
		cMissing := augThink([]augChoice{augChoiceOf("1318", 245), augChoiceOf("1030", 245)},
			augCtx{champ: ekko, owned: map[string]bool{}, plan: map[string]bool{}}, nil, nil)
		if cMissing.AdjParts[0].Item != -0.005 {
			t.Errorf("出装里没有中娅应扣 -0.5pp, 实际 %.4f", cMissing.AdjParts[0].Item)
		}
		cPlan := augThink([]augChoice{augChoiceOf("1318", 245), augChoiceOf("1030", 245)},
			augCtx{champ: ekko, owned: map[string]bool{}, plan: map[string]bool{"3157": true}}, nil, nil)
		wantPlan := 0.003
		if defC["3157"] {
			wantPlan = 0
		}
		if cPlan.AdjParts[0].Item != wantPlan {
			t.Errorf("未买但在计划里应为 %.4f (inDefCore=%v), 实际 %.4f", wantPlan, defC["3157"], cPlan.AdjParts[0].Item)
		}
	}

	// 3. 统一估值严格满足 Best == argmax(V), 即使带心之钢贴纸 + 组合跨越 3pp 原始 Est 差
	champ := champByID(1)
	c0 := augChoiceOf("1030", 1)
	c1 := augChoiceOf("1211", 1)
	c2 := augChoiceOf("1048", 1)
	c0.Est, c0.N, c0.Mean = 0.550, 1000, 0.50
	c1.Est, c1.N, c1.Mean, c1.Sticker = 0.519, 1000, 0.50, "ezreal" // 原始差 3.1pp, 叠贴纸 + 组合后 V 更高
	c2.Est, c2.N, c2.Mean = 0.490, 1000, 0.50
	r := augThink([]augChoice{c0, c1, c2}, augCtx{champ: champ, picked: []string{"1030", "1388"}, owned: map[string]bool{}, plan: map[string]bool{}}, nil, nil)
	argMax := 0
	for i := range r.V {
		if r.V[i] > r.V[argMax] {
			argMax = i
		}
	}
	if r.Best != argMax {
		t.Errorf("必须严格满足 Best == argmax(V): Best=%d argMax=%d V=%v", r.Best, argMax, r.V)
	}
	if r.AdjParts[1].Sticker <= 0 {
		t.Errorf("AdjParts 应暴露贴纸修正: %+v", r.AdjParts[1])
	}

	// 4. augThink 接入新鲜 LiveThreatSnap 覆盖敌方静态伤害构成(5 个物理英雄实际全出法强 → 触发 ap_heavy 克制)
	session.setForTest(func(s *sessionState) {
		s.liveOK, s.liveAt = true, time.Now()
		s.liveThreat = &liveThreat{AP: 0.78, AD: 0.20}
	})
	var apCounterID string
	for id, ka := range kb.Augments {
		if db.Augments[id] != nil && hasTag(ka.GoodVs, "ap_heavy") {
			apCounterID = id
			break
		}
	}
	if apCounterID != "" {
		adEnemies := []int{222, 22, 51, 21, 104}
		rLive := augThink([]augChoice{augChoiceOf(apCounterID, 240), augChoiceOf("1048", 240)},
			augCtx{champ: champByID(240), owned: map[string]bool{}, plan: map[string]bool{}}, nil, adEnemies)
		if rLive.Steps[3].Marks[0] != 1 {
			t.Errorf("接入新鲜 LiveThreatSnap(AP=78%%) 后 %s 应对纯 AD 面板阵容命中 ap_heavy 克制: mark=%d why=%q",
				apCounterID, rLive.Steps[3].Marks[0], rLive.Steps[3].Whys[0])
		}
	}
	session.setForTest(func(s *sessionState) {
		s.liveOK, s.liveThreat = false, nil
	})
	// 5. 心之钢贴纸: 伊泽瑞尔双修(卡莎 145) > 单系(金克丝 222); 第 1 屏 > 第 4 屏
	ez := stickerOf("ezreal")
	if stickerValueRound(ez, champByID(145), 1) <= stickerValueRound(ez, champByID(222), 1) {
		t.Errorf("伊泽瑞尔贴纸对双修英雄应高于单系英雄")
	}
	if stickerValueRound(ez, champByID(145), 1) <= stickerValueRound(ez, champByID(145), 4) {
		t.Errorf("成长型贴纸第 1 屏应高于第 4 屏")
	}

	// 6. poolAdjFunc 与 augThink 口径一致: 含 N>0 检查、组合与装备前提
	pFn := poolAdjFunc(augCtx{champ: ekko, owned: map[string]bool{"3157": true}, plan: map[string]bool{}})
	if pFn == nil {
		t.Fatal("poolAdjFunc 返回 nil")
	}
	if v := pFn("1318"); v < 0.0049 {
		t.Errorf("poolAdjFunc 已有中娅时 1318 应含 +0.5pp 装备修正, 实际 %.4f", v)
	}
}

func sortStrings(l []string) {
	for i := 1; i < len(l); i++ {
		for j := i; j > 0 && l[j] < l[j-1]; j-- {
			l[j], l[j-1] = l[j-1], l[j]
		}
	}
}
