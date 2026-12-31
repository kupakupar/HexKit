// reco.go — 推荐引擎: 阵容分析与实时出装/海克斯/符文组装
package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
)

func recoStateJSON() map[string]any {
	sn := session.Snapshot()
	out := map[string]any{
		"phase": sn.Phase, "queueId": sn.QueueID, "gameMode": sn.GameMode,
		"mayhem": sn.Mayhem, "liveOK": sn.LiveOK,
		"myChamp": sn.MyChamp, "ally": briefList(sn.Ally), "enemy": briefList(sn.Enemy),
		"inGame": sn.InGame, "lcuErr": sn.LCUErr,
		"rerolls": sn.Rerolls, "rerollOK": sn.RerollOK, "benchOn": sn.BenchOn,
	}
	meChamp := champByID(sn.MyChamp)
	if meChamp != nil {
		out["me"] = champBrief(sn.MyChamp)
		out["variant"] = sn.VariantOf(meChamp.ID, sn.Mayhem)
	}
	bench := []map[string]any{}
	gapTag, _ := benchCompGap(meChamp, sn.Ally)
	for _, b := range sn.Bench {
		m := champBrief(b.ID)
		bc := champByID(b.ID)
		if better, warn := benchIsBetter(meChamp, bc, sn.Ally, sn.Mayhem); better {
			m["better"] = true
			if warn {
				m["soleTankWarn"] = true
			}
		}
		if benchCompFit(meChamp, bc, gapTag, sn.Ally) {
			m["compFit"] = champFillsGap(bc, gapTag)
		}
		m["priority"] = b.Priority
		bench = append(bench, m)
	}
	out["bench"] = bench
	return out
}

// isSoleFrontline 判断 me 是否为已知 ≥4 人队伍里的唯一前排。
func isSoleFrontline(me *dbChamp, ally []int) bool {
	if me == nil || !isFrontlineChamp(me) {
		return false
	}
	ids := teamIDs(me.ID, ally)
	known, tanks := 0, 0
	for _, id := range ids {
		if c := champByID(id); c != nil {
			known++
			if isFrontlineChamp(c) {
				tanks++
			}
		}
	}
	return known >= 4 && tanks == 1
}

// benchIsBetter 选人阶段板凳是否显著强于手上英雄（LOGIC.md 第 2 节）：
//   - 海克斯模式按国服胜率 CNWR、普通大乱斗按 ARAMWR 比较（差值 >= +1.5pp；无胜率回退 Tier）
//   - 唯一前排保护：若换人会把队里唯一前排换成脆皮，需要至少 +2.5pp 胜率优势才推荐，并附带警告标记
func benchIsBetter(me, bc *dbChamp, ally []int, mayhem bool) (better bool, soleTankWarn bool) {
	if me == nil || bc == nil {
		return false, false
	}
	dropSoleTank := isSoleFrontline(me, ally) && !isFrontlineChamp(bc)
	cut := 0.015
	if dropSoleTank {
		cut = 0.025
	}
	myWR, bWR := 0.0, 0.0
	if mayhem {
		myWR, bWR = me.CNWR, bc.CNWR
	} else {
		myWR, bWR = me.ARAMWR, bc.ARAMWR
	}
	if myWR > 0 && bWR > 0 {
		if bWR-myWR+1e-9 >= cut {
			return true, dropSoleTank
		}
		return false, false
	}
	// 无胜率数据回退 Tier：普通情况高 1 档，换掉唯一前排需高 2 档
	needTierGap := 1
	if dropSoleTank {
		needTierGap = 2
	}
	if bc.Tier > 0 && (me.Tier == 0 || me.Tier-bc.Tier >= needTierGap) {
		return true, dropSoleTank
	}
	return false, false
}

