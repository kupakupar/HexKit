// itemplan_threat.go — 针对装要不要提前、提到第几件(LOGIC.md 第 5 节)
//
// 玩家的做法: 平时按核心路线买; 对面有人肥到能秒你、或者一种伤害压倒性地多时, 下一件(最晚第二件)就补对口的防御。
// 原来这件事散在三处(阵容强烈需要时插在核心之后、稳健风格插第二件、局势软加分只影响第四件以后), 结果后排对上很肥的刺客时,
// 保命装默认第五六件才出现。现在统一成一条规则:
//
//	威胁:   对面最肥且够格的敌人(威胁权重 ÷ 其余平均 = Ratio, 3 杀以上且杀的不比死的少), 或对面一种伤害占压倒性
//	脆弱度: 你在后排还是前排、身上有没有对口的防御装
//	门槛按风格: 激进 Ratio ≥ 2.0 / 均衡 1.5 / 稳健 1.3; 伤害占比 激进 0.75 / 均衡 0.7 / 稳健 0.65
//
//	后排 + 最肥的是刺客/法师            → 保命装(法强: 金身/女妖; 物理: 护盾类), 下一件(还没成装时第二件)
//	后排 + 最肥的是物理射手              → 带护甲的保命/防御装, 第二件
//	前排 + 最肥的那个 / 一种伤害压倒性   → 对口抗性装, 第二件
//	稳健风格、没有特定威胁、身上和前三件都没有防御装 → 一件对得上的防御装, 第二件
//
// 候选只从本英雄常出的装备(出装序列)和本英雄档位前两档的装备里挑, 必须对得上自己的伤害类型(物理英雄不推中娅)。
package main

import "math"

// urgentDefense 返回要提前的装备、放在待买第几件(0 = 下一件, 1 = 第二件)、理由; 不需要时返回 ""
func urgentDefense(champ *dbChamp, core []string, rho float64, th *liveThreat, owned map[string]int, seq []string, forceBoost map[string]float64, picked []string, hasBoots bool) (string, int, string) {
	return urgentDefenseOpt(champ, core, rho, th, owned, seq, forceBoost, picked, hasBoots, nil)
}

func urgentDefenseOpt(champ *dbChamp, core []string, rho float64, th *liveThreat, owned map[string]int, seq []string, forceBoost map[string]float64, picked []string, hasBoots bool, banned map[string]bool) (string, int, string) {
	db := curDB()
	if champ == nil || db == nil {
		return "", 0, ""
	}
	myDmg := coreDmg(champ, core)
	front := champ.Class == "fighter" || champ.Class == "tank"
	ratioCut, shareCut := 1.5, 0.7
	switch {
	case rho >= 0.3:
		ratioCut, shareCut = 2.0, 0.75
	case rho <= -0.3:
		ratioCut, shareCut = 1.3, 0.65
	}
	nFinal := 0
	for id, n := range owned {
		if it := db.Items[id]; it != nil && it.Final && !it.Boots {
			nFinal += n
		}
	}
	// 放第几件按「已经出了几件成装」定期限, 不按待买列表的位置(否则每买一件核心, 「第二件」就往后挪一次):
	// 期限到了(已有成装)就是下一件; 一件成装都没有时先让第一件核心出完(威胁极大时也直接下一件)
	firstPos := 0
	if nFinal == 0 {
		firstPos = 1
	}
	posLabel := func(p int) string {
		if p == 0 {
			return "下一件"
		}
		return "第二件"
	}
	// 需求: 要什么样的装(threatRes = 对口的抗性, 空 = 不限), 放第几件, 理由
	need, threatRes, pos, why := false, "", 1, ""
	if th != nil && th.Name != "" && th.Ratio >= ratioCut && th.Kills >= 4 {
		res, resName := "armor", "护甲"
		if th.Magic {
			res, resName = "mr", "魔抗"
		}
		diverFighter := th.Class == "fighter" && (th.ChampID == 0 || isDiverChamp(champByID(th.ChampID)))
		switch {
		case !front && (th.Class == "assassin" || th.Class == "mage" || diverFighter):
			need, threatRes, pos = true, res, firstPos
			if th.Ratio >= 2.5 {
				pos = 0
			}
			why = "对面" + th.Name + "(" + th.KDA + ")很肥、会切后排 → " + posLabel(pos) + "先出保命装"
		case !front && th.Class == "marksman" && th.Magic:
			need, threatRes, pos = true, "mr", firstPos
			if th.Ratio >= 2.5 {
				pos = 0
			}
			why = "对面" + th.Name + "(" + th.KDA + ")很肥、法术爆发高 → " + posLabel(pos) + "补魔抗/保命装"
		case !front && th.Class == "marksman" && !th.Magic:
			need, threatRes, pos = true, "armor", firstPos
			why = "对面" + th.Name + "(" + th.KDA + ")很肥、靠普攻输出 → " + posLabel(pos) + "补保命/护甲装"
		case front:
			need, threatRes, pos = true, res, firstPos
			why = "对面" + th.Name + "(" + th.KDA + ")很肥 → " + posLabel(pos) + "补" + resName
		}
	}
	if !need && front && th != nil && math.Max(th.AP, th.AD) >= shareCut {
		res, resName, share := "armor", "护甲", th.AD
		if th.AP > th.AD {
			res, resName, share = "mr", "魔抗", th.AP
		}
		need, threatRes, pos = true, res, firstPos
		why = "对面约 " + itoa(int(share*100)) + "% 伤害是" + map[string]string{"armor": "物理", "mr": "法术"}[res] + " → " + posLabel(pos) + "补" + resName
	}
	if !need && rho <= -0.4 {
		need, pos = true, firstPos
		if forceBoost["mr"] > forceBoost["armor"]+0.5 {
			threatRes = "mr"
		} else if forceBoost["armor"] > forceBoost["mr"]+0.5 {
			threatRes = "armor"
		}
		why = "稳健风格: " + posLabel(pos) + "补一件保命/防御装"
	}
	if !need {
		return "", 0, ""
	}
	// 身上已经有对口的保护(含盾弓/炽天使/末日寒冬/中娅/女妖/饮魔刀等; 排除巨蛇之牙/振奋等误标 shield): 不再提前
	for id := range owned {
		if it := db.Items[id]; it != nil && it.Final && !it.Boots && ownedProtects(id, threatRes, front) {
			return "", 0, ""
		}
	}
	// 避开身上已有互斥装(含小件)及将排在它前面的待买前置项占用的互斥组(否则会被后续互斥过滤删掉)
	groups := activeExclGroups(picked, owned)
	preClaimed := map[string]bool{}
	todoN := 0
	for _, x := range seq {
		it := db.Items[x]
		if owned[x] == 0 && !(it != nil && it.Boots && hasBoots) {
			if todoN < pos {
				// 前置待买项(如 pos=1 时的第一件待买)本身已满足本次保护需求, 不再重复补第二件防装
				if it != nil && it.Final && !it.Boots && (ownedProtects(x, threatRes, front) || defenseFits(x, myDmg, threatRes, front) > 0) {
					return "", 0, ""
				}
				markExclClaimed(x, groups, preClaimed)
			}
			todoN++
		}
	}
	// 候选: 出装序列里的 + 本英雄档位前两档的(遵守用户屏蔽列表)
	best, bestV := "", 0.0
	try := func(id string) {
		it := db.Items[id]
		if !buyable(id) || it.Boots || owned[id] > 0 || banned[id] || exclConflict(id, owned, groups, preClaimed) {
			return
		}
		v := defenseFits(id, myDmg, threatRes, front)
		if v <= 0 {
			return
		}
		v += 0.3 * tierBonus(champ.ITier[id])
		if v > bestV || (v == bestV && id < best) {
			best, bestV = id, v
		}
	}
	for _, id := range seq {
		try(id)
	}
	for id, t := range champ.ITier {
		if t > 0 && t <= 2 {
			try(id)
		}
	}
	if best == "" {
		return "", 0, ""
	}
	return best, pos, why
}

