package main

import (
	"strings"
	"testing"
	"time"
)

// TestItemPlanAug 已选海克斯对出装的影响: 点名装备提前、送鞋不买鞋、转换类按流派处理, 每条调整都写出来
func TestItemPlanAug(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	session.setForTest(func(st *sessionState) {
		st.variant = map[int]string{}
	})
	plan := func(champ int, picked ...string) *itemPlan {
		session.setForTest(func(st *sessionState) {
			st.myChamp, st.gameMode, st.queueID = champ, "KIWI", 0
			st.myItems, st.myItemsOK, st.myGold = nil, true, 3000
			st.liveOK, st.liveAt = true, time.Now()
			st.augPicked = picked
		})
		p := computeItemPlan()
		if p == nil {
			t.Fatalf("英雄 %d 没有出装计划", champ)
		}
		var names []string
		for _, r := range p.Rows {
			names = append(names, db.Items[r.ID].Name)
		}
		t.Logf("英雄 %d 已选 %v: 来源 %s, 调整 %q\n  %s", champ, picked, p.Src, p.Adjust, strings.Join(names, " / "))
		return p
	}
	defer func() {
		session.setForTest(func(st *sessionState) {
			st.augPicked = nil
		})
	}()
	base := plan(245)
	// 艾克 + 升级：中娅 → 中娅沙漏排第一, 理由写海克斯
	p := plan(245, "1318")
	if first := p.Rows[0]; db.Items[first.ID].Name != "中娅沙漏" || !strings.Contains(first.Why, "升级：中娅") {
		t.Errorf("升级：中娅 后第一件应是中娅沙漏, 实际 %s(%q)", db.Items[first.ID].Name, first.Why)
	}
	if len(p.Adjust) == 0 || len(base.Adjust) != 0 {
		t.Errorf("调整说明不对: %q / %q", p.Adjust, base.Adjust)
	}
	// 王中王，靴中靴 → 不推荐买鞋(4.0 起这张卡停用了, 库里没有时跳过)
	if db.Augments[augBootsGift] != nil {
		p = plan(245, augBootsGift)
		for _, r := range p.Rows {
			if db.Items[r.ID].Boots {
				t.Errorf("送了鞋还推荐买 %s", db.Items[r.ID].Name)
			}
		}
		if len(p.Adjust) != 1 {
			t.Errorf("送鞋只该有一条说明: %q", p.Adjust)
		}
	}
	// 艾克(法强) + 物理转魔法 → 出装不变
	if p := plan(245, "1205"); !strings.Contains(strings.Join(p.Adjust, ""), "本来就出法强") || p.Src != base.Src {
		t.Errorf("法强英雄拿物理转魔法不该改出装: %q %s", p.Adjust, p.Src)
	}
	// 亚恒(没有法强流派) + 物理转魔法 → 出装不改, 但要说明
	if p := plan(777, "1205"); !strings.Contains(strings.Join(p.Adjust, ""), "没有法强出装数据") {
		t.Errorf("亚恒拿物理转魔法应提示没有法强出装: %q", p.Adjust)
	}
	// 默认物理流派且有法强流派的英雄(如伊泽瑞尔/萨科/卡特等): 没手动选过 + 物理转魔法 → 换法强流派; 手动选过则不覆盖只提示
	var adWithAP int
	for _, c := range db.Champions {
		mv := c.pickVariant("", true)
		if mv == nil || mv.Mode != "mayhem" || variantDmgType(c, mv) != "ad" {
			continue
		}
		for _, vv := range c.variantsFor(true) {
			if variantDmgType(c, vv) == "ap" {
				adWithAP = c.ID
				break
			}
		}
		if adWithAP != 0 {
			break
		}
	}
	if adWithAP == 0 {
		t.Fatalf("推荐库里找不到默认物理且带法强流派的双修英雄")
	}
	if p := plan(adWithAP, "1205"); !strings.Contains(p.Src, "极地大乱斗统计 · 法术") || !strings.Contains(strings.Join(p.Adjust, ""), "改用") {
		t.Errorf("物理流派英雄(%d)拿物理转魔法应换法强流派: %s %q", adWithAP, p.Src, p.Adjust)
	}
	// 手动选过流派: 不覆盖, 只提示
	session.setForTest(func(st *sessionState) {
		st.variant[variantKey(adWithAP, true)] = "mayhem"
	})
	if p := plan(adWithAP, "1205"); !strings.HasPrefix(p.Src, "海克斯实战统计") || !strings.Contains(strings.Join(p.Adjust, ""), "可在面板换") {
		t.Errorf("手动选过流派(%d)不该被覆盖: %s %q", adWithAP, p.Src, p.Adjust)
	}
	session.setForTest(func(st *sessionState) {
		st.variant = map[int]string{}
	})
	// 任选其一已满足(身上有日炎圣盾) → 不再提璀璨回响; 任务已完成(身上有虚空献祭) → 不再提前置
	withItems := func(champ int, items []int, picked ...string) *itemPlan {
		session.setForTest(func(st *sessionState) {
			st.myChamp, st.gameMode = champ, "KIWI"
			st.myItems, st.myItemsOK, st.myGold = items, true, 3000
			st.liveOK, st.liveAt = true, time.Now()
			st.augPicked = picked
		})
		return computeItemPlan()
	}
	if p := withItems(245, []int{3068}, "1319"); len(p.Adjust) != 0 {
		t.Errorf("已有日炎圣盾, 升级：献祭 已满足, 不该再调整: %q", p.Adjust)
	}
	if p := withItems(245, []int{223069}, "1361"); len(p.Adjust) != 0 {
		t.Errorf("已有虚空献祭(任务完成), 不该再提前置: %q", p.Adjust)
	}
	if p := withItems(245, []int{3068}, "1361"); len(p.Adjust) != 1 || !strings.Contains(p.Adjust[0], "璀璨回响") || strings.Contains(p.Adjust[0], "日炎圣盾") {
		t.Errorf("任务只差璀璨回响: %q", p.Adjust)
	}

	// P0-3: 1154 海牛阿福的勇士(奖励不可买 994403 金铲铲) 不得把金铲铲塞进待买
	if db.Augments["1154"] != nil {
		p := plan(222, "1154")
		for _, r := range p.Rows {
			if r.ID == "994403" || !buyable(r.ID) {
				t.Errorf("1154 不应推荐不可买奖励装 %s(%s)", r.ID, itemName(r.ID))
			}
		}
	}
	// 1318 升级：中娅在易(11)/德莱厄斯(122)等英雄上只推可买的 3157, 绝不推不可买 228002 巫师帽; 但已持有 228002 算满足
	for _, cid := range []int{11, 122} {
		if champByID(cid) == nil {
			continue
		}
		p := plan(cid, "1318")
		if first := p.Rows[0]; first.ID != "3157" {
			t.Errorf("英雄 %d 选 1318 第一件应为可买的 3157 中娅沙漏, 实际 %s(%s)", cid, first.ID, itemName(first.ID))
		}
	}
	if p := withItems(245, []int{228002}, "1318"); len(p.Adjust) != 0 {
		t.Errorf("已有 228002 巫师帽时 1318 已满足, 不应再强推中娅: %q", p.Adjust)
	}
	// 4.0/新升级卡: 3150 升级：风暴狂涌(4646)、2157 升级：死亡之舞(6333)、1996 升级：耀光(咒刃)、1336 升级：无尽之刃(3031)
	for _, tc := range []struct {
		aug  string
		want string
	}{{"3150", "4646"}, {"2157", "6333"}, {"1336", "3031"}} {
		if db.Augments[tc.aug] == nil || db.Items[tc.want] == nil {
			continue
		}
		p := plan(245, tc.aug)
		if p.Rows[0].ID != tc.want {
			t.Errorf("海克斯 %s 应把 %s(%s) 提到第一件, 实际 %s(%s)", tc.aug, tc.want, itemName(tc.want), p.Rows[0].ID, itemName(p.Rows[0].ID))
		}
	}
	if db.Augments["1996"] != nil {
		p := plan(245, "1996")
		spellblade := map[string]bool{"3078": true, "3100": true, "3508": true, "6662": true, "2510": true}
		if !spellblade[p.Rows[0].ID] {
			t.Errorf("1996 升级：耀光 应把咒刃成装提到第一件, 实际 %s(%s)", p.Rows[0].ID, itemName(p.Rows[0].ID))
		}
	}
	// 全 173 英雄 × 所有带 items/needs 的海克斯不变量: adj.front 100% 为商店可买成装(buyable)
	for _, c := range db.Champions {
		for id := range db.Augments {
			adj := computeAugAdjust(c, []string{id}, nil, map[string]int{})
			for _, fid := range adj.front {
				if !buyable(fid) {
					t.Fatalf("英雄 %s 海克斯 %s 把不可买装备 %s(%s) 放进 adj.front", c.Title, id, fid, itemName(fid))
				}
			}
		}
	}
}

