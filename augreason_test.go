package main

import (
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// 用内嵌库 + 实战截图里的那组三选一(萨勒芬妮: 升级：中娅 / 双生火焰 / 加固护盾)核对:
// 推荐按估计胜率选, 理由第一行就是这个估计胜率, 和(推测)已选的三件套会被提到
func TestAugReason(t *testing.T) {
	setDB(recoLoadDB())
	if curDB() == nil || curDB().byID[147] == nil || curDB().byID[147].AMean == 0 {
		t.Skip("推荐库里没有萨勒芬妮的海克斯胜率")
	}
	session.setForTest(func(s *sessionState) { s.variant = map[int]string{} })
	run := func(name string, ids []string, picked []string) []augChoice {
		session.setForTest(func(s *sessionState) {
			s.myChamp, s.gameMode, s.augPicked = 147, "KIWI", picked
		})
		var cs []augChoice
		for _, id := range ids {
			cs = append(cs, augChoiceOf(id, 147))
		}
		markBest(cs)
		ctx := augContextNow(147)
		t.Logf("== %s", name)
		for i, c := range cs {
			t.Logf("  %s T%d 胜率 %.1f%% %d局 先验 %.1f%% 估计 %.1f%% best=%v", c.Name, c.Tier, c.WR*100, c.N, c.Prior*100, c.Est*100, c.Best)
			if c.Best {
				var others []augChoice
				for j, o := range cs {
					if j != i {
						others = append(others, o)
					}
				}
				for _, ln := range augReason(c, others, 0, ctx) {
					t.Logf("    [%d] %s", ln.kind, ln.text)
				}
			}
		}
		return cs
	}

	cs := run("实战截图", []string{"1318", "1415", "2144"}, nil)
	best := -1
	for i, c := range cs {
		if c.Best {
			best = i
		}
		for _, o := range cs {
			if c.Best && o.Est > c.Est {
				t.Errorf("推荐了 %s(估计 %.3f), 但 %s 估计更高(%.3f)", c.Name, c.Est, o.Name, o.Est)
			}
		}
	}
	if best < 0 {
		t.Fatal("没有推荐卡")
	}
	var others []augChoice
	for j, o := range cs {
		if j != best {
			others = append(others, o)
		}
	}
	text := ""
	for _, ln := range augReason(cs[best], others, 0, augContextNow(147)) {
		text += ln.text + "\n"
	}
	// 横幅只留短句: 第一行结论, 第二行和胜率第二高的那张比(数字在卡片顶上, 横幅不重复)
	if ls := strings.Split(strings.TrimSpace(text), "\n"); len(ls) < 2 || ls[0] != "本英雄胜率最高" || !strings.HasPrefix(ls[1], "胜率") || len(ls) > 4 {
		t.Errorf("理由应是「结论 → 和第二名比」的短句(最多 4 行):\n%s", text)
	}

	// 已选尤里卡, 三选一里有和它组成历史三件套的贪欲束缚: 理由要提到这组组合
	cs = run("已选尤里卡", []string{"2077", "1373", "1004"}, []string{"1030"})
	text = ""
	for i, c := range cs {
		if c.Best {
			var others []augChoice
			for j, o := range cs {
				if j != i {
					others = append(others, o)
				}
			}
			for _, ln := range augReason(c, others, 0, augContextNow(147)) {
				text += ln.text + "\n"
			}
		}
	}
	if !strings.Contains(text, "三件套") {
		t.Errorf("已选尤里卡时, 理由里应该提到含它的历史三件套:\n%s", text)
	}
}

// 全英雄扫一遍(同稀有度相邻三张为一组): 推荐卡的估计胜率最高; 「比X高 d%」里 d>0; 不 panic
func TestAugReasonAll(t *testing.T) {
	setDB(recoLoadDB())
	if curDB() == nil {
		t.Skip("没有推荐库")
	}
	session.setForTest(func(s *sessionState) { s.variant = map[int]string{} })
	db := curDB()
	highRE := regexp.MustCompile(`高 (-?[0-9.]+)%`)
	n := 0
	for _, c := range db.Champions {
		session.setForTest(func(s *sessionState) {
			s.myChamp, s.gameMode = c.ID, "KIWI"
		})
		ctx := augContextNow(c.ID)
		for _, rar := range []string{"prismatic", "gold", "silver"} {
			var ids []string
			for id := range c.AWR {
				if a := db.Augments[id]; a != nil && a.Rarity == rar {
					ids = append(ids, id)
				}
			}
			for id, tr := range c.Aug {
				if _, ok := c.AWR[id]; !ok && tr > 0 && db.Augments[id] != nil && db.Augments[id].Rarity == rar {
					ids = append(ids, id) // 没样本只有档位的
				}
			}
			sort.Strings(ids)
			for i := 0; i+3 <= len(ids); i += 2 {
				var cs []augChoice
				for _, id := range ids[i : i+3] {
					cs = append(cs, augChoiceOf(id, c.ID))
				}
				markBest(cs)
				for bi, b := range cs {
					if !b.Best {
						continue
					}
					var others []augChoice
					for j, o := range cs {
						if j != bi {
							others = append(others, o)
							if o.Est > b.Est {
								t.Errorf("%s: 推荐 %s(%.4f) 但 %s 更高(%.4f)", c.Title, b.Name, b.Est, o.Name, o.Est)
							}
						}
					}
					for _, ln := range augReason(b, others, 0, ctx) {
						if m := highRE.FindStringSubmatch(ln.text); m != nil {
							if v, _ := strconv.ParseFloat(m[1], 64); v <= 0 {
								t.Errorf("%s: 理由写「高 %s%%」: %s", c.Title, m[1], ln.text)
							}
						}
					}
					n++
				}
			}
		}
	}
	t.Logf("检查了 %d 组三选一", n)
}

// 库内自洽: 英雄档位 = 国服海克斯英雄胜率按库里记录的切点推出; 估计模型参数齐全; 面板排序第一 = 三选一推荐
func TestDBConsistency(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	if len(db.ChampTierCut) != 4 || len(db.AugTierOff) == 0 {
		t.Fatalf("估计模型/切点参数缺失: cut=%v off=%v", db.ChampTierCut, db.AugTierOff)
	}
	for _, c := range db.Champions {
		if c.TierSrc == "cnwr" {
			want := 5
			for i, cut := range db.ChampTierCut {
				if c.CNWR >= cut {
					want = i + 1
					break
				}
			}
			if c.Tier != want {
				t.Errorf("%s 档位 T%d 和国服胜率 %.3f 推出的 T%d 不一致", c.Title, c.Tier, c.CNWR, want)
			}
		}
		// 同稀有度里估计胜率最高的三张, 三选一推荐的应该是其中最高那张
		for _, rar := range []string{"prismatic", "gold", "silver"} {
			type e struct {
				id  string
				est float64
			}
			var l []e
			for id := range c.AEst {
				if a := db.Augments[id]; a != nil && a.Rarity == rar {
					_, est, _ := augEstimate(c, db, id)
					l = append(l, e{id, est})
				}
			}
			sort.Slice(l, func(i, j int) bool { return l[i].est > l[j].est })
			if len(l) < 3 || l[0].est == l[1].est {
				continue
			}
			cs := []augChoice{augChoiceOf(l[2].id, c.ID), augChoiceOf(l[0].id, c.ID), augChoiceOf(l[1].id, c.ID)}
			markBest(cs)
			if !cs[1].Best {
				t.Errorf("%s %s: 面板第一 %s 在三选一里没被推荐", c.Title, rar, db.Augments[l[0].id].Name)
			}
		}
	}
}