// benchCompGap 选人阶段本队阵容短板(队友至少亮出 3 人、全队 ≥4 人已知时才判定)
func benchCompGap(me *dbChamp, ally []int) (string, string) {
	if me == nil {
		return "", ""
	}
	ids := teamIDs(me.ID, ally)
	var team []*dbChamp
	for _, id := range ids {
		if c := champByID(id); c != nil {
			team = append(team, c)
		}
	}
	if len(team) < 4 {
		return "", ""
	}
	tanks, hasAD, hasAP := 0, false, false
	var sumAP, sumAD float64
	for _, c := range team {
		if isFrontlineChamp(c) {
			tanks++
		}
		if c.Feat.AD >= 0.6 {
			hasAD = true
		}
		if c.Feat.AP >= 0.6 {
			hasAP = true
		}
		sumAP += c.Feat.AP
		sumAD += c.Feat.AD
	}
	if tanks == 0 {
		return "tank", "阵容缺前排"
	}
	n := float64(len(team))
	if sumAP/n >= 0.68 && !hasAD {
		return "ad", "阵容偏法伤、缺物理"
	}
	if sumAD/n >= 0.68 && !hasAP {
		return "ap", "阵容偏物理、缺法伤"
	}
	return "", ""
}

// champFillsGap 判断英雄 bc 能否补上对应的阵容短板
func champFillsGap(c *dbChamp, gapTag string) string {
	if c == nil || gapTag == "" {
		return ""
	}
	switch gapTag {
	case "tank":
		if isFrontlineChamp(c) {
			return "补前排"
		}
	case "ad":
		if c.Feat.AD >= 0.65 {
			return "补物理"
		}
	case "ap":
		if c.Feat.AP >= 0.65 {
			return "补法伤"
		}
	}
	return ""
}

func compGapRank(tag string) int {
	switch tag {
	case "tank":
		return 3
	case "ad", "ap":
		return 2
	}
	return 0
}

// benchCompFit 板凳英雄强度不比手里的低 0.5 个点以上、且换人后能改善阵容短板(不把唯一前排换掉, LOGIC.md 第 2 节)
func benchCompFit(me, bc *dbChamp, gapTag string, ally []int) bool {
	if me == nil || bc == nil || champFillsGap(bc, gapTag) == "" || champFillsGap(me, gapTag) != "" {
		return false
	}
	rest := make([]int, 0, len(ally))
	for _, id := range ally {
		if id != me.ID {
			rest = append(rest, id)
		}
	}
	afterGap, _ := benchCompGap(bc, rest)
	if compGapRank(afterGap) >= compGapRank(gapTag) {
		return false
	}
	if me.CNWR > 0 && bc.CNWR > 0 {
		return bc.CNWR+0.005 >= me.CNWR
	}
	return bc.Tier > 0 && me.Tier > 0 && bc.Tier <= me.Tier
}

func augJSON(id string, a *dbAug, champTier int) map[string]any {
	m := map[string]any{"id": id, "name": a.Name, "rarity": a.Rarity, "gtier": a.Tier, "desc": a.Desc,
		"icon": "/aug/icon?id=" + id, "iconKey": a.IconKey}
	if champTier > 0 {
		m["tier"] = champTier
	}
	return m
}

// ---------- 阵容分析(规则引擎) ----------

// 特征百分位门槛(gendb 里 heal/cc/tank 是 0..1 的英雄间百分位)
const (
	healCut = 0.82
	ccCut   = 0.80
	tankCut = 0.80
)

type compResult struct {
	boost   map[string]float64
	reasons []recoReason
	summary map[string]any
}

func analyzeComp(me *dbChamp, ally, enemy []int) compResult {
	return analyzeCompOpt(me, ally, enemy, false)
}

