package dbgen

import (
	"encoding/json"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestArammetaMayhemVariant(t *testing.T) {
	db := &outDB{
		DDragon: "16.24.1",
		Items: map[string]*outItem{
			"6655":   {Name: "卢登的回声", Gold: 2850, Tags: []string{"ap", "haste", "mana"}, Final: true, From: []string{"3802"}},
			"4645":   {Name: "影焰", Gold: 3200, Tags: []string{"ap", "mpen"}, Final: true, From: []string{"3145"}},
			"3089":   {Name: "灭世者的死亡之帽", Gold: 3600, Tags: []string{"ap"}, Final: true, From: []string{"1058"}},
			"4646":   {Name: "风暴狂涌", Gold: 2900, Tags: []string{"ap", "mpen"}, Final: true, From: []string{"3145"}},
			"3135":   {Name: "虚空之杖", Gold: 3000, Tags: []string{"ap", "mpen"}, Final: true, From: []string{"4630"}},
			"3157":   {Name: "中娅沙漏", Gold: 3250, Tags: []string{"ap", "armor", "stasis"}, Final: true, From: []string{"2420"}},
			"3031":   {Name: "无尽之刃", Gold: 3400, Tags: []string{"ad", "crit"}, Final: true, From: []string{"1038"}},
			"3020":   {Name: "法师之靴", Gold: 1100, Tags: []string{"mpen"}, Boots: true, Final: true, From: []string{"1001"}},
			"3158":   {Name: "明朗之靴", Gold: 900, Tags: []string{"haste"}, Boots: true, Final: true, From: []string{"1001"}},
			"123430": {Name: "毁坏仪式", Gold: 3000, Tags: []string{"ap", "crit"}, Final: true, From: []string{"1018"}},
			"226668": {Name: "终极九头蛇", Gold: 6000, Tags: []string{"ad", "hp"}, Final: true}, // 不可买任务奖励
			"6656":   {Name: "卢登的回声(变体)", Gold: 2850, Tags: []string{"ap"}, Canon: "6655"},
			"1056":   {Name: "多兰之戒", Gold: 400, Tags: []string{"ap"}},
			"1001":   {Name: "鞋子", Gold: 300}, "1018": {Name: "灵巧披风", Gold: 600}, "1038": {Name: "暴风之剑", Gold: 1300},
			"1058": {Name: "无用大棒", Gold: 1200}, "2420": {Name: "探索者的护臂", Gold: 1600}, "3145": {Name: "海克斯科技发电机", Gold: 1100},
			"3802": {Name: "遗失的章节", Gold: 1200}, "4630": {Name: "枯萎珠宝", Gold: 1100},
		},
		Spells:    map[string]*outSpell{"4": {Name: "闪现"}, "6": {Name: "幽灵疾步"}, "32": {Name: "标记"}},
		Augments:  map[string]*outAug{},
		Champions: map[string]*outChamp{},
	}
	c := &outChamp{
		Name: "九尾妖狐",
		Variants: []*outVariant{
			{ID: "ap", Start: []statRow{{IDs: []string{"1056"}, Games: 1000, PR: 0.5, WR: 0.51}}},
		},
	}
	bd := &amBuildData{
		TotalGames: 342500,
		Groups: []amClusterGroup{
			{
				NameZH: "AP爆发", G: 130866, Pick: 0.382, WR: 0.5206,
				Core: []amItemRef{{ID: 6656}, {ID: 4645}}, // 含别名 6656 → 应归并到 6655
				Options: []amClusterOpt{
					{ID: 123430, G: 1238, Pick: 0.0036, WR: 0.5592, Lane: "winrate"}, // 低场次高胜率噪声, 不应挤占第 3 件
					{ID: 3089, G: 90842, Pick: 0.2652, WR: 0.5282, Lane: "popular"},
					{ID: 4646, G: 85495, Pick: 0.2496, WR: 0.5208},
					{ID: 3135, G: 49910, Pick: 0.1457, WR: 0.5049},
					{ID: 3020, G: 99000, Pick: 0.3, WR: 0.52}, // 鞋子, 不应进核心/备选
				},
			},
			{
				NameZH: "次流派", G: 50000, Pick: 0.14, WR: 0.51,
				Core:    []amItemRef{{ID: 6655}, {ID: 4646}},
				Options: []amClusterOpt{{ID: 3157, G: 30000, Pick: 0.09, WR: 0.515}},
			},
		},
		SingleItems: []amBuildRow{
			{G: 15806, Pick: 0.04, WR: 0.64, Items: []amItemRef{{ID: 226668}}}, // 任务奖励, 应过滤
			{G: 80000, Pick: 0.23, WR: 0.50, Items: []amItemRef{{ID: 3031}}},   // 纯 AD 与纯 AP 核心冲突, 应过滤
			{G: 40000, Pick: 0.12, WR: 0.52, Items: []amItemRef{{ID: 3157}}},
			{G: 35000, Pick: 0.10, WR: 0.51, Items: []amItemRef{{ID: 4646}}},
		},
		Boots: []amBuildRow{
			{G: 18993, Pick: 0.055, WR: 0.5159, Items: []amItemRef{{ID: 3158}}},
			{G: 190493, Pick: 0.556, WR: 0.5186, Items: []amItemRef{{ID: 3020}}},
			{G: 50000, Pick: 0.15, WR: 0.52, Items: []amItemRef{{ID: 3089}}}, // 非鞋, 应过滤
		},
		Spells: []amBuildRow{
			{G: 96170, Pick: 0.28, WR: 0.529, Items: []amItemRef{{ID: 4}, {ID: 6}}},
			{G: 180028, Pick: 0.52, WR: 0.517, Items: []amItemRef{{ID: 4}, {ID: 32}}},
		},
	}

	v, err := arammetaMayhemVariant(db, c, bd, "16.24")
	if err != nil {
		t.Fatalf("arammetaMayhemVariant 失败: %v", err)
	}
	if v.Mode != "mayhem" || v.Patch != "16.24" || v.Games != 342500 {
		t.Fatalf("基本字段不对: %+v", v)
	}
	if want := []string{"6655", "4645", "3089"}; !reflect.DeepEqual(v.Core[0].IDs, want) {
		t.Fatalf("Core[0] 应按场次选大帽并归并别名: got=%v want=%v", v.Core[0].IDs, want)
	}
	if len(v.Next) == 0 || v.Next[0].IDs[0] != "4646" {
		t.Fatalf("Next[0] 应为次热门 4646: got=%+v", v.Next)
	}
	for _, s := range v.Situ {
		if s.IDs[0] == "226668" || s.IDs[0] == "3031" || s.IDs[0] == "3020" {
			t.Errorf("Situ 不应包含任务奖励/伤害冲突/鞋子: %v", s.IDs)
		}
	}
	if len(v.Boots) != 2 || v.Boots[0].IDs[0] != "3020" {
		t.Fatalf("Boots 应按场次降序且过滤非鞋: got=%+v", v.Boots)
	}
	if len(v.Spells) != 2 || !reflect.DeepEqual(v.Spells[0].IDs, []string{"4", "32"}) {
		t.Fatalf("Spells 应按场次降序: got=%+v", v.Spells)
	}
	if len(v.Start) != 1 || v.Start[0].IDs[0] != "1056" {
		t.Fatalf("Start 应借 450 出门装: got=%+v", v.Start)
	}

	// 交给 validateDB 复验零硬错误
	c.Variants = append(c.Variants, v)
	db.Champions["103"] = c
	if errs, _ := validateDB(db); len(errs) > 0 {
		t.Fatalf("arammeta 生成的 mayhem 流派未通过 validateDB: %v", errs)
	}

	// 无 cluster 时应退回 Pairs
	bdPairs := &amBuildData{
		TotalGames: 500,
		Pairs:      []amBuildRow{{G: 120, Pick: 0.24, WR: 0.53, Items: []amItemRef{{ID: 6655}, {ID: 4645}}}},
	}
	vp, err := arammetaMayhemVariant(db, c, bdPairs, "16.24")
	if err != nil || len(vp.Core) != 1 || !reflect.DeepEqual(vp.Core[0].IDs, []string{"6655", "4645"}) {
		t.Fatalf("Pairs 回退失败: v=%+v err=%v", vp, err)
	}
}

func TestCoverageRegressionChecksFreshMayhem(t *testing.T) {
	dir := t.TempDir()
	mkDB := func(dd, mayPatch string, n int) *outDB {
		db := &outDB{
			Version: 2, GenVer: GenVersion, DDragon: dd,
			Items:     map[string]*outItem{"3089": {Name: "帽", Final: true}},
			Augments:  map[string]*outAug{"1": {Name: "A"}},
			Champions: map[string]*outChamp{},
		}
		for i := 0; i < n; i++ {
			id := string(rune('a' + i))
			db.Champions[id] = &outChamp{
				Variants: []*outVariant{{ID: "mayhem", Mode: "mayhem", Patch: mayPatch}},
			}
		}
		return db
	}
	old := mkDB("16.24.1", "16.24", 10)
	raw, _ := json.Marshal(old)
	if err := os.WriteFile(filepath.Join(dir, "reco_db.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	// 同版本下虽然沿用后总数仍为 10, 但本轮新抓为 0 → 必须拦截静默冻结
	g := newGenerator(Options{Out: dir})
	g.mayhemFresh = 0
	if why := g.coverageRegression(mkDB("16.24.1", "16.24", 10)); !strings.Contains(why, "海克斯实战出装新抓") {
		t.Fatalf("全沿用静默冻结应被拦截, 实际=%q", why)
	}
	// 新抓恢复到 10 → 放行
	g.mayhemFresh = 10
	if why := g.coverageRegression(mkDB("16.24.1", "16.24", 10)); why != "" {
		t.Fatalf("正常新抓不应被拦截: %q", why)
	}
	// 旧库本身还是上个版本沿用(omCur=0) → 不误报
	oldCarried := mkDB("16.24.1", "16.23", 10)
	raw2, _ := json.Marshal(oldCarried)
	_ = os.WriteFile(filepath.Join(dir, "reco_db.json"), raw2, 0o644)
	g.mayhemFresh = 0
	if why := g.coverageRegression(mkDB("16.24.1", "16.23", 10)); why != "" {
		t.Fatalf("旧库尚无本版新抓时不应误报: %q", why)
	}
}

func TestAugModelExcludesTierZeroAndDecaysByGap(t *testing.T) {
	db := &outDB{
		DDragon:   "16.24.1",
		Augments:  map[string]*outAug{"2134": {Name: "电涌力场"}, "1001": {Name: "泰坦", Changed: "16.24"}, "1002": {Name: "常青"}},
		Champions: map[string]*outChamp{},
	}
	// 构造 220 个英雄(超过原 >=200 阈值), 让 tier==0 的 2134 全部低 -6%
	for i := 1; i <= 220; i++ {
		cid := string(rune(1000 + i))
		db.Champions[cid] = &outChamp{
			CNWR:     0.50,
			AMean:    0.50,
			MMean:    0.50,
			AWRPatch: "16.24",
			Aug:      map[string]int{"1001": 1, "1002": 1}, // 2134 故意无档位(tier=0)
			AWR: map[string][2]float64{
				"1001": {0.53, 500},
				"1002": {0.53, 500},
			},
			MWR: map[string][2]float64{
				"2134": {0.44, 50}, // 小样本弱卡, 220 条 > 200
				"1001": {0.53, 500},
				"1002": {0.53, 500},
			},
		}
	}
	// 再加一张只有 1 个英雄(仅 gap>=2 远古 aramgg)与仅 gap=1 aramgg 的对比卡
	db.Augments["old2"] = &outAug{Name: "远古卡"}
	db.Augments["old1"] = &outAug{Name: "上版卡"}
	db.Champions["cmp"] = &outChamp{
		CNWR:     0.50,
		AMean:    0.50,
		AWRPatch: "16.24",
		AWRMinor: map[string]string{"old1": "16.23", "old2": "16.20"},
		Aug:      map[string]int{"old1": 2, "old2": 2}, // 先验约 0
		AWR: map[string][2]float64{
			"old1": {0.56, 400},
			"old2": {0.56, 400},
		},
	}

	fitAugEstimates(db, "16.24")
	if _, has0 := db.AugModel.TierOff["0"]; has0 {
		t.Fatalf("tierOff 不应拟合无档位 \"0\", 实际=%v", db.AugModel.TierOff)
	}
	// 2134 仅 50 局 44%, 先验应为 0(50%) 而非 -6%(44%): 后验必须明显拉回 50%(> 0.48)
	est2134 := db.Champions[string(rune(1001))].AEst["2134"][0]
	if est2134 < 0.485 {
		t.Fatalf("无档位卡 2134(50局 44%%) 不应被 tierOff[0] 毒化, 期望 >0.485, 实际=%.4f", est2134)
	}
	// gap>=2 远古卡比 gap==1 上版卡应衰减得更向先验(0.50)收缩且不确定度更大
	e1 := db.Champions["cmp"].AEst["old1"]
	e2 := db.Champions["cmp"].AEst["old2"]
	if !(e2[0] < e1[0] && e2[1] > e1[1]) {
		t.Fatalf("gap>=2 远古条应比 gap==1 衰减更重: old1=%v old2=%v", e1, e2)
	}
}

func TestKiwiWhitelistAndValidateMWR(t *testing.T) {
	db := &outDB{
		DDragon:   "16.24.1",
		Augments:  map[string]*outAug{},
		Champions: map[string]*outChamp{},
		Meta:      map[string]*outMeta{},
	}
	lib := map[string]*aramggAug{
		"1001": {ID: 1001, DisplayName: "泰坦的坚决", Enabled: true, Rarity: 2, IconLarge: "a.png"},
		"7001": {ID: 7001, DisplayName: "升级：兹若特传送门", Enabled: true, Rarity: 0, IconLarge: "b.png"},
		"1339": {ID: 1339, DisplayName: "激光治疗", Enabled: true, Rarity: 2, IconLarge: "c.png"},
	}
	kiwiAll := map[string]bool{"1001": true}
	skip := map[string]bool{}
	for id := range lib {
		if !kiwiAll[id] {
			skip[id] = true
		}
	}
	enabled, augmap, keep := map[string]bool{}, map[string]map[string]string{}, map[string]bool{}
	var fetched []string
	gone := applyAramggAugs(db, lib, map[string]int{}, skip, enabled, augmap, keep, func(id, icon string) error {
		fetched = append(fetched, id)
		return nil
	})
	if len(db.Augments) != 1 || db.Augments["1001"] == nil || len(fetched) != 1 || len(gone) != 2 {
		t.Fatalf("kiwi 白名单应跳过 7001/1339: augs=%v fetched=%v gone=%v", db.Augments, fetched, gone)
	}

	// validate.go: 仅在 MWR 中有数据的海克斯(如 2134)不应算「无数据」
	db.Augments["2134"] = &outAug{Name: "电涌力场", Rarity: "prismatic"}
	db.Champions["103"] = &outChamp{
		Name:  "阿狸",
		MMean: 0.50,
		MWR:   map[string][2]float64{"2134": {0.48, 300}},
	}
	_, report := validateDB(db)
	if !strings.Contains(report, "没有任何英雄的档位或胜率 1") { // 只有 1001 无数据, 2134 有 MWR
		t.Fatalf("报告应把 MWR 计入有数据覆盖(预期无数据 1 张): %s", report)
	}
}

func TestItemTagsShieldOnhitAndSpecialRecipe(t *testing.T) {
	mk := func(name string, gold int, tags []string, desc string, from []string, special int) *ddItem {
		it := &ddItem{
			Name:          name,
			Description:   desc,
			Tags:          tags,
			Maps:          map[string]bool{"12": true},
			From:          from,
			SpecialRecipe: special,
		}
		it.Gold.Total = gold
		it.Gold.Purchasable = special == 0
		return it
	}
	raw := map[string]*ddItem{
		"6695": mk("巨蛇之牙", 2500, []string{"Damage", "ArmorPenetration"}, "掠盾者 对一名敌方英雄造成伤害时，会使其获得的护盾值降低50%，身上的所有护盾降低50%。", []string{"3134"}, 0),
		"3065": mk("振奋盔甲", 2700, []string{"Health", "SpellBlock"}, "无拘活力 你身上的治疗和护盾效果提升25%。", []string{"3211"}, 0),
		"2522": mk("实现器", 2800, []string{"SpellDamage", "Mana"}, "你获得额外的0技能伤害、护盾值、治疗效果。", []string{"3802"}, 0),
		"3504": mk("炽热香炉", 2200, []string{"SpellDamage"}, "10% 治疗和护盾强度 对一名友方英雄施加治疗或护盾时，提供攻击特效。", []string{"3114"}, 0),
		"6673": mk("不朽盾弓", 3000, []string{"Damage", "CriticalStrike"}, "救主灵刃 在受到将使你的生命值跌到30%以下的伤害时，提供持续3秒的护盾值。", []string{"1037"}, 0),
		"3072": mk("饮血剑", 3400, []string{"Damage", "LifeSteal"}, "灵液护盾 将来自你的生命偷取的溢出治疗效果转化为 护盾值 。", []string{"1038"}, 0),
		"2504": mk("败魔", 2900, []string{"Health", "SpellBlock"}, "如果连续15秒没有受到魔法伤害，获得 魔法护盾 。", []string{"1057"}, 0),
		"3003": mk("大天使之杖", 2900, []string{"SpellDamage", "Mana"}, "法力流 技能在命中时提供 5最大法力值。在 360最大法力值 时转变为 炽天使之拥 。", []string{"3070"}, 0),
		"3040": mk("炽天使之拥", 2900, []string{"SpellDamage", "Mana"}, "救主灵刃 在受到将使你的生命值跌到30%以下的伤害时，提供持续3秒的 护盾值 。", nil, 3003),
		"3119": mk("凛冬之临", 2400, []string{"Health", "Mana"}, "法力流 普攻和技能在命中时会提供 3最大法力值。转变为 末日寒冬 。", []string{"3070"}, 0),
		"3121": mk("末日寒冬", 2400, []string{"Health", "Mana"}, "永续 定身或减速一名敌方英雄时会提供一个持续3秒的 护盾 。", nil, 3119),
		"3004": mk("魔宗", 2900, []string{"Damage", "Mana"}, "法力流 普攻和技能在命中时会提供 3最大法力值。", []string{"3070"}, 0),
		"3042": mk("魔切", 2900, []string{"Damage", "Mana"}, "冲击 攻击会对英雄造成 1.2%最大法力值的额外物理伤害 攻击特效 。", nil, 3004),
	}
	db := &outDB{Items: map[string]*outItem{}}
	buildItemsFromDD(db, raw)

	hasTag := func(id, tag string) bool {
		for _, tg := range db.Items[id].Tags {
			if tg == tag {
				return true
			}
		}
		return false
	}
	for _, id := range []string{"6695", "3065", "2522", "3504"} {
		if hasTag(id, "shield") {
			t.Errorf("%s %s 不应标 shield, tags=%v", id, db.Items[id].Name, db.Items[id].Tags)
		}
	}
	for _, id := range []string{"6673", "3072", "2504", "3003", "3040", "3119", "3121"} {
		if !hasTag(id, "shield") {
			t.Errorf("%s %s 应标 shield, tags=%v", id, db.Items[id].Name, db.Items[id].Tags)
		}
	}
	for _, id := range []string{"3003", "3040", "3119", "3121"} {
		if hasTag(id, "onhit") {
			t.Errorf("%s %s 不应因「命中时」误标 onhit, tags=%v", id, db.Items[id].Name, db.Items[id].Tags)
		}
	}
	for _, id := range []string{"3004", "3042"} {
		if !hasTag(id, "onhit") {
			t.Errorf("%s %s 应继承魔切的 onhit 标签, tags=%v", id, db.Items[id].Name, db.Items[id].Tags)
		}
	}
}

func TestAugItemsExtractionAndQuestRewardFilter(t *testing.T) {
	db := &outDB{
		Items: map[string]*outItem{
			"3157":   {Name: "中娅沙漏", Gold: 3250, Final: true, From: []string{"2420"}},
			"2420":   {Name: "探索者的护臂", Gold: 1600, Final: false},
			"3089":   {Name: "灭世者的死亡之帽", Gold: 3600, Final: true, From: []string{"1058"}},
			"1058":   {Name: "无用大棒", Gold: 1200, Final: false},
			"3031":   {Name: "无尽之刃", Gold: 3400, Final: true, From: []string{"1038"}},
			"6333":   {Name: "死亡之舞", Gold: 3300, Final: true, From: []string{"3133"}},
			"4646":   {Name: "风暴狂涌", Gold: 2900, Final: true, From: []string{"3145"}},
			"3057":   {Name: "耀光", Gold: 900, Final: false},
			"3078":   {Name: "三相之力", Gold: 3333, Final: true, From: []string{"3057"}},
			"3100":   {Name: "巫妖之祸", Gold: 2900, Final: true, From: []string{"3057"}},
			"6662":   {Name: "冰脉护手", Gold: 2900, Final: true, From: []string{"3057"}},
			"3068":   {Name: "日炎圣盾", Gold: 2700, Final: true, From: []string{"6660"}},
			"6664":   {Name: "璀璨回响", Gold: 2900, Final: true, From: []string{"6660"}},
			"6660":   {Name: "斑比的熔渣", Gold: 900, Final: false},
			"994403": {Name: "金铲铲", Gold: 2500, Final: true},
			"228002": {Name: "沃格勒特的巫师帽", Gold: 6000, Final: true},
			"223069": {Name: "虚空献祭", Gold: 6000, Final: true},
		},
	}
	cases := []struct {
		name string
		text string
		want []string
	}{
		{"海牛阿福的勇士", "任务：需求：参与击杀次。奖励：【金铲铲】", nil},
		{"升级：中娅", "【中娅沙漏】的冷却降低至45秒。你现在可以在【中娅沙漏】、【探索者的护臂】或【沃格勒特的巫师帽】凝滞期间移动。获得250金币。", []string{"3157"}},
		{"沃格勒特的巫师帽", "立刻获得一个<attention>无用大棒</attention>。任务：持有<attention>灭世者的死亡之帽</attention>和<attention>中娅沙漏</attention>。奖励：获得<attention>沃格勒特的巫师帽</attention>。", []string{"3089", "3157"}},
		{"升级：无尽之刃", "获得500金币。装备【无尽之刃】后，可使你的暴击造成额外暴击伤害。", []string{"3031"}},
		{"升级：死亡之舞", "获得250。死亡之舞的无视痛苦提升至40%所受伤害。", []string{"6333"}},
		{"升级：风暴狂涌", "<passive>风暴狂涌 - 风啸</passive>现在总会在一个区域内引爆。获得500金币。", []string{"4646"}},
		{"升级：耀光", "你的<passive>咒刃</passive>效果造成额外伤害并治疗你自身。获得250金币。", []string{"3078", "3100", "6662"}},
		{"艾卡西亚的陷落", "即刻：获得1个【斑比的熔渣】。任务：持有<keywordMajor>日炎圣盾</keywordMajor>和<keywordMajor>璀璨回响</keywordMajor>。奖励：将这些装备合成为<keywordMajor>虚空献祭</keywordMajor>。", []string{"3068", "6664"}},
	}
	for _, tc := range cases {
		got := augItems(db, tc.name, tc.text)
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("augItems(%q) = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestFinishAramggDropsAncientAndKeepsNewerMinor(t *testing.T) {
	db := &outDB{
		DDragon: "16.24.1",
		Champions: map[string]*outChamp{
			"103": {
				AMean:    0.50,
				AWRPatch: "16.23",
				Aug:      map[string]int{"cur": 1, "prev": 1, "old19": 1, "old22": 1},
				AWR: map[string][2]float64{
					"cur":   {0.56, 60000}, // 比多数版本 16.23 更新(16.24), 残差大时也绝不能删
					"prev":  {0.50, 90000}, // 16.23 多数版本
					"old19": {0.59, 400},   // 16.19 远古条(gap=5), 应直接丢弃
					"old22": {0.45, 400},   // 16.22 远古条(gap=2), 应直接丢弃
				},
				AWRMinor:   map[string]string{"cur": "16.24", "old19": "16.19", "old22": "16.22"},
				awrPatchOf: map[string]string{"cur": "16.24", "prev": "16.23", "old19": "16.19", "old22": "16.22"},
			},
			"222": {
				AMean:    0.50,
				AWRPatch: "16.24",
				Aug:      map[string]int{"cur": 1, "prev": 1},
				AWR: map[string][2]float64{
					"cur":  {0.56, 90000},
					"prev": {0.50, 60000}, // 比多数版本 16.24 更旧(16.23), 残差 >1% 时应剔除
				},
				AWRMinor:   map[string]string{"prev": "16.23"},
				awrPatchOf: map[string]string{"cur": "16.24", "prev": "16.23"},
			},
		},
	}
	finishAramgg(db)
	c103 := db.Champions["103"]
	if _, ok := c103.AWR["old19"]; ok {
		t.Error("16.19 远古条应被直接丢弃")
	}
	if _, ok := c103.AWR["old22"]; ok {
		t.Error("16.22(gap=2) 远古条应被直接丢弃")
	}
	if _, ok := c103.AWR["cur"]; !ok {
		t.Error("英雄 103 的新版本 16.24 条目绝不能被误删")
	}
	if _, ok := db.Champions["222"].AWR["prev"]; ok {
		t.Error("残差超 1% 时, 英雄 222 比多数版本 16.24 更旧的 16.23 条目应被剔除")
	}

	// 跨赛季(16.24 → 17.1): 16.24 条目(gap=99)应被丢弃
	db17 := &outDB{
		DDragon: "17.1.1",
		Champions: map[string]*outChamp{
			"103": {
				AMean:      0.50,
				AWRPatch:   "16.24",
				AWR:        map[string][2]float64{"a": {0.52, 1000}},
				awrPatchOf: map[string]string{"a": "16.24"},
			},
		},
	}
	finishAramgg(db17)
	if len(db17.Champions["103"].AWR) != 0 {
		t.Fatalf("跨赛季 16.24→17.1 旧条应清空, 实际=%v", db17.Champions["103"].AWR)
	}
}

func TestArammetaStageDecouplesPrevAndSupports5Slots(t *testing.T) {
	// 模拟 arammeta JSON: 1335(夺金) 第 1/2 屏纯 16.24(5pp 差), 第 4 屏仅 24 局且 prev=0.542;
	// 另有 5 槽数组验证 >=4 槽兼容
	payload := `{
		"poolAugments": [
			{"id": 1335, "g": 3013, "wr": 0.5298},
			{"id": 1001, "g": 2000, "wr": 0.5100}
		],
		"top": {
			"kGold": [
				{"id": 1335, "g": 3013, "wr": 0.5298, "slots": [
					{"g": 1525, "rawWr": 0.5521},
					{"g": 1364, "rawWr": 0.5022},
					{"g": 150,  "rawWr": 0.5727, "prev": 0.267},
					{"g": 24,   "rawWr": 0.6364, "prev": 0.542}
				]},
				{"id": 1001, "g": 2000, "wr": 0.5100, "slots": [
					{"g": 500, "rawWr": 0.54},
					{"g": 500, "rawWr": 0.52},
					{"g": 500, "rawWr": 0.50},
					{"g": 500, "rawWr": 0.48},
					{"g": 100, "rawWr": 0.45}
				]}
			]
		}
	}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(payload))
	}))
	defer srv.Close()

	// 直接走同结构解析逻辑(通过临时覆盖 httpc Transport 转发 arammetaBase 到测试服务器)
	g := newGenerator(Options{Cache: t.TempDir()})
	g.httpcSlow = srv.Client()
	orig := g.httpcSlow.Transport
	if orig == nil {
		orig = http.DefaultTransport
	}
	g.httpcSlow.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		req2 := req.Clone(req.Context())
		req2.URL.Scheme = "http"
		req2.URL.Host = strings.TrimPrefix(srv.URL, "http://")
		return orig.RoundTrip(req2)
	})
	g.am = arammetaState{
		tl: &amTierList{
			Patch: "16.24", DetailVersion: "v1", DetailBase: "api/champions",
			Champs: map[string]struct {
				WR      float64 `json:"wr"`
				RawWR   float64 `json:"rawWr"`
				G       float64 `json:"g"`
				PrevMix float64 `json:"prevMix"`
			}{"103": {WR: 0.52, RawWR: 0.52, G: 10000}},
		},
		patch:  "16.24",
		stage:  map[string]*[4][2]float64{},
		builds: map[string]*amBuildData{},
	}
	c := &outChamp{Name: "阿狸"}
	if err := g.buildArammetaChamp(c, "103", map[string]bool{"1335": true, "1001": true}); err != nil {
		t.Fatalf("buildArammetaChamp 失败: %v", err)
	}
	// 1335 有 prev 污染的 3/4 屏, 不应进 known, 但 1/2 屏必须进 stage 且第 1 屏显著高于第 2 屏
	if _, ok := g.am.raws[0].known["1335"]; ok {
		t.Error("含 prev 槽位的 1335 不应进 known")
	}
	st1335 := g.am.stage["1335"]
	if st1335 == nil || st1335[0][1] != 1525 || st1335[1][1] != 1364 || st1335[2][1] != 0 || st1335[3][1] != 0 {
		t.Fatalf("1335 应仅累计 1/2 洁净槽: %+v", st1335)
	}
	diff := st1335[0][0]/st1335[0][1] - st1335[1][0]/st1335[1][1]
	if math.Abs(diff-0.0499) > 0.001 {
		t.Fatalf("1335 第 1/2 屏胜率差应约 +4.99pp, 实际=%+.4f", diff)
	}
	// 5 槽数组 1001 应正常累计前 4 屏
	st1001 := g.am.stage["1001"]
	if st1001 == nil || st1001[0][1] != 500 || st1001[3][1] != 500 {
		t.Fatalf("5 槽数组应兼容并累计前 4 屏: %+v", st1001)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAramggAPIAction401Vs429(t *testing.T) {
	if retry, _ := aramggAPIAction(401, "100", "", 0); retry {
		t.Error("401 坏 Key 不应重试")
	}
	if retry, _ := aramggAPIAction(429, "0", "5", 0); retry {
		t.Error("429 且剩余额度为 0 不应重试")
	}
	if retry, wait := aramggAPIAction(429, "50", "5", 0); !retry || wait != 5*time.Second {
		t.Errorf("429 有余额首次应退避 5s 重试, 实际 retry=%v wait=%v", retry, wait)
	}
	if retry, wait := aramggAPIAction(429, "", "120", 0); !retry || wait != 15*time.Second {
		t.Errorf("Retry-After 过大应封顶 15s, 实际 retry=%v wait=%v", retry, wait)
	}
	if retry, _ := aramggAPIAction(429, "50", "5", 1); retry {
		t.Error("重试一次后仍 429 应降级不再重试")
	}
}
