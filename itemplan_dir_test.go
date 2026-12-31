package main

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// 出装跟着身上的装备走: 买了某一套里的装备, 后面推同一套; 什么都没买时和以前一样
func TestItemPlanFollowsBuild(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	session.setForTest(func(st *sessionState) {
		st.variant = map[int]string{}
	})
	id := func(name string) int {
		for k, it := range db.Items {
			if it.Name == name && it.Final && it.Canon == "" && len(k) == 4 {
				n, _ := strconv.Atoi(k)
				return n
			}
		}
		t.Fatalf("没有装备 %s", name)
		return 0
	}
	plan := func(champ int, items []int) *itemPlan {
		session.setForTest(func(st *sessionState) {
			st.myChamp, st.gameMode, st.queueID, st.augPicked = champ, "KIWI", 0, nil
			st.ally, st.enemy, st.liveBoost, st.liveReasons = nil, nil, nil, nil
			st.myItems, st.myItemsOK, st.myGold = items, true, 0
			st.liveOK, st.liveAt = true, time.Now()
		})
		return computeItemPlan()
	}
	todo := func(p *itemPlan, n int) []string {
		var out []string
		for _, r := range p.Rows {
			if r.State != "owned" && len(out) < n {
				out = append(out, itemName(r.ID))
			}
		}
		return out
	}
	show := func(name string, p *itemPlan) {
		t.Logf("%s: 来源 %s, 说明 %q %v, 下一件理由 %q, 待买 %v", name, p.Src, p.Dir, p.Adjust, p.Rows[len(p.Rows)-len(todo(p, 9))].Why, todo(p, 5))
	}
	// 克烈(240)
	base := plan(240, nil)
	show("克烈 什么都没买", base)
	if base.Dir != "" {
		t.Errorf("没买东西不该改方向: %v", base.Dir)
	}
	// 先出了心之钢: 后面应是同一套里的九头蛇/霸王血铠, 不是挺进破坏者/焚天
	p := plan(240, []int{id("心之钢"), 3047})
	show("克烈 心之钢+鞋", p)
	if next := todo(p, 2); !(contains(next, "巨型九头蛇") || contains(next, "霸王血铠")) {
		t.Errorf("心之钢之后应接同一套: %v", next)
	}
	// 先出了非心之钢战士核心装(如挺进破坏者): 应切到 挺进破坏者/焚天/死舞 战士套, 不该推心之钢
	p = plan(240, []int{id("挺进破坏者")})
	show("克烈 挺进破坏者", p)
	if next := todo(p, 2); contains(next, "心之钢") {
		t.Errorf("挺进破坏者之后不该先推心之钢: %v", next)
	}
	// 卡莎(145): 纳什之牙在数据里属于攻速特效那套(海妖杀手+鬼索+纳什), 跟数据走
	p = plan(145, []int{id("纳什之牙")})
	show("卡莎 纳什之牙", p)
	// 卡莎 纯法强方向: 买了卢登, 后面应以法强装为主
	p = plan(145, []int{id("卢登的回声")})
	show("卡莎 卢登的回声", p)
	ap := 0
	for _, n := range todo(p, 4) {
		for _, it := range db.Items {
			if it.Name == n {
				for _, tg := range it.Tags {
					if tg == "ap" {
						ap++
						break
					}
				}
				break
			}
		}
	}
	if ap < 2 {
		t.Errorf("卡莎出了卢登, 后面应以法强装为主: %v", todo(p, 4))
	}
	p = plan(145, []int{id("无尽之刃")})
	show("卡莎 无尽之刃", p)
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if strings.Contains(x, s) {
			return true
		}
	}
	return false
}

// 全英雄扫一遍: 身上随便一两件情境装/小件时, 出装计划不重复、不推已有的、不崩
func TestItemPlanFollowsBuildSweep(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	session.setForTest(func(st *sessionState) {
		st.variant = map[int]string{}
	})
	changed, total := 0, 0
	for _, c := range db.Champions {
		for _, v := range c.Variants {
			for k, r := range v.Situ {
				if k%3 != 0 || len(r.IDs) == 0 {
					continue
				}
				n, err := strconv.Atoi(r.IDs[0])
				if err != nil {
					continue
				}
				session.setForTest(func(st *sessionState) {
					st.myChamp, st.gameMode, st.queueID, st.augPicked = c.ID, "KIWI", 0, nil
					st.ally, st.enemy, st.liveBoost, st.liveReasons = nil, nil, nil, nil
					st.myItems, st.myItemsOK, st.myGold = []int{n, 1036}, true, 1000
					st.liveOK, st.liveAt = true, time.Now()
				})
				p := computeItemPlan()
				if p == nil {
					continue
				}
				total++
				if p.Dir != "" {
					changed++
				}
				seen := map[string]bool{}
				for _, row := range p.Rows {
					if row.State == "owned" {
						continue
					}
					if seen[row.ID] {
						t.Fatalf("%s 有 %s: 待买重复 %s", c.Name, itemName(r.IDs[0]), itemName(row.ID))
					}
					seen[row.ID] = true
					if row.ID == r.IDs[0] {
						t.Fatalf("%s: 推了已有的 %s", c.Name, itemName(row.ID))
					}
				}
			}
		}
	}
	t.Logf("%d 个情形, %d 个按已有装备换了核心", total, changed)
}

