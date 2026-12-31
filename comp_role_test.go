package main

import (
	"testing"
)

func TestCompRoleUnified(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}

	// 1. teamIDs 去重并保证 meID 排首只出现一次
	ids := teamIDs(32, []int{32, 99, 0, -1, 61, 99, 103})
	want := []int{32, 99, 61, 103}
	if len(ids) != len(want) {
		t.Fatalf("teamIDs 去重结果不对: got %v want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("teamIDs[%d]=%d want %d", i, ids[i], want[i])
		}
	}

	// 2. 阿木木(32) + 墨菲特(54) 在 compOf 与 analyzeCompOpt 中均被一致识别为 2 个坦克(修复旧口径 2 坦 vs 0 坦冲突)
	enemy := []int{32, 54, 16, 11, 1}
	ec := compOf(enemy)
	cr := analyzeComp(champByID(99), nil, enemy)
	tanks, _ := cr.summary["tank"].([]string)
	if ec.tanks < 2 || len(tanks) < 2 {
		t.Errorf("阿木木+墨菲特在 compOf(%d) 与 analyzeCompOpt(%v) 均应至少识别为 2 坦", ec.tanks, tanks)
	}
	// 努努(20, class=tank) 也必须被认作前排; 洛(497, support) 不被误认成前排
	if !isFrontlineChamp(champByID(20)) {
		t.Errorf("努努(20) 应被判定为前排")
	}
	if isFrontlineChamp(champByID(497)) {
		t.Errorf("洛(497) 不应被误判为前排")
	}

	// 3. 回复判定统一: 索拉卡(16)/娜美(267) 是强回复; 纯护盾软辅璐璐(117)/艾翁(427) 不误判为回复
	if !isHealerChamp(champByID(16)) || !isHealerChamp(champByID(267)) {
		t.Errorf("索拉卡/娜美应判定为强回复")
	}
	if isHealerChamp(champByID(117)) || isHealerChamp(champByID(427)) {
		t.Errorf("璐璐/艾翁属于护盾辅助, 不应误判为强回复触发重伤")
	}

	// 4. 突进战士判定: 亚索(157)/永恩(777)/艾瑞莉娅(39)/黛安娜(131) 均为突进战士
	for _, cid := range []int{157, 777, 39, 131} {
		if c := champByID(cid); c != nil && !isDiverChamp(c) {
			t.Errorf("%s(%d) 应判定为突进战士", c.Title, cid)
		}
	}

	// 5. 装备护盾/自保分类: 屏蔽巨蛇之牙(6695)/振奋盔甲(3065)/实现器(2522) 误标; 补认不朽盾弓(6673)/炽天使(3003)/末日寒冬(3119)
	for _, bad := range []string{"6695", "3065", "2522", "6616", "6617", "6620", "6621"} {
		it := db.Items[bad]
		if it == nil {
			continue
		}
		if itemHasRealShield(bad, it) || itemIsSelfProtect(bad, it) {
			t.Errorf("误标 shield 装备 %s(%s) 不应判定为自保护盾装", bad, it.Name)
		}
	}
	if !itemIsSelfProtect("6673", db.Items["6673"]) {
		t.Errorf("不朽盾弓(6673) 应被识别为自保核心装")
	}
	for _, owned := range []string{"6673", "3003", "3119", "3157", "3102", "3156", "3072"} {
		if it := db.Items[owned]; it != nil && !itemOwnedProtectsSelf(owned, it) {
			t.Errorf("持有 %s(%s) 应被识别为已具备自保", owned, it.Name)
		}
	}
}
