// itemplan_excl.go — 商店互斥装备组过滤: 同一唯一被动组只能买一件, 避免推荐商店锁死的装备
//
// 依据游戏文件 items.cdtb.bin.json 里 mMaxGroupOwnable=1 且含多件成装的组:
//   - 救主灵刃(2525/3003/3053/3156/6673, 小件 3155)
//   - 最后的轻语(3033/3036/3071/3302/6694, 小件 3035)
//   - 虚空穿透(3135/3137/3302/8010, 小件 4630)
//   - 女神之泪(2526/3003/3004/3119, 小件 3070)
//   - 咒刃(2510/3078/3100/3508/6662, 小件 3057)
//   - 法术护盾(3102/3814, 小件 4632)
//   - 顺劈/九头蛇(226668/3074/3748/6631/6698, 小件 3077) — 已选「终极九头蛇」(2141)且未合成 226668 时豁免
//   - 献祭(223069/3068/6664, 小件 6660) — 已选「虚空献祭」(1361)且未合成 223069 时豁免
//   - 沃格勒特的巫师帽互斥(228002 互斥 3157 中娅、3089 死亡之帽)
package main

type exclGroup struct {
	name   string
	finals map[string]bool
	comps  map[string]bool
}

func makeIDSet(ids ...string) map[string]bool {
	m := make(map[string]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	return m
}

var itemExclGroups = []exclGroup{
	{name: "lifeline", finals: makeIDSet("2525", "3003", "3053", "3156", "6673"), comps: makeIDSet("3155")},
	{name: "lastwhisper", finals: makeIDSet("3033", "3036", "3071", "3302", "6694"), comps: makeIDSet("3035")},
	{name: "voidpen", finals: makeIDSet("3135", "3137", "3302", "8010"), comps: makeIDSet("4630")},
	{name: "tear", finals: makeIDSet("2526", "3003", "3004", "3119"), comps: makeIDSet("3070")},
	{name: "spellblade", finals: makeIDSet("2510", "3078", "3100", "3508", "6662"), comps: makeIDSet("3057")},
	{name: "annul", finals: makeIDSet("3102", "3814"), comps: makeIDSet("4632")},
	{name: "cleave", finals: makeIDSet("226668", "3074", "3748", "6631", "6698"), comps: makeIDSet("3077")},
	{name: "immolate", finals: makeIDSet("223069", "3068", "6664"), comps: makeIDSet("6660")},
	{name: "wooglet_zhonya", finals: makeIDSet("228002", "3157")},
	{name: "wooglet_rabadon", finals: makeIDSet("228002", "3089")},
}

// activeExclGroups 返回当前生效的互斥组(任务海克斯未完成前豁免对应组; 黑切联盟 7002 豁免 3071)
func activeExclGroups(picked []string, owned map[string]int) []exclGroup {
	hasPick := func(target string) bool {
		for _, p := range picked {
			if p == target {
				return true
			}
		}
		return false
	}
	skipCleave := hasPick("2141") && owned["226668"] == 0
	skipImmolate := hasPick("1361") && owned["223069"] == 0
	freeCleaver := hasPick("7002")
	out := make([]exclGroup, 0, len(itemExclGroups))
	for _, g := range itemExclGroups {
		if g.name == "cleave" && skipCleave {
			continue
		}
		if g.name == "immolate" && skipImmolate {
			continue
		}
		if g.name == "lastwhisper" && freeCleaver {
			nf := make(map[string]bool, len(g.finals))
			for id := range g.finals {
				if id != "3071" {
					nf[id] = true
				}
			}
			out = append(out, exclGroup{name: g.name, finals: nf, comps: g.comps})
			continue
		}
		out = append(out, g)
	}
	return out
}

// augAllowsMultiItem 海克斯明确允许购买多件同名成装(7002 黑切联盟 → 3071, 7011 真正的永恒 → 6657)
func augAllowsMultiItem(picked []string, id string) bool {
	for _, p := range picked {
		if (p == "7002" && id == "3071") || (p == "7011" && id == "6657") {
			return true
		}
	}
	return false
}

// exclCompBlockedByOwned 判断小件 comp 是否被身上已有的同互斥组成装锁死(防止 buyNow 推荐买不了的互斥小件)
func exclCompBlockedByOwned(comp string, owned map[string]int, groups []exclGroup) bool {
	for _, g := range groups {
		if !g.comps[comp] {
			continue
		}
		for f := range g.finals {
			if owned[f] > 0 {
				return true
			}
		}
	}
	return false
}

// exclBlockedByOwned 判断未买成装 id 是否被身上已有的互斥成装或非前驱互斥小件锁死
func exclBlockedByOwned(id string, owned map[string]int, groups []exclGroup) bool {
	db := curDB()
	for _, g := range groups {
		if !g.finals[id] {
			continue
		}
		for f := range g.finals {
			if f != id && owned[f] > 0 {
				return true
			}
		}
		for c := range g.comps {
			if owned[c] > 0 && (db == nil || !itemBuildsFrom(id, c, 0)) {
				return true
			}
		}
	}
	return false
}

// exclConflict 检查未买成装 id 是否与已有装备(含小件)或待占组 claimed 互斥
func exclConflict(id string, owned map[string]int, groups []exclGroup, claimed map[string]bool) bool {
	if exclBlockedByOwned(id, owned, groups) {
		return true
	}
	for _, g := range groups {
		if g.finals[id] && claimed[g.name] {
			return true
		}
	}
	return false
}

// markExclClaimed 标记 id 所占用的全部互斥组
func markExclClaimed(id string, groups []exclGroup, claimed map[string]bool) {
	for _, g := range groups {
		if g.finals[id] {
			claimed[g.name] = true
		}
	}
}

// filterExclSeq 过滤出装序列中的互斥冲突: 保留已有成装与排在前面的装备, 剔除后面同互斥组的未买装备
func filterExclSeq(seq []string, owned map[string]int, picked []string) []string {
	groups := activeExclGroups(picked, owned)
	claimed := make(map[string]bool, len(groups))
	for id, n := range owned {
		if n > 0 {
			markExclClaimed(id, groups, claimed)
		}
	}
	out := make([]string, 0, len(seq))
	for _, id := range seq {
		if owned[id] > 0 {
			out = append(out, id)
			markExclClaimed(id, groups, claimed)
			continue
		}
		if exclConflict(id, owned, groups, claimed) {
			continue
		}
		out = append(out, id)
		markExclClaimed(id, groups, claimed)
	}
	return out
}

// canAddExcl 判断能否把反制/候选成装 id 插入已有序列 seq(不与已有装备及 seq 已有项互斥)
func canAddExcl(id string, seq []string, owned map[string]int, picked []string) bool {
	groups := activeExclGroups(picked, owned)
	claimed := make(map[string]bool, len(groups))
	for oid, n := range owned {
		if n > 0 {
			markExclClaimed(oid, groups, claimed)
		}
	}
	for _, sid := range seq {
		markExclClaimed(sid, groups, claimed)
	}
	return !exclConflict(id, owned, groups, claimed)
}