// defenseFits 防御装对不对口: 0 = 不算; 越大越对口
func defenseFits(id, myDmg, threatRes string, front bool) float64 {
	if front { // 前排: 要对口的抗性(不确定时带任一抗性/生命的防御装)
		it := curDB().Items[id]
		if it == nil || !itemMatchesDmg(it, myDmg) || (itemDefShare(id) < 0.5 && !itemIsSelfProtect(id, it)) {
			return 0
		}
		has := map[string]bool{}
		for _, t := range it.Tags {
			has[t] = true
		}
		switch {
		case threatRes != "" && has[threatRes]:
			return 2
		case threatRes == "" && (has["armor"] || has["mr"] || has["hp"]):
			return 1
		}
		return 0
	}
	return survivalItem(id, myDmg, threatRes)
}

// ownedProtects 身上这件成装是不是已经提供了对应的保护(后排: 真正的自保机制或对口抗性; 前排: 对口抗性/不确定时任一抗性)
func ownedProtects(id, threatRes string, front bool) bool {
	it := curDB().Items[id]
	if it == nil {
		return false
	}
	has := map[string]bool{}
	for _, t := range it.Tags {
		has[t] = true
	}
	selfProt := itemOwnedProtectsSelf(id, it)
	switch {
	case threatRes != "":
		return has[threatRes] || (!front && selfProt)
	case front:
		return has["armor"] || has["mr"] || selfProt
	}
	return selfProt || has["armor"] || has["mr"]
}

// coreDmg 我的伤害类型: 先看这套核心装(按已买装备换过路线、转换海克斯换过流派的都在这里), 核心说不清再用英雄数据
func coreDmg(champ *dbChamp, core []string) string {
	nap, nad := 0, 0
	for _, id := range core {
		if it := curDB().Items[id]; it != nil {
			for _, t := range it.Tags {
				switch t {
				case "ap":
					nap++
				case "ad":
					nad++
				}
			}
		}
	}
	switch {
	case nad > nap:
		return "ad"
	case nap > nad:
		return "ap"
	}
	if champ.Dmg == "ad" || champ.Dmg == "ap" {
		return champ.Dmg
	}
	return ""
}

// buyable 商店能买的成装(有合成配方; 海克斯任务送的 22xxxx 这类没有配方, 买不到)
func buyable(id string) bool {
	it := curDB().Items[id]
	return it != nil && it.Final && len(it.From) > 0
}
