package dbgen

import (
	"os"
	"testing"
)

func TestPatchGap(t *testing.T) {
	for _, c := range []struct {
		from, to string
		want     int
	}{
		{"16.20", "16.21", 1}, {"16.21", "16.21", 0}, {"16.19", "16.21", 2}, {"16.22", "16.21", -1},
		{"16.24", "17.1", 99}, {"16.10", "17.1", 99}, {"", "16.21", -1}, // 跨赛季隔几个版本不知道: 不沿用
	} {
		if g := PatchGap(c.from, c.to); g != c.want {
			t.Errorf("PatchGap(%q, %q) = %d, 要 %d", c.from, c.to, g, c.want)
		}
	}
}

// 新版本 OP.GG 样本不够: 沿用上一份库里上个版本以内的海克斯实战出装, 装备按现在的装备表重新过滤
func TestCarryMayhemVariant(t *testing.T) {
	items := map[string]*outItem{
		"3089": {Name: "灭世者的死亡之帽", Final: true}, "6655": {Name: "卢登的回声", Final: true},
		"3157": {Name: "中娅沙漏", Final: true}, "3020": {Name: "法师之靴", Final: true, Boots: true},
		"3135": {Name: "虚空之杖", Final: true},
		"6656": {Name: "卢登的回声(变体)", Final: true, Canon: "6655"}, "1056": {Name: "多兰之戒"},
	}
	cur := &outDB{DDragon: "16.21.1", Items: items, Spells: map[string]*outSpell{"4": {}, "32": {}}}
	mk := func(patch, ddragon string) *outDB {
		return &outDB{DDragon: ddragon, Meta: map[string]*outMeta{"mayhem": {Patch: patch}},
			Champions: map[string]*outChamp{"99": {Variants: []*outVariant{
				{ID: "main", Core: []statRow{{IDs: []string{"6655", "3089"}}}},
				{ID: "mayhem", Mode: "mayhem", Games: 900,
					Core:   []statRow{{IDs: []string{"6655", "3089", "3157"}}, {IDs: []string{"6655", "9999", "3089"}}}, // 第二组有删掉的装备
					Situ:   []statRow{{IDs: []string{"3135"}}, {IDs: []string{"9999"}}},
					Boots:  []statRow{{IDs: []string{"3020"}}, {IDs: []string{"3089"}}}, // 第二行不是鞋
					Spells: []statRow{{IDs: []string{"4", "32"}}, {IDs: []string{"4", "77"}}},
					Start:  []statRow{{IDs: []string{"1056", "2003", "2003"}}, {IDs: []string{"9998"}}}, // 药水不在装备表也要留
				}}}}}
	}
	v := carryMayhemVariant(cur, mk("16.20", "16.20.1"), "99")
	if v == nil {
		t.Fatal("上个版本的出装应沿用")
	}
	if v.Patch != "16.20" || v.Mode != "mayhem" || len(v.Core) != 1 || len(v.Situ) != 1 || len(v.Boots) != 1 || len(v.Spells) != 1 || len(v.Start) != 1 {
		t.Errorf("过滤不对: patch=%s core=%v situ=%v boots=%v spells=%v start=%v", v.Patch, v.Core, v.Situ, v.Boots, v.Spells, v.Start)
	}
	// 变成别名的装备归到规范 id; 第一套核心有一件不在了 → 整套不沿用
	alias := mk("16.20", "16.20.1")
	alias.Champions["99"].Variants[1].Core[0].IDs = []string{"6656", "3089", "3157"}
	if v := carryMayhemVariant(cur, alias, "99"); v == nil || v.Core[0].IDs[0] != "6655" {
		t.Errorf("别名应归到规范 id: %+v", v)
	}
	gone := mk("16.20", "16.20.1")
	gone.Champions["99"].Variants[1].Core[0].IDs = []string{"6655", "9999", "3157"}
	if carryMayhemVariant(cur, gone, "99") != nil {
		t.Error("第一套核心有删掉的装备时不应沿用(备选/情境装是围绕它统计的)")
	}
	if carryMayhemVariant(cur, mk("16.19", "16.19.1"), "99") != nil {
		t.Error("早两个版本的不应沿用")
	}
	if carryMayhemVariant(cur, mk("16.20/16.21", "16.21.1"), "99") == nil {
		t.Error("同版本的库(多版本混合, 没有逐英雄版本时按库版本)应沿用")
	}
	if carryMayhemVariant(cur, nil, "99") != nil || carryMayhemVariant(cur, mk("16.20", "16.20.1"), "1") != nil {
		t.Error("没有上一份库/没有这个英雄时返回 nil")
	}
	// 已经是沿用来的(带 Patch): 按它自己的版本算, 不按库版本
	old := mk("16.21", "16.21.1")
	old.Champions["99"].Variants[1].Patch = "16.20"
	if v := carryMayhemVariant(cur, old, "99"); v == nil || v.Patch != "16.20" {
		t.Errorf("再沿用应保留原统计版本: %+v", v)
	}
	old.Champions["99"].Variants[1].Patch = "16.19"
	if carryMayhemVariant(cur, old, "99") != nil {
		t.Error("原统计版本太旧(16.19)的不应一直沿用下去")
	}
}

