// comp_role.go — 统一英雄职责判定（前排/坦克/回复/突进）、队伍去重与装备自保/伤害属性分类
//
// 供 reco.go、augthink.go、live.go、itemplan*.go 与 style.go 共用，消除四套独立阈值互相打架的问题：
//   - 前排判定统一兼顾 Class=="tank" 与 kb.Champions 标注，解决努努/墨菲特/阿木木/布里茨/辛吉德漏判与洛误判；
//   - 回复判定统一结合 kb 标注与 Feat.Heal，排除璐璐/艾翁等纯护盾英雄的误判；
//   - 装备自保护盾运行时兼容屏蔽巨蛇之牙(6695)/振奋盔甲(3065)/软辅装的误标 shield，并补认不朽盾弓(6673)/炽天使(3003)/末日寒冬(3119)。
package main

import "strconv"

// teamIDs 规范化一支队伍的英雄 ID（去重、过滤 <=0，保证 meID 排首且只出现一次）。
func teamIDs(meID int, ally []int) []int {
	seen := make(map[int]bool, len(ally)+1)
	out := make([]int, 0, len(ally)+1)
	if meID > 0 {
		seen[meID] = true
		out = append(out, meID)
	}
	for _, id := range ally {
		if id > 0 && !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// isFrontlineChamp 统一己方/通用前排判定：坦克职业或 kb 标注为 tank/frontline；无 kb 时退回 Feat.Tank >= 0.70。
func isFrontlineChamp(c *dbChamp) bool {
	if c == nil {
		return false
	}
	if c.Class == "tank" {
		return true
	}
	if kc := kb.Champions[strconv.Itoa(c.ID)]; kc != nil {
		return hasTag(kc.Roles, "tank") || hasTag(kc.Has, "frontline")
	}
	return c.Feat.Tank >= 0.70
}

// isEnemyTankChamp 统一敌方「很肉/坦克」判定（用于穿透/破坦建议）：纯坦克或承伤百分位 >= tankCut(0.80)。
func isEnemyTankChamp(c *dbChamp) bool {
	if c == nil {
		return false
	}
	return c.Class == "tank" || c.Feat.Tank >= tankCut
}

// isHealerChamp 统一强回复/治疗英雄判定：结合 kb 治疗标签与 Feat.Heal，排除纯护盾软辅(璐璐/艾翁)误判。
func isHealerChamp(c *dbChamp) bool {
	if c == nil {
		return false
	}
	if kc := kb.Champions[strconv.Itoa(c.ID)]; kc != nil {
		if hasTag(kc.Has, "ally_heal") && c.Feat.Heal >= 0.65 {
			return true
		}
		if hasTag(kc.Has, "self_heal") && c.Feat.Heal >= 0.78 {
			return true
		}
		return false
	}
	return c.Feat.Heal >= healCut
}

// isDiverChamp 判断敌方战士是否属于具备切后排能力的突进战士（用于后排保命装触发）。
func isDiverChamp(c *dbChamp) bool {
	if c == nil || c.Class != "fighter" {
		return false
	}
	if kc := kb.Champions[strconv.Itoa(c.ID)]; kc != nil {
		if kc.Ranged {
			return false
		}
		return hasTag(kc.Has, "dash") || hasTag(kc.Has, "blink") || hasTag(kc.Has, "engage")
	}
	return true
}

// falseShieldItems 旧库由「护盾」泛正则误标 shield 的装备（破盾装、治疗护盾增幅装、仅给队友护盾的软辅装）。
var falseShieldItems = map[string]bool{
	"6695":   true, // 巨蛇之牙(破盾装，非自保)
	"3065":   true, // 振奋盔甲(增幅治疗/护盾，不自带护盾)
	"2522":   true, // 实现器(耗蓝增伤/增盾，无自保护盾)
	"6616":   true, // 流水法杖
	"6617":   true, // 月石再生器
	"6620":   true, // 海力亚的回响
	"6621":   true, // 黎明核心
	"124011": true, // 花晓之剑
	"2526":   true, // 耳语头环
	"3222":   true, // 米凯尔的祝福
	"3107":   true, // 救赎
	"3504":   true, // 炽热香炉
	"123430": true, // 毁坏仪式
}

// selfProtectCore 真正的自保/救主/凝滞/法术护盾/减伤核心装（豁免 itemDefShare >= 0.5 一刀切门槛）。
var selfProtectCore = map[string]bool{
	"6673": true, // 不朽盾弓(救主灵刃)
	"3072": true, // 饮血剑(溢出护盾)
	"3156": true, // 玛莫提乌斯之噬(魔法救主盾)
	"3814": true, // 夜之锋刃(法术护盾)
	"6692": true, // 星蚀(双命中护盾)
	"3053": true, // 斯特拉克的挑战护手(救主盾)
	"2525": true, // 原生质护带(救主最大生命+回血)
	"3157": true, // 中娅沙漏(凝滞)
	"3102": true, // 女妖面纱(法术护盾)
	"2504": true, // 败魔(魔法护盾)
	"6333": true, // 死亡之舞(无视痛苦防爆发)
	"3139": true, // 水银弯刀(净化+魔抗)
}

// selfProtectOwned 仅用于「身上已持有即视为具备自保」的装备（含叠层变身后带盾的炽天使/末日寒冬与任务装巫师帽）。
var selfProtectOwned = map[string]bool{
	"3003":   true, // 大天使之杖 → 3040 炽天使之拥(救主盾)
	"3040":   true, // 炽天使之拥(变身别名)
	"3119":   true, // 凛冬之临 → 3121 末日寒冬(护盾)
	"3121":   true, // 末日寒冬(变身别名)
	"228002": true, // 沃格勒特的巫师帽(凝滞)
}

// itemHasRealShield 装备是否真正提供自保护盾（过滤误标，并补认变身盾装）。
func itemHasRealShield(id string, it *dbItem) bool {
	if it == nil {
		return false
	}
	if falseShieldItems[id] {
		return false
	}
	if id == "6673" || id == "3072" || id == "3156" || id == "6692" || id == "3053" ||
		id == "3003" || id == "3040" || id == "3119" || id == "3121" || id == "2504" {
		return true
	}
	return hasTag(it.Tags, "shield")
}

// itemIsSelfProtect 装备是否属于真正的自保/保命装（可用于推荐提前或免受 itemDefShare < 0.5 淘汰）。
func itemIsSelfProtect(id string, it *dbItem) bool {
	if it == nil {
		return false
	}
	if falseShieldItems[id] {
		return false
	}
	if selfProtectCore[id] {
		return true
	}
	return hasTag(it.Tags, "stasis") || hasTag(it.Tags, "spellshield") || itemHasRealShield(id, it)
}

// itemOwnedProtectsSelf 身上已有这件成装时，是否提供真正的自保机制（含炽天使/末日寒冬/巫师帽）。
func itemOwnedProtectsSelf(id string, it *dbItem) bool {
	if it == nil {
		return false
	}
	if selfProtectOwned[id] {
		return true
	}
	return itemIsSelfProtect(id, it)
}

// itemMatchesDmg 判断装备伤害属性是否与己方出装方向 myDmg("ad"/"ap"/"") 兼容。
func itemMatchesDmg(it *dbItem, myDmg string) bool {
	if it == nil {
		return false
	}
	hasAP, hasAD, hasMPen, hasArmPen := false, false, false, false
	for _, t := range it.Tags {
		switch t {
		case "ap":
			hasAP = true
		case "ad":
			hasAD = true
		case "mpen":
			hasMPen = true
		case "armpen":
			hasArmPen = true
		}
	}
	switch myDmg {
	case "ad":
		if hasAP && !hasAD {
			return false
		}
		if hasMPen && !hasAD && !hasArmPen {
			return false
		}
	case "ap":
		if hasAD && !hasAP {
			return false
		}
		if hasArmPen && !hasAP && !hasMPen {
			return false
		}
	}
	return true
}