// TestRerollAdvice 推荐卡不刷; 明显更差且按钮可用的刷; 没数据/胜率更高/按钮用过的不刷
func TestRerollAdvice(t *testing.T) {
	cs := []augChoice{
		{Name: "推荐", Best: true, Est: 0.54, Reroll: 1},
		{Name: "差", Est: 0.50, Reroll: 1},
		{Name: "没数据", Est: 0, Reroll: 1},
		{Name: "差但刷过", Est: 0.49, Reroll: -1},
	}
	got := rerollAdvice(cs, nil)
	want := []bool{false, true, false, false}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("%s: 建议刷新=%v, 应为 %v", cs[i].Name, got[i], want[i])
		}
	}
	// 推理上推荐卡更好, 但另一张胜率略高: 留着
	tv := &thinkView{res: thinkResult{Score: []int{3, 1}, Excluded: []bool{false, false}}}
	cs2 := []augChoice{{Name: "推荐", Best: true, Est: 0.52, Reroll: 1}, {Name: "胜率略高", Est: 0.525, Reroll: 1}}
	if rerollAdvice(cs2, tv)[1] {
		t.Error("胜率更高的那张应留着当备选")
	}
	cs2[1].Est = 0.50
	if !rerollAdvice(cs2, tv)[1] {
		t.Error("推理分更低、胜率也更低的应建议刷新")
	}
}