func TestCarryStage(t *testing.T) {
	s := [4]float64{0.02, 0, -0.01, -0.03}
	w := [4]float64{0.4, 0.3, 0.2, 0.1}
	cur := &outDB{DDragon: "16.21.1", Augments: map[string]*outAug{"1": {}, "2": {Stage: &[4]float64{0.01}}, "3": {}, "4": {}, "5": {}}}
	old := &outDB{DDragon: "16.20.1", Meta: map[string]*outMeta{"stage": {Patch: "16.20"}}, Augments: map[string]*outAug{
		"1": {Stage: &s, StageW: &w},                      // 上个版本 → 减半
		"2": {Stage: &s},                                  // 这次已经有了 → 不动
		"3": {Stage: &s, StageP: "16.20", StageOld: true}, // 已经减过 → 不再减
		"4": {Stage: &s, StageP: "16.19"},
		"5": {Stage: &s, StageP: "16.21", StageOld: true}, // 同版本、当初就是减过半的(arammeta 落后时算的) → 照搬并保留标记                 // 太旧
	}}
	if n := carryStage(cur, old); n != 3 {
		t.Errorf("应沿用 3 张, 实际 %d", n)
	}
	if a := cur.Augments["5"]; a.Stage == nil || a.Stage[0] != 0.02 || !a.StageOld {
		t.Errorf("同版本照搬, 「已减过」的标记要留着(下个版本沿用时不再减): %+v", a)
	}
	if a := cur.Augments["1"]; a.Stage == nil || a.Stage[0] != 0.01 || a.Stage[3] != -0.015 || !a.StageOld || a.StageP != "16.20" || a.StageW[0] != 0.4 {
		t.Errorf("上个版本应减半并标记: %+v %v", a, a.Stage)
	}
	if a := cur.Augments["2"]; a.Stage[0] != 0.01 {
		t.Errorf("这次算出来的不能被覆盖: %v", a.Stage)
	}
	if a := cur.Augments["3"]; a.Stage == nil || a.Stage[0] != 0.02 {
		t.Errorf("已经减过的不再减: %v", a.Stage)
	}
	if cur.Augments["4"].Stage != nil {
		t.Error("太旧的不沿用")
	}
}