// analyzeCompOpt skipDmg: 局内已按发育加权算过伤害类型时, 这里不再按英雄平均算一遍
func analyzeCompOpt(me *dbChamp, ally, enemy []int, skipDmg bool) compResult {
	res := compResult{boost: map[string]float64{}, summary: map[string]any{}}
	add := func(kind, text string, w map[string]float64) {
		tags := []string{}
		for t, v := range w {
			res.boost[t] += v
			tags = append(tags, t)
		}
		sort.Strings(tags)
		res.reasons = append(res.reasons, recoReason{Text: text, Kind: kind, Tags: tags})
	}
	var ap, ad, tr float64
	var heal, cc, tank []string
	known := 0
	for _, id := range enemy {
		c := champByID(id)
		if c == nil {
			continue
		}
		known++
		ap += c.Feat.AP
		ad += c.Feat.AD
		tr += c.Feat.True
		if isHealerChamp(c) {
			heal = append(heal, c.Title)
		}
		if c.Feat.CC >= ccCut {
			cc = append(cc, c.Title)
		}
		if isEnemyTankChamp(c) {
			tank = append(tank, c.Title)
		}
	}
	res.summary["known"] = known
	if known > 0 {
		ap, ad, tr = ap/float64(known), ad/float64(known), tr/float64(known)
		res.summary["ap"], res.summary["ad"], res.summary["true"] = round2(ap), round2(ad), round2(tr)
	}
	res.summary["heal"], res.summary["cc"], res.summary["tank"] = heal, cc, tank

	if known >= 2 && !skipDmg {
		if ap >= 0.6 {
			w := math.Min(3, 1.5+(ap-0.6)*6)
			add("comp", fmt.Sprintf("敌方约 %d%% 伤害是法术伤害 → 魔抗收益高", int(ap*100)), map[string]float64{"mr": w, "spellshield": w / 2})
		} else if ad >= 0.6 {
			w := math.Min(3, 1.5+(ad-0.6)*6)
			add("comp", fmt.Sprintf("敌方约 %d%% 伤害是物理伤害 → 护甲收益高", int(ad*100)), map[string]float64{"armor": w})
		}
	}
	if len(heal) > 0 {
		w := 2.0 + 0.8*float64(len(heal)-1)
		add("comp", "敌方 "+strings.Join(heal, "、")+" 回复能力强 → 带一件重伤", map[string]float64{"grievous": w})
	}
	if len(tank) >= 2 {
		add("comp", "敌方 "+strings.Join(tank, "、")+" 很肉 → 穿透/百分比伤害", map[string]float64{"armpen": 1.4, "mpen": 1.4, "pctdmg": 1.8, "onhit": 0.5})
	}
	if len(cc) >= 2 {
		add("comp", "敌方 "+strings.Join(cc, "、")+" 控制多 → 韧性/水银", map[string]float64{"tenacity": 1.6, "spellshield": 0.8})
	}
	if known >= 4 && len(tank) == 0 {
		add("comp", "敌方没有坦克、普遍脆皮 → 穿透/爆发收益高", map[string]float64{"mpen": 0.8, "armpen": 0.8, "crit": 0.4})
	}
	// 我方阵容(去重且排除自己, 统一用 isFrontlineChamp 判定前排)
	allyTank, allyKnown := 0, 0
	meID := 0
	if me != nil {
		meID = me.ID
	}
	seenAlly := map[int]bool{}
	for _, id := range ally {
		if id <= 0 || id == meID || seenAlly[id] {
			continue
		}
		seenAlly[id] = true
		if c := champByID(id); c != nil {
			allyKnown++
			if isFrontlineChamp(c) {
				allyTank++
			}
		}
	}
	res.summary["allyTank"] = allyTank
	if me != nil && allyKnown >= 3 && allyTank == 0 && (me.Class == "fighter" || me.Class == "tank") {
		add("ally", "我方没有前排 → 你得多扛一点(生命/双抗)", map[string]float64{"hp": 1.0, "armor": 0.6, "mr": 0.6})
	}
	return res
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

// ---------- 出装组装 ----------

func tierBonus(t int) float64 {
	switch t {
	case 1:
		return 1.2
	case 2:
		return 0.8
	case 3:
		return 0.4
	case 5:
		return -0.4
	}
	return 0
}

// pickVariant 选流派: 手动选过的优先; 海克斯大乱斗默认用海克斯队列统计的「海克斯实战」,
// 其他模式不用它(除非这个英雄只有它)
func (c *dbChamp) pickVariant(vid string, mayhem bool) *dbVariant {
	vs := c.variantsFor(mayhem)
	for _, v := range vs {
		if v.ID == vid {
			return v
		}
	}
	if len(vs) > 0 {
		return vs[0]
	}
	if len(c.Variants) > 0 {
		return c.Variants[0]
	}
	return nil
}

// variantsFor 当前模式能选的流派(海克斯大乱斗: 海克斯实战排最前; 其他模式: 不含海克斯实战)
func (c *dbChamp) variantsFor(mayhem bool) []*dbVariant {
	var out []*dbVariant
	for _, v := range c.Variants {
		if mayhem && v.Mode == "mayhem" {
			out = append([]*dbVariant{v}, out...)
		} else if v.Mode != "mayhem" {
			out = append(out, v)
		}
	}
	return out
}

func buildResponse(c *dbChamp, vid string, ally, enemy []int, live, mayhem bool) map[string]any {
	db := curDB()
	var liveBoost map[string]float64
	var liveReasons []recoReason
	liveDmg := false
	if live {
		liveBoost, liveReasons, liveDmg = session.LiveBonusAndDmgCopy()
	}
	comp := analyzeCompOpt(c, ally, enemy, liveDmg)
	boost := comp.boost
	reasons := comp.reasons
	if live {
		for t, w := range liveBoost {
			boost[t] += w
		}
		reasons = append(reasons, liveReasons...)
	}

	item := func(id string) map[string]any {
		it := db.Items[id]
		if it == nil {
			return map[string]any{"id": id, "name": "#" + id, "icon": itemIcon(id)}
		}
		m := map[string]any{"id": id, "name": it.Name, "gold": it.Gold, "desc": it.Desc,
			"icon": itemIcon(id), "tags": it.Tags}
		if t := c.ITier[id]; t > 0 {
			m["tier"] = t
		}
		return m
	}
	// 某件装备因为哪条阵容理由被加权
	why := func(id string) (float64, string) {
		it := db.Items[id]
		if it == nil {
			return 0, ""
		}
		best, txt := 0.0, ""
		sum := 0.0
		for _, t := range it.Tags {
			sum += boost[t]
			if boost[t] > best {
				best = boost[t]
				for _, r := range reasons {
					for _, rt := range r.Tags {
						if rt == t {
							txt = r.Text
						}
					}
				}
			}
		}
		return sum, txt
	}

	v := c.pickVariant(vid, mayhem)
	out := map[string]any{
		"champ": map[string]any{"id": c.ID, "name": c.Name, "title": c.Title, "key": c.Key,
			"class": c.Class, "dmg": c.Dmg, "tier": c.Tier, "aramWr": c.ARAMWR, "aramGames": c.ARAMGames,
			"icon": champIcon(c), "feat": c.Feat},
		"reasons": reasons,
		"comp":    comp.summary,
		"enemy":   briefList(enemy),
		"ally":    briefList(ally),
		"meta": map[string]any{"patch": db.Patch, "ddragon": db.DDragon, "generated": db.Generated,
			"statsDate": db.StatsDate},
	}
	vs := []map[string]any{}
	for _, x := range c.variantsFor(mayhem) {
		vs = append(vs, map[string]any{"id": x.ID, "name": x.Name, "tags": x.Tags, "mode": x.Mode, "games": x.Games,
			"pr": x.PR, "wr": x.WR})
	}
	out["variants"] = vs
	out["augs"] = champAugs(c)
	if v == nil {
		return out
	}
	out["variant"] = v.ID

	// 核心三件(最多 3 套)
	core := []map[string]any{}
	coreSet := map[string]bool{}
	for i, row := range v.Core {
		items := []map[string]any{}
		for _, id := range row.IDs {
			items = append(items, item(id))
			if i == 0 {
				coreSet[id] = true
			}
		}
		core = append(core, map[string]any{"items": items, "games": row.Games, "wr": row.WR, "pr": row.PR})
	}
	out["core"] = core
	next := []map[string]any{}
	for _, row := range v.Next {
		m := item(row.IDs[0])
		m["games"], m["wr"] = row.Games, row.WR
		next = append(next, m)
	}
	out["next"] = next

	// 情境装: 出场率 + 本英雄海克斯大乱斗装备 tier + 阵容加权
	coreOwned := make(map[string]int, len(coreSet))
	for id := range coreSet {
		coreOwned[id] = 1
	}
	coreExcl := activeExclGroups(nil, coreOwned)
	maxPR := 0.0
	for _, row := range v.Situ {
		maxPR = math.Max(maxPR, row.PR)
	}
	type scored struct {
		m     map[string]any
		score float64
	}
	var situ []scored
	seen := map[string]bool{}
	for _, row := range v.Situ {
		id := row.IDs[0]
		if coreSet[id] || seen[id] || exclBlockedByOwned(id, coreOwned, coreExcl) {
			continue
		}
		seen[id] = true
		m := item(id)
		b, txt := why(id)
		s := 0.0
		if maxPR > 0 {
			s = 2.5 * row.PR / maxPR
		}
		s += tierBonus(c.ITier[id]) + b
		m["pr"] = row.PR
		if b >= 1 && txt != "" {
			m["why"] = txt
		}
		situ = append(situ, scored{m, s})
	}
	// 反制装: 某条阵容理由很强但榜单里没有对应装备 → 从本英雄的海克斯大乱斗装备池里补一件(按己方伤害类型过滤, 限 T1~T3)
	var coreIDs []string
	if len(v.Core) > 0 {
		coreIDs = v.Core[0].IDs
	}
	myDmg := coreDmg(c, coreIDs)
	btags := make([]string, 0, len(boost))
	for t := range boost {
		btags = append(btags, t)
	}
	sort.Strings(btags)
	for _, t := range btags {
		if boost[t] < 1.5 || t == "hp" {
			continue
		}
		if (myDmg == "ad" && t == "mpen") || (myDmg == "ap" && t == "armpen") {
			continue
		}
		has := false
		for _, s := range situ {
			tags, _ := s.m["tags"].([]string)
			for _, tg := range tags {
				if tg == t {
					has = true
				}
			}
		}
		for id := range coreSet {
			if it := db.Items[id]; it != nil {
				for _, tg := range it.Tags {
					if tg == t {
						has = true
					}
				}
			}
		}
		if has {
			continue
		}
		bestID, bestT := "", 9
		for id, tier := range c.ITier {
			it := db.Items[id]
			if it == nil || !buyable(id) || it.Boots || seen[id] || coreSet[id] || tier <= 0 || tier > 3 ||
				!itemMatchesDmg(it, myDmg) || exclBlockedByOwned(id, coreOwned, coreExcl) {
				continue
			}
			if t == "shield" && !itemHasRealShield(id, it) {
				continue
			}
			for _, tg := range it.Tags {
				if tg == t && (tier < bestT || (tier == bestT && id < bestID)) {
					bestID, bestT = id, tier
				}
			}
		}
		if bestID != "" {
			seen[bestID] = true
			m := item(bestID)
			b, txt := why(bestID)
			m["why"] = txt
			m["counter"] = true
			situ = append(situ, scored{m, 1.0 + tierBonus(bestT) + b})
		}
	}
	sort.SliceStable(situ, func(a, b int) bool { return situ[a].score > situ[b].score })
	situOut := []map[string]any{}
	for i, s := range situ {
		if i >= 12 {
			break
		}
		situOut = append(situOut, s.m)
	}
	out["situ"] = situOut

	// 鞋: 数据里的鞋 + 阵容加权(水银/铁板)
	type bootS struct {
		m map[string]any
		s float64
	}
	var boots []bootS
	bseen := map[string]bool{}
	for _, row := range v.Boots {
		id := row.IDs[0]
		m := item(id)
		b, txt := why(id)
		m["pr"] = row.PR
		if b >= 1.2 && txt != "" {
			m["why"] = txt
		}
		bseen[id] = true
		boots = append(boots, bootS{m, row.PR*3 + b*0.5})
	}
	for _, id := range []string{"3111", "3047"} { // 水银 / 铁板: 阵容需要时补进来
		if bseen[id] || db.Items[id] == nil {
			continue
		}
		if b, txt := why(id); b >= 1.5 {
			m := item(id)
			m["why"], m["counter"] = txt, true
			boots = append(boots, bootS{m, b * 0.5})
		}
	}
	sort.SliceStable(boots, func(a, b int) bool { return boots[a].s > boots[b].s })
	bootsOut := []map[string]any{}
	for _, b := range boots {
		bootsOut = append(bootsOut, b.m)
	}
	out["boots"] = bootsOut

	// 出门装
	start := []map[string]any{}
	for _, row := range v.Start {
		items := []map[string]any{}
		for _, id := range row.IDs {
			items = append(items, item(id))
		}
		start = append(start, map[string]any{"items": items, "pr": row.PR, "wr": row.WR})
	}
	out["start"] = start

	// 召唤师技能
	spells := []map[string]any{}
	for _, row := range v.Spells {
		sp := []map[string]any{}
		for _, sid := range row.IDs {
			s := db.Spells[sid]
			if s == nil {
				continue
			}
			sp = append(sp, map[string]any{"id": sid, "name": s.Name,
				"icon": ddURL(db.DDragon + "/img/spell/" + s.Image)})
		}
		spells = append(spells, map[string]any{"spells": sp, "pr": row.PR, "wr": row.WR, "games": row.Games})
	}
	out["spells"] = spells

	// 技能加点
	if v.Skills != nil && len(v.Skills.Order) > 0 {
		out["skills"] = map[string]any{"order": v.Skills.Order, "priority": skillPriority(v.Skills.Order),
			"games": v.Skills.Games, "wr": v.Skills.WR}
	}

	// 符文
	if rn := v.Runes; rn != nil {
		rj := func(id int) map[string]any {
			r := db.Runes[strconv.Itoa(id)]
			if r == nil {
				return map[string]any{"id": id, "name": "#" + strconv.Itoa(id)}
			}
			return map[string]any{"id": id, "name": r.Name, "icon": runeIcon(r), "desc": r.Desc}
		}
		sj := func(id int) map[string]any {
			s := db.Styles[strconv.Itoa(id)]
			if s == nil {
				return map[string]any{"id": id}
			}
			return map[string]any{"id": id, "name": s.Name, "icon": runeIcon(s)}
		}
		list := func(ids []int) []map[string]any {
			o := []map[string]any{}
			for _, id := range ids {
				o = append(o, rj(id))
			}
			return o
		}
		out["runes"] = map[string]any{"primary": sj(rn.Primary), "keystone": rj(rn.Keystone),
			"perks": list(rn.Perks), "secondary": sj(rn.Secondary), "sperks": list(rn.SPerks),
			"shards": list(rn.Shards), "pr": rn.PR, "wr": rn.WR}
	}
	return out
}

// skillPriority 由加点顺序推出主升顺序, 如 "Q > E > W"
func skillPriority(order []int) string {
	var s []string
	for _, k := range skillRank(order) {
		s = append(s, []string{"Q", "W", "E", "R"}[k])
	}
	return strings.Join(s, " > ")
}

// skillRank 加点顺序里基础技能的主次(0=Q 1=W 2=E; R 点了 3 次以上 = 没有大招的英雄(乌迪尔), R 也算基础技能 3):
// 先点满(5 级)的排前; 顺序不到 18 级、还没点满的按点数多少, 再按谁先点
func skillRank(order []int) []int {
	var cnt, full [4]int // full: 点满时是第几个技能点(没点满 = 0)
	first := [4]int{99, 99, 99, 99}
	for i, k := range order {
		if k < 1 || k > 4 {
			continue
		}
		cnt[k-1]++
		if first[k-1] == 99 {
			first[k-1] = i
		}
		if cnt[k-1] == 5 {
			full[k-1] = i + 1
		}
	}
	ks := []int{0, 1, 2}
	if cnt[3] > 3 {
		ks = append(ks, 3)
	}
	sort.SliceStable(ks, func(a, b int) bool {
		x, y := ks[a], ks[b]
		switch {
		case full[x] > 0 && full[y] > 0:
			return full[x] < full[y]
		case full[x] > 0 || full[y] > 0:
			return full[x] > 0
		case cnt[x] != cnt[y]:
			return cnt[x] > cnt[y]
		}
		return first[x] < first[y]
	})
	return ks
}

// champAugs 本英雄的海克斯 tier 表(按稀有度分组, tier 升序, 同 tier 按全局 tier)
func champAugs(c *dbChamp) map[string]any {
	db := curDB()
	groups := map[string][]map[string]any{"prismatic": {}, "gold": {}, "silver": {}}
	for id, t := range c.Aug {
		a := db.Augments[id]
		if a == nil {
			continue
		}
		groups[a.Rarity] = append(groups[a.Rarity], augJSON(id, a, t))
	}
	for _, g := range groups {
		sort.Slice(g, func(x, y int) bool {
			tx, ty := g[x]["tier"].(int), g[y]["tier"].(int)
			if tx != ty {
				return tx < ty
			}
			gx, gy := g[x]["gtier"].(int), g[y]["gtier"].(int)
			if gx == 0 {
				gx = 9
			}
			if gy == 0 {
				gy = 9
			}
			if gx != gy {
				return gx < gy
			}
			return g[x]["id"].(string) < g[y]["id"].(string)
		})
	}
	out := map[string]any{}
	for k, v := range groups {
		out[k] = v
	}
	return out
}
