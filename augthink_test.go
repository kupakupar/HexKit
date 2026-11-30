package main

import (
	"fmt"
	"strings"
	"testing"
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

func sortStrings(l []string) {
	for i := 1; i < len(l); i++ {
		for j := i; j > 0 && l[j] < l[j-1]; j-- {
			l[j], l[j-1] = l[j-1], l[j]
		}
	}
}