// Codex 审出的几种情形
func TestItemPlanFollowsBuildEdges(t *testing.T) {
	setDB(recoLoadDB())
	if curDB() == nil {
		t.Skip("没有推荐库")
	}
	plan := func(champ int, items []int, picked []string, vid string) *itemPlan {
		session.setForTest(func(st *sessionState) {
			st.variant = map[int]string{}
			if vid != "" {
				st.variant[variantKey(champ, true)] = vid
			}
			st.myChamp, st.gameMode, st.queueID, st.augPicked = champ, "KIWI", 0, picked
			st.ally, st.enemy, st.liveBoost, st.liveReasons = nil, nil, nil, nil
			st.myItems, st.myItemsOK, st.myGold = items, true, 0
			st.liveOK, st.liveAt = true, time.Now()
		})
		return computeItemPlan()
	}
	names := func(p *itemPlan) []string {
		var out []string
		for _, r := range p.Rows {
			if r.State != "owned" {
				out = append(out, itemName(r.ID))
			}
		}
		return out
	}
	// 卡牌大师有卢登又选了魔法转物理: 走物理流派, 破败不能因为卢登被降权挤掉
	p := plan(4, []int{6655}, []string{"1206"}, "")
	t.Logf("崔斯特 卢登+魔法转物理: %s %q %v %v", p.Src, p.Dir, p.Adjust, names(p))
	if p.Dir != "" {
		t.Errorf("转换海克斯定了方向时不该再按已有装备改推: %q", p.Dir)
	}
	// 赏金 黯炎火炬(法强) + 一把长剑: 一把长剑不能把方向拉回物理
	p = plan(21, []int{2503, 1036}, nil, "")
	t.Logf("赏金 黯炎火炬+长剑: %q %v", p.Dir, names(p))
	if contains(names(p)[:2], "收集者") || contains(names(p)[:2], "公理圆弧") {
		t.Errorf("有黯炎火炬, 一把长剑不该把核心换回物理: %v", names(p))
	}
	// 熔岩巨兽 手选法强流派后补了一件荆棘之甲: 不换成坦克
	p = plan(54, []int{3075}, nil, "ap")
	t.Logf("石头人 手选法强+荆棘之甲: %s %q %v", p.Src, p.Dir, names(p))
	if contains(names(p)[:2], "心之钢") {
		t.Errorf("手选了法强流派, 一件荆棘之甲不该换成坦克: %v", names(p))
	}
	// 卡牌大师 破败+狂战士胫甲: 说明里不能再叫你买鞋
	p = plan(4, []int{3153, 3006}, nil, "")
	t.Logf("崔斯特 破败+狂战士: %q %v", p.Dir, names(p))
	if strings.Contains(p.Dir, "胫甲") || strings.Contains(p.Dir, "之靴") {
		t.Errorf("已有鞋, 说明里不该提鞋: %q", p.Dir)
	}
	// P1-6: 非坦克默认核心英雄首件直出心之钢(3084) 应跨流派切到坦克核心(坦克锚点装)
	// 从库里动态找一个心之钢只在非默认流派 top3 核心里的英雄(如 德莱厄斯/菲兹/黛安娜)
	for _, c := range curDB().Champions {
		mv := c.pickVariant("", true)
		if mv == nil {
			continue
		}
		inDef := false
		for k, r := range mv.Core {
			if k < 3 && contains(r.IDs, "3084") {
				inDef = true
			}
		}
		inAlt := false
		for _, v := range c.variantsFor(true) {
			if v == mv {
				continue
			}
			for k, r := range v.Core {
				if k < 3 && contains(r.IDs, "3084") {
					inAlt = true
				}
			}
		}
		if !inDef && inAlt {
			p = plan(c.ID, []int{3084}, nil, "")
			if p.Dir == "" {
				t.Errorf("%s 首件心之钢(3084)应跨流派切到坦克核心, 实际 Dir 为空 (src=%s)", c.Title, p.Src)
			}
			break
		}
	}
	session.setForTest(func(st *sessionState) {
		st.variant, st.augPicked = map[int]string{}, nil
	})
}

// 钱不够下一件时, 提示现在能先买的配件(价值最大的、付得起的)
func TestItemPlanBuyNow(t *testing.T) {
	setDB(recoLoadDB())
	if curDB() == nil {
		t.Skip("没有推荐库")
	}
	session.setForTest(func(st *sessionState) {
		st.variant = map[int]string{}
		st.myChamp, st.gameMode, st.queueID, st.augPicked = 240, "KIWI", 0, nil
		st.ally, st.enemy, st.liveBoost, st.liveReasons = nil, nil, nil, nil
		st.myItems, st.myItemsOK, st.myGold = []int{3047}, true, 1400
		st.liveOK, st.liveAt = true, time.Now()
	})
	p := computeItemPlan()
	for _, r := range p.Rows {
		if r.State == "next" {
			t.Logf("下一件 %s 还差 %d, 可先买 %s(%d)", itemName(r.ID), r.Short, itemName(r.Buy), r.BuyAt)
			if r.Short > 0 && (r.Buy == "" || r.BuyAt > 1400 || r.BuyAt <= 0) {
				t.Errorf("钱不够时应给出能买得起的配件: %+v", r)
			}
		}
	}
}
