package main

import (
	"strings"
	"testing"
	"time"
)

// 针对装提前: 后排对很肥的刺客 → 下一件保命装(对得上伤害类型); 激进门槛更高; 已有就不提前; 前排对法术压倒 → 第二件魔抗
func TestUrgentDefense(t *testing.T) {
	setDB(recoLoadDB())
	if curDB() == nil {
		t.Skip("没有推荐库")
	}
	defer func() {
		lcuAuto.Lock()
		lcuAuto.BuildStyle = ""
		lcuAuto.Unlock()
		reco.Lock()
		reco.liveThreat = nil
		reco.Unlock()
	}()
	plan := func(champ int, items []int, th *liveThreat, style string) *itemPlan {
		lcuAuto.Lock()
		lcuAuto.BuildStyle = style
		lcuAuto.Unlock()
		reco.Lock()
		reco.variant = map[int]string{}
		reco.myChamp, reco.gameMode, reco.queueID, reco.augPicked = champ, "KIWI", 0, nil
		reco.ally, reco.enemy, reco.liveBoost, reco.liveReasons, reco.liveDmg = nil, nil, nil, nil, false
		reco.liveThreat = th
		reco.myItems, reco.myItemsOK, reco.myGold = items, true, 0
		reco.liveOK, reco.liveAt = true, time.Now()
		reco.Unlock()
		return computeItemPlan()
	}
	next := func(p *itemPlan) (string, string) {
		for _, r := range p.Rows {
			if r.State != "owned" {
				return itemName(r.ID), r.Why
			}
		}
		return "", ""
	}
	tags := func(name string) map[string]bool {
		out := map[string]bool{}
		for _, it := range curDB().Items {
			if it.Name == name && it.Canon == "" && it.Final {
				for _, tg := range it.Tags {
					out[tg] = true
				}
				break
			}
		}
		return out
	}
	leblanc := &liveThreat{AP: 0.65, AD: 0.3, Name: "乐芙兰", Class: "assassin", Magic: true, Ratio: 2.6, Kills: 10, Deaths: 1, KDA: "10/1/3"}
	// 拉克丝(法强后排)已有一件成装 + 鞋
	p := plan(99, []int{6655, 3020}, leblanc, "")
	n, why := next(p)
	t.Logf("拉克丝 vs 乐芙兰 10/1: 下一件 %s(%s) %s", n, why, p.StyleNote)
	if tg := tags(n); !(tg["stasis"] || tg["spellshield"]) {
		t.Errorf("法强后排对很肥的刺客, 下一件应是金身/女妖: %s", n)
	}
	// 激进: 乐芙兰没那么肥(1.6 倍)就不提前
	mid := *leblanc
	mid.Ratio = 1.6
	p = plan(99, []int{6655, 3020}, &mid, "aggr")
	if n2, _ := next(p); n2 == n {
		t.Errorf("激进风格 1.6 倍不该提前保命装: %s", n2)
	}
	// 已有中娅: 不再提前
	p = plan(99, []int{6655, 3157, 3020}, leblanc, "")
	if strings.Contains(p.StyleNote, "提到") {
		t.Errorf("已有中娅不该再提前: %s", p.StyleNote)
	}
	// 金克丝(物理后排) vs 很肥的劫: 下一件是物理能用的保命装, 不是中娅
	zed := &liveThreat{AP: 0.1, AD: 0.85, Name: "劫", Class: "assassin", Magic: false, Ratio: 2.4, Kills: 9, Deaths: 1, KDA: "9/1/2"}
	p = plan(222, []int{6672, 3006}, zed, "")
	n, why = next(p)
	t.Logf("金克丝 vs 劫 9/1: 下一件 %s(%s)", n, why)
	if tg := tags(n); tg["ap"] && !tg["ad"] || !(tg["shield"] || tg["spellshield"] || tg["armor"]) {
		t.Errorf("物理后排对刺客, 应是物理能用的保命装: %s", n)
	}
	// 克烈(前排) vs 法术压倒(80%): 第二件魔抗
	apHeavy := &liveThreat{AP: 0.8, AD: 0.15}
	p = plan(240, []int{3084, 3047}, apHeavy, "")
	t.Logf("克烈 vs 法术 80%%: %s, 待买 %v", p.StyleNote, func() []string {
		var o []string
		for _, r := range p.Rows {
			if r.State != "owned" {
				o = append(o, itemName(r.ID))
			}
		}
		return o
	}())
	if !strings.Contains(p.StyleNote, "下一件") { // 已经有一件成装(心之钢): 「最晚第二件」的期限到了
		t.Errorf("前排对法术压倒、已有一件成装, 应下一件补魔抗: %q", p.StyleNote)
	}
	// 一件成装都没有: 先让第一件核心出完, 魔抗放第二件; 期限按成装数, 不随重算往后挪
	p = plan(240, []int{3047}, apHeavy, "")
	if !strings.Contains(p.StyleNote, "第二件") {
		t.Errorf("还没有成装时应放第二件: %q", p.StyleNote)
	}
}
