package main

import (
	"strings"
	"testing"
)

func mkPlayer(champKey string, team string, items []int, k, d, a int) *livePlayer {
	p := &livePlayer{RawChampionName: "game_character_displayname_" + champKey, Team: team}
	for i, it := range items {
		p.Items = append(p.Items, struct {
			ItemID int `json:"itemID"`
			Slot   int `json:"slot"`
		}{it, i})
	}
	p.Scores.Kills, p.Scores.Deaths, p.Scores.Assists = k, d, a
	return p
}

// 玩家的买装思路: 防发育最好的那个(不是五人平均)、后排对爆发用保命装/前排补抗性、伤害类型看实际出装、
// 队友有重伤就稍晚、坦度按生命/抗性平衡
func TestAnalyzeLiveThreat(t *testing.T) {
	setDB(recoLoadDB())
	if curDB() == nil {
		t.Skip("没有推荐库")
	}
	text := func(rs []recoReason) string {
		var ss []string
		for _, r := range rs {
			ss = append(ss, r.Text)
		}
		return strings.Join(ss, " | ")
	}
	// 对面四个物理 + 一个超肥的乐芙兰(10/1)
	enemies := []*livePlayer{
		mkPlayer("Leblanc", "CHAOS", []int{6655, 3089, 3157, 3020}, 10, 1, 3),
		mkPlayer("Zed", "CHAOS", []int{3123}, 1, 5, 2),
		mkPlayer("Jinx", "CHAOS", []int{1038}, 1, 4, 3),
		mkPlayer("Garen", "CHAOS", nil, 0, 4, 1),
		mkPlayer("Darius", "CHAOS", []int{1036}, 1, 3, 2),
	}
	b, rs, dmg, _ := analyzeLive(champByID(99), nil, enemies, 1500, 40, 30) // 我是拉克丝(法强后排)
	t.Logf("乐芙兰很肥, 我是后排: dmg=%v %v\n  %s", dmg, b, text(rs))
	if b["stasis"] <= 0 || b["spellshield"] <= 0 {
		t.Errorf("后排对会切人的爆发法师, 应加保命装: %v", b)
	}
	if b["stasis"]+b["spellshield"]+b["shield"] > 2.5 {
		t.Errorf("保命装几个标签合计应封顶: %v", b)
	}
	b, rs, _, _ = analyzeLive(champByID(240), nil, enemies, 1500, 120, 60) // 我是克烈(前排)
	t.Logf("乐芙兰很肥, 我是前排: %v\n  %s", b, text(rs))
	if b["stasis"] > 0 || b["mr"] <= 0 {
		t.Errorf("前排对法师应补魔抗而不是金身: %v", b)
	}
	// AP 韦鲁斯最肥(射手但出法强装): 按装备算是法术伤害, 不能推护甲
	enemies = []*livePlayer{
		mkPlayer("Varus", "CHAOS", []int{6655, 3089, 3157, 3020}, 11, 2, 3),
		mkPlayer("Zed", "CHAOS", []int{3123}, 1, 5, 2),
		mkPlayer("Garen", "CHAOS", nil, 0, 4, 1),
		mkPlayer("Darius", "CHAOS", []int{1036}, 1, 3, 2),
	}
	b, rs, _, _ = analyzeLive(champByID(240), nil, enemies, 1500, 120, 60)
	t.Logf("AP 韦鲁斯很肥: %v\n  %s", b, text(rs))
	if strings.Contains(text(rs), "防韦鲁斯: 护甲") || !strings.Contains(text(rs), "防韦鲁斯: 魔抗") {
		t.Errorf("出法强装的韦鲁斯应按魔抗防: %s", text(rs))
	}
	// 物理射手最肥 → 护甲; 队友有重伤 → 重伤略降; 2400 生命 / 60 护甲的战士 → 先补护甲
	enemies = []*livePlayer{
		mkPlayer("Jinx", "CHAOS", []int{3031, 3046, 3006, 3094}, 12, 2, 4),
		mkPlayer("Soraka", "CHAOS", nil, 0, 3, 9),
		mkPlayer("Leona", "CHAOS", []int{3047}, 0, 4, 6),
		mkPlayer("Lulu", "CHAOS", nil, 1, 3, 7),
		mkPlayer("Sona", "CHAOS", nil, 0, 4, 8),
	}
	allies := []*livePlayer{mkPlayer("Garen", "ORDER", []int{3075}, 2, 2, 2)} // 队友有反甲(重伤)
	b, rs, _, _ = analyzeLive(champByID(240), allies, enemies, 2400, 60, 50)
	t.Logf("金克丝很肥 + 队友有重伤: %v\n  %s", b, text(rs))
	if b["armor"] <= 0 {
		t.Errorf("最肥的是物理射手, 应加护甲: %v", b)
	}
	if b["grievous"] >= 0 || b["grievous"] < -0.6 {
		t.Errorf("队友已有重伤, 重伤只略降: %v", b)
	}
	if !strings.Contains(text(rs), "抗性偏低") {
		t.Errorf("2400 生命 / 60 护甲的战士应先补护甲: %s", text(rs))
	}
	// 第一名不够格(死得比杀得多)时找第二名
	enemies = []*livePlayer{
		mkPlayer("Garen", "CHAOS", []int{3075, 3065, 3083, 3143, 3110, 3047}, 6, 7, 3),
		mkPlayer("Zed", "CHAOS", []int{3142, 6692, 3814, 6676, 3071}, 12, 1, 2),
		mkPlayer("Lulu", "CHAOS", nil, 0, 3, 7),
		mkPlayer("Sona", "CHAOS", []int{1052}, 0, 4, 8),
		mkPlayer("Soraka", "CHAOS", nil, 0, 4, 8),
	}
	_, rs, _, _ = analyzeLive(champByID(222), nil, enemies, 1500, 40, 30)
	t.Logf("盖伦装备多但 6/7, 劫 12/1: %s", text(rs))
	if !strings.Contains(text(rs), "防劫") {
		t.Errorf("应找到够格的劫: %s", text(rs))
	}

	// P0-1: 3 双水银鞋(3111) 或 3 件 300g 布甲(1029) 不触发穿透; 3 件魔抗成装只给 AP 推法穿, 不给纯 AD 金克丝推法穿
	bootsOnly := []*livePlayer{
		mkPlayer("Garen", "CHAOS", []int{3111, 1029}, 1, 1, 1),
		mkPlayer("Darius", "CHAOS", []int{3111, 1029}, 1, 1, 1),
		mkPlayer("Leona", "CHAOS", []int{3111, 1029}, 1, 1, 1),
	}
	b, _, _, _ = analyzeLive(champByID(99), nil, bootsOnly, 1500, 40, 30)
	if b["mpen"] > 0 || b["armpen"] > 0 {
		t.Errorf("仅水银鞋/布甲小件不应触发穿透强插: %v", b)
	}
	mrFinals := []*livePlayer{
		mkPlayer("Garen", "CHAOS", []int{2504}, 1, 1, 1),
		mkPlayer("Darius", "CHAOS", []int{3065}, 1, 1, 1),
		mkPlayer("Leona", "CHAOS", []int{4401}, 1, 1, 1),
	}
	bAP, _, _, _ := analyzeLive(champByID(99), nil, mrFinals, 1500, 40, 30)
	bAD, _, _, _ := analyzeLive(champByID(222), nil, mrFinals, 1500, 40, 30)
	if bAP["mpen"] < 2.0 {
		t.Errorf("AP 法师面对 3 件魔抗成装应加 mpen: %v", bAP)
	}
	if bAD["mpen"] > 0 {
		t.Errorf("纯 AD 金克丝面对 3 件魔抗成装不应加 mpen: %v", bAD)
	}

	// P1-5: buildResponse 在 live=true 且 session.liveDmg=true 时不重复叠加敌方伤害类型抗性分
	session.setForTest(func(st *sessionState) {
		st.liveBoost = map[string]float64{"mr": 2.0}
		st.liveReasons = []recoReason{{Text: "局内加权法伤 75% → 魔抗", Kind: "live", Tags: []string{"mr"}}}
		st.liveDmg = true
	})
	defer session.setForTest(func(st *sessionState) {
		st.liveBoost, st.liveReasons, st.liveDmg = nil, nil, false
	})
	resp := buildResponse(champByID(240), "", nil, []int{1, 99, 103, 134, 61}, true, true)
	reasons, _ := resp["reasons"].([]recoReason)
	dmgReasonCnt := 0
	for _, r := range reasons {
		if strings.Contains(r.Text, "法术") || strings.Contains(r.Text, "法伤") {
			dmgReasonCnt++
		}
	}
	if dmgReasonCnt != 1 {
		t.Errorf("buildResponse 启用 liveDmg 时不应重复计算敌方伤害类型理由: count=%d reasons=%+v", dmgReasonCnt, reasons)
	}
}