// 图标沿用: 输出目录里已有、iconKey 没变、没到期 → 直接用旧文件(不下载、不重写); 没有 augicon_keys.json 时从 augmap.json 起步
func TestAugIconsReuse(t *testing.T) {
	root := t.TempDir()
	dir := root + "/augicons"
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(root+"/augmap.json", []byte(`{"1001":{"iconKey":"foo_large"}}`), 0o644)
	_ = os.WriteFile(dir+"/1001.png", []byte("OLDPNG"), 0o644)
	ic := newAugIcons(dir, nil)
	if err := ic.get("1001", "foo_large.png"); err != nil || ic.reused != 1 {
		t.Fatalf("应沿用旧图标: err=%v reused=%d", err, ic.reused)
	}
	if b, _ := os.ReadFile(dir + "/1001.png"); string(b) != "OLDPNG" {
		t.Fatal("旧图标被改了")
	}
	_ = os.WriteFile(root+"/augicon_keys.json", []byte(`{"1001":"bar_large"}`), 0o644) // key 记录优先于 augmap
	if ic2 := newAugIcons(dir, nil); ic2.keys["1001"] != "bar_large" {
		t.Fatalf("应读 augicon_keys.json: %v", ic2.keys)
	}
	ic2 := newAugIcons(dir, nil)
	ic2.keys["2108"] = "old_key"
	if !ic2.pruneKeys(map[string]bool{"1001.png": true}) || ic2.keys["2108"] != "" || ic2.keys["1001"] == "" {
		t.Fatalf("pruneKeys 应清理废弃 key: %v", ic2.keys)
	}
}

func TestRemovedAugSkipsIcon(t *testing.T) {
	db := &outDB{Augments: map[string]*outAug{}}
	lib := map[string]*aramggAug{
		"1001": {ID: 1001, DisplayName: "泰坦的坚决", Enabled: true, Rarity: 2, IconLarge: "iamthejuggernaut_large.png"},
		"2108": {ID: 2108, DisplayName: "主玩辅助", Enabled: true, Rarity: 1, IconLarge: "questsupportmain_large.png"},
	}
	var fetched []string
	enabled, augmap, keep := map[string]bool{}, map[string]map[string]string{}, map[string]bool{}
	gone := applyAramggAugs(db, lib, map[string]int{}, map[string]bool{"2108": true}, enabled, augmap, keep, func(id, icon string) error {
		fetched = append(fetched, id)
		return nil
	})
	if len(fetched) != 1 || fetched[0] != "1001" {
		t.Fatalf("已移除卡不应请求图标, 实际请求=%v", fetched)
	}
	if len(gone) != 1 || gone[0] != "主玩辅助" || db.Augments["2108"] != nil || enabled["2108"] {
		t.Fatalf("已移除卡不应入库: gone=%v db=%v enabled=%v", gone, db.Augments, enabled)
	}
}

func TestConvertBuildFiltersBootsFromNext(t *testing.T) {
	db := &outDB{
		Items: map[string]*outItem{
			"3089": {Name: "灭世者的死亡之帽", Final: true},
			"6655": {Name: "卢登的回声", Final: true},
			"3157": {Name: "中娅沙漏", Final: true},
			"3158": {Name: "明朗之靴", Final: true, Boots: true},
			"3111": {Name: "水银之靴", Final: true, Boots: true},
			"3135": {Name: "虚空之杖", Final: true},
		},
	}
	b := &iesBuild{
		Games: 500,
		CoreItems: []iesStat{
			{Games: 200, ItemIDs: "6655,3089,3157"},
		},
		ItemsAfterCore: map[string]map[string][]iesStat{
			"3089,3157,6655": {
				"1": {
					{Games: 120, ItemIDs: "3158"}, // 鞋子：应过滤
					{Games: 110, ItemIDs: "3111"}, // 鞋子：应过滤
					{Games: 90, ItemIDs: "3135"},
					{Games: 80, ItemIDs: "3135"}, // 重复：应去重
				},
			},
		},
	}
	v := convertBuild(db, b)
	if v == nil {
		t.Fatal("convertBuild 不应返回 nil")
	}
	if len(v.Next) != 1 || len(v.Next[0].IDs) != 1 || v.Next[0].IDs[0] != "3135" {
		t.Fatalf("v.Next 应过滤鞋子并去重，实际=%+v", v.Next)
	}
}
