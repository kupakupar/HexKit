// itemplan.go — 局内实时出装: 识别已有装备 → 接下来买什么 → 还差多少钱
//
// 数据: liveclientdata 的自己装备/金币(live.go 每秒更新) + 推荐库流派(海克斯大乱斗默认用海克斯队列
// 统计的「海克斯实战」, 否则极地大乱斗统计) + 阵容加权(能拿到敌方阵容时) + 本英雄海克斯大乱斗装备 tier。
//
// 钱够买好几件时按推荐顺序往下累计: 前面几件都标「可以买」, 第一件买不起的写还差多少(已扣掉前面的花费),
// 已有的小件按顺序只抵扣一次。
package main

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

type planRow struct {
	ID     string
	State  string // owned 已有 / next 下一件 / later 之后
	Cost   int    // 待买: 扣掉已有小件后的价格(小件按推荐顺序分配, 只抵扣一次)
	Afford bool   // 待买: 按顺序买下来, 现在的钱也够得着这一件
	Short  int    // 第一件买不起的: 买完前面能买的之后还差多少
	Full   bool   // 第一件买不起的: 钱够但背包 6 格满了(它用不上身上的小件腾格子)
	Buy    string // 第一件买不起的: 现在的钱能先买的它的配件(价值最大的那个; 大乱斗只能回家/阵亡时买, 有钱就先买小件)
	BuyAt  int    // 买这个配件现在要花多少(扣掉身上能用上的小件)
	Why    string
}

type itemPlan struct {
	Champ       *dbChamp
	Src         string // 出装数据来源(标题下的小字)
	Rows        []planRow
	Gold        int
	Live        bool // 有局内装备数据(认出了自己且数据新鲜)
	Mayhem      bool
	Picked      []string
	Note        string
	Adjust      []string // 按已选海克斯做的调整(出装窗口里列出来)
	Dir         string   // 按身上的装备换了核心时的说明(itemplan_dir.go)
	Style       string   // 出装风格和依据(style.go)
	StyleNote   string   // 风格带来的调整(稳健时提前的防御装)
	Band        string   // 本局乐队(headliner.go): 名字 + 一句话规则
	BandTip     string   // 乐队带来的具体建议(bandadvice.go): 五杀乐队强化哪个技能、心之钢贴纸怎么选…
	Warn        string   // 推荐库落后游戏版本(dbfresh.go)
	GrievousNow string   // 800 金便宜重伤小件先挂提醒(LOGIC.md 第 5 节, 不挤占核心三件)
	ThreatNote  string   // 1 行局势摘要(敌方伤害占比 / 最肥威胁 / 队友重伤, 供左侧覆层显示)
	// 开局还没买任何东西: 出门装(海克斯实战统计第一名组合)
	Start     [][2]string
	StartCost int
	StartPR   float64
}

// 出门装里常见、但不在装备库(只收成装和合成材料)里的消耗品
var consumables = map[string]struct {
	name string
	gold int
}{"2003": {"生命药水", 50}, "2031": {"复用型药水", 150}, "2010": {"饼干", 50}, "2033": {"腐败药水", 500}, "2055": {"控制守卫", 75}}

func itemName(id string) string {
	if it := curDB().Items[id]; it != nil {
		return it.Name
	}
	if c, ok := consumables[id]; ok {
		return c.name
	}
	return id
}

func itemGold(id string) int {
	if it := curDB().Items[id]; it != nil {
		return it.Gold
	}
	return consumables[id].gold
}

// startCombo 出门装组合(第一名): 去重后的 [id, 件数], 总价
func startCombo(v *dbVariant) ([][2]string, int) {
	if v == nil || len(v.Start) == 0 {
		return nil, 0
	}
	var out [][2]string
	idx := map[string]int{}
	cost := 0
	for _, id := range v.Start[0].IDs {
		cost += itemGold(id)
		if i, ok := idx[id]; ok {
			n, _ := strconv.Atoi(out[i][1])
			out[i][1] = strconv.Itoa(n + 1)
			continue
		}
		idx[id] = len(out)
		out = append(out, [2]string{id, "1"})
	}
	return out, cost
}

func itemTierOf(c *dbChamp, id string) int {
	if t := c.ITier[id]; t > 0 {
		return t
	}
	return 4
}

// computeItemPlan 根据当前局内状态算出装备推荐(没在局内或没选英雄返回 nil)
func computeItemPlan() *itemPlan {
	db := curDB()
	if db == nil {
		return nil
	}
	sn := session.Snapshot()
	champ := champByID(sn.MyChamp)
	mayhem := sn.Mayhem
	vid := ""
	if champ != nil {
		vid = sn.VariantOf(champ.ID, mayhem)
	}
	raw := sn.MyItems
	gold := sn.MyGold
	fresh := sn.LiveOK && time.Since(sn.LiveAt) < 6*time.Second
	live := fresh && sn.MyItemsOK
	seenMe := sn.MyItemsOK // 认出过自己(断线时沿用上次的装备)
	ally, enemy := sn.Ally, sn.Enemy
	liveBoost := sn.LiveBoost
	if liveBoost == nil {
		liveBoost = map[string]float64{}
	}
	liveReasons := sn.LiveReasons
	liveDmg := sn.LiveDmg // 和 liveBoost 一起设、一起清
	myDeaths, avgDeaths, gameTime := sn.MyDeaths, sn.AvgDeaths, sn.GameTime
	var threat *liveThreat
	if sn.LiveThreat != nil && fresh {
		threat = sn.LiveThreat
	}
	picked := sn.AugPicked
	level, abil := sn.MyLevel, sn.MyAbil
	if !fresh {
		level, abil = 0, [4]string{}
	}
	if champ == nil {
		return nil
	}
	prefs := getChampPrefs(champ.ID)
	banned := make(map[string]bool, len(prefs.BanItems))
	for _, id := range prefs.BanItems {
		banned[id] = true
	}
	lockVariant := false
	if prefs.LockVariant != "" {
		for _, candV := range champ.variantsFor(mayhem) {
			if candV.ID == prefs.LockVariant {
				vid = prefs.LockVariant
				lockVariant = true
				break
			}
		}
	}
	v := champ.pickVariant(vid, mayhem)
	if v == nil {
		return nil
	}
	if !seenMe {
		raw = nil // 没认出自己: 装备列表不可信, 只显示推荐顺序
	}
	// 已选里有物理转魔法/魔法转物理: 先决定流派(方向相反且玩家没手动选过/锁定流派时换)
	var conv augAdjust
	if mayhem {
		conv.convert, conv.convBy = augConvertOf(picked)
		v = conv.applyConvert(champ, v, vid != "" || lockVariant, mayhem)
	}
	plan := &itemPlan{Champ: champ, Gold: int(gold), Live: live, Mayhem: mayhem, Picked: picked, ThreatNote: formatThreatNote(threat)}
	if len(raw) == 0 { // 身上一件都没有 = 刚开局: 先给出门装
		plan.Start, plan.StartCost = startCombo(v)
		if len(v.Start) > 0 {
			plan.StartPR = v.Start[0].PR
		}
	}
	hasMayhem := false
	for _, x := range champ.Variants {
		hasMayhem = hasMayhem || x.Mode == "mayhem"
	}
	switch {
	case v.Mode == "mayhem":
		plan.Src = "海克斯实战统计" + carriedPatch(v) // 新版本样本不够时沿用的上个版本, 标出版本
	case mayhem && hasMayhem:
		plan.Src = "极地大乱斗统计 · " + v.Name
	case mayhem:
		plan.Src = "极地大乱斗统计(海克斯样本不足)"
	default:
		plan.Src = "极地大乱斗统计"
	}

	comp := analyzeCompOpt(champ, ally, enemy, liveDmg)
	boost := comp.boost
	for k, w := range liveBoost {
		boost[k] += w
	}
	// 出装风格(style.go): 局势带来的防御/保命加权, 稳健放大、激进减弱(重伤/穿透这类不动)
	// 只改软排序; 「阵容强烈需要 → 强插一件」的门槛用风格前的原始加权(会躲技能也挡不住普攻和指向技能)
	if !live {
		myDeaths = 0 // 局内数据不新鲜/没认出自己时不按本局阵亡修正
	}
	rho, styleWhy := buildStyleFor(champ, myDeaths, avgDeaths, gameTime)
	plan.Style = styleWhy
	if mayhem {
		plan.Warn = dbStaleNote(true)
	}
	forceBoost := make(map[string]float64, len(boost))
	for k, w := range boost {
		forceBoost[k] = w
	}
	for _, t := range []string{"hp", "armor", "mr", "shield", "spellshield", "stasis", "tenacity"} {
		if boost[t] > 0 {
			boost[t] *= 1 - 0.4*rho
		}
	}
	reasons := append(comp.reasons, liveReasons...)
	whyOf := func(id string) string {
		it := db.Items[id]
		if it == nil {
			return ""
		}
		best, txt := 0.0, ""
		for _, t := range it.Tags {
			if boost[t] > best {
				for _, r := range reasons {
					for _, rt := range r.Tags {
						if rt == t {
							best, txt = boost[t], r.Text
						}
					}
				}
			}
		}
		if best < 1 {
			return ""
		}
		// 理由太长: 只留箭头后面的结论
		if i := strings.Index(txt, "→"); i >= 0 {
			txt = strings.TrimSpace(txt[i+len("→"):])
		}
		return txt
	}

	// 已有装备(变体归到规范 id)
	owned := map[string]int{}
	var ownedOrder []string
	for _, r := range raw {
		id := strconv.Itoa(r)
		it := db.Items[id]
		if it == nil {
			continue
		}
		if it.Canon != "" {
			id = it.Canon
			if db.Items[id] == nil {
				continue
			}
		}
		if owned[id] == 0 {
			ownedOrder = append(ownedOrder, id)
		}
		owned[id]++
	}
	isFinal := func(id string) bool { it := db.Items[id]; return it != nil && it.Final }
	isBoots := func(id string) bool { it := db.Items[id]; return it != nil && it.Boots }
	hasBoots := false
	for id := range owned {
		if isFinal(id) && isBoots(id) {
			hasBoots = true
		}
	}

	// 出装方向跟着身上的装备走(itemplan_dir.go): 核心三件挑和已有装备最贴近的那一套, 情境装按已有成装的属性方向加分。
	// 物理转魔法/魔法转物理已经定了流派、或用户偏好锁定流派时不再换流派
	dir := buildDirectionOpt(champ, mayhem, v, vid != "", lockVariant, owned, rho, picked)
	if conv.convert != "" { // 转换海克斯已经定了方向: 不按已有装备换核心, 也不按它们的属性方向加减分(卢登 + 魔法转物理时别把物理装降权)
		dir = buildDir{v: v}
		if len(v.Core) > 0 {
			dir.core = v.Core[0].IDs
		}
	}
	core := dir.core
	if dir.v != v {
		v = dir.v
		switch {
		case v.Mode == "mayhem":
			plan.Src = "海克斯实战统计" + carriedPatch(v)
		default:
			plan.Src = "极地大乱斗统计 · " + v.Name
		}
	}
	// 乐队建议按最终流派写(五杀乐队要用这套出装的加点顺序)
	if b := headlinerInfo(headlinerNow()); b != nil && mayhem {
		plan.Band = "本局乐队 " + b.Title + ": " + b.Short
		plan.BandTip = bandAdvice(b.ID, v, level, abil)
	}
	// 目标顺序: 核心三件 → 第四件 → 情境装(出场率 + 本英雄 tier + 阵容加权)
	var seq []string
	inSeq := map[string]bool{}
	add := func(id string) {
		if !inSeq[id] && isFinal(id) {
			inSeq[id] = true
			seq = append(seq, id)
		}
	}
	for _, id := range core {
		add(id)
	}
	seqHasBoots := false
	for _, id := range seq {
		seqHasBoots = seqHasBoots || isBoots(id)
	}
	if !seqHasBoots && len(v.Boots) > 0 && len(v.Boots[0].IDs) > 0 {
		b := v.Boots[0].IDs[0]
		if dir.boots != "" && conv.convert == "" {
			b = dir.boots
		}
		if prefs.PrefBoot != "" && isFinal(prefs.PrefBoot) && isBoots(prefs.PrefBoot) {
			b = prefs.PrefBoot
		}
		if isFinal(b) {
			at := min(1, len(seq))
			seq = append(seq[:at], append([]string{b}, seq[at:]...)...)
			inSeq[b] = true
		}
	}
	nexts := v.Next
	if dir.minor && dir.alt != nil && dir.alt != v && conv.convert == "" {
		// 小众方向: 默认流派的「第四件」是按主流出法统计的(法强卡莎时它推破败/电刃), 先用和这套核心最像的流派的
		nexts = append(append([]statRow(nil), dir.alt.Next...), v.Next...)
	}
	for _, r := range nexts {
		if len(r.IDs) > 0 && (!banned[r.IDs[0]] || owned[r.IDs[0]] > 0) && dir.styleBonus(r.IDs[0]) > -1 { // 和已定的纯法强/纯攻击方向相反的不排在这里(情境装里降权后再说)
			add(r.IDs[0])
		}
	}
	type sc struct {
		id string
		s  float64
	}
	maxPR := 0.0
	for _, r := range v.Situ {
		maxPR = math.Max(maxPR, r.PR)
	}
	var adj augAdjust
	if mayhem && len(picked) > 0 {
		adj = computeAugAdjust(champ, picked, seq, owned)
	}
	plan.Adjust = append(conv.notes, adj.notes...)
	if conv.convert == "" {
		plan.Dir = dir.note
	}
	// 情境装候选: 本流派的; 按已有装备定了方向时, 再加上和这套核心最像的那个极地大乱斗流派的(热度打 6 折)
	// —— 海克斯实战统计混着各种出法, 走小众方向(比如法强卡莎)时它的情境装榜单里几乎没有这个方向的装备
	type situCand struct {
		id string
		pr float64 // 相对热度 0~1
	}
	var cands []situCand
	seenSitu := map[string]bool{}
	for _, r := range v.Situ {
		if len(r.IDs) > 0 && !seenSitu[r.IDs[0]] {
			seenSitu[r.IDs[0]] = true
			pr := 0.0
			if maxPR > 0 {
				pr = r.PR / maxPR
			}
			cands = append(cands, situCand{r.IDs[0], pr})
		}
	}
	if alt := dir.alt; alt != nil && alt != v && conv.convert == "" {
		altMax := 0.0
		for _, r := range alt.Situ {
			altMax = math.Max(altMax, r.PR)
		}
		for _, r := range alt.Situ {
			if len(r.IDs) > 0 && !seenSitu[r.IDs[0]] && altMax > 0 {
				seenSitu[r.IDs[0]] = true
				cands = append(cands, situCand{r.IDs[0], 0.6 * r.PR / altMax})
			}
		}
	}
	var situ []sc
	for _, r := range cands {
		id := r.id
		if banned[id] && owned[id] == 0 {
			continue
		}
		// 装备档位(iesdev)只在热度相近时决胜: 体检显示它和实战装备胜率对不上, 不能压过热度
		s := 0.25*tierBonus(champ.ITier[id]) + dir.styleBonus(id) + 2.5*r.pr // 和已有成装同一方向的加分(0~约 1)
		s -= 1.6 * rho * (itemDefShare(id) - 0.5)                            // 风格: 稳健偏防御装, 激进偏输出装(±0.8)
		if it := db.Items[id]; it != nil {
			for _, t := range it.Tags {
				if t == "shield" && !itemHasRealShield(id, it) {
					continue // 剔除破盾装/振奋盔甲/软辅误标 shield 吃到的保命加权
				}
				s += boost[t] + adj.soft[t] // 海克斯的加权只影响排序, 不进 boost(不触发强插)
			}
		}
		situ = append(situ, sc{id, s})
	}
	sort.SliceStable(situ, func(a, b int) bool { return situ[a].s > situ[b].s })
	// 过滤商店互斥装备: 核心或身上已有同互斥组装备/小件时, 后续不能买的反制装不再占坑
	seq = filterExclSeq(seq, owned, picked)
	inSeq = make(map[string]bool, len(seq))
	for _, id := range seq {
		inSeq[id] = true
	}
	// 阵容强烈需要但榜单没有的反制装, 插到核心之后(按己方伤害类型过滤, 限本英雄流派池或 ITier <= 3, 不强插跨系/冷门 T4-T5 装备)
	myDmg := coreDmg(champ, core)
	inChampPool := map[string]bool{}
	for id := range seenSitu {
		inChampPool[id] = true
	}
	for _, vv := range champ.Variants {
		for _, rows := range [][]statRow{vv.Core, vv.Next, vv.Situ} {
			for _, row := range rows {
				for _, id := range row.IDs {
					inChampPool[id] = true
				}
			}
		}
	}
	btags := make([]string, 0, len(forceBoost))
	for t := range forceBoost {
		btags = append(btags, t)
	}
	sort.Strings(btags)
	for _, t := range btags {
		if forceBoost[t] < 1.5 || t == "hp" {
			continue
		}
		if (myDmg == "ad" && t == "mpen") || (myDmg == "ap" && t == "armpen") {
			continue
		}
		covered := false
		for _, id := range seq[:min(len(seq), 6)] {
			for _, tg := range db.Items[id].Tags {
				covered = covered || tg == t
			}
		}
		if covered {
			continue
		}
		bestID, bestT := "", 9
		for id, tier := range champ.ITier {
			if it := db.Items[id]; it != nil && buyable(id) && !it.Boots && !inSeq[id] && !banned[id] &&
				itemMatchesDmg(it, myDmg) && (inChampPool[id] || (tier > 0 && tier <= 3)) &&
				canAddExcl(id, seq, owned, picked) {
				if t == "shield" && !itemHasRealShield(id, it) {
					continue
				}
				for _, tg := range it.Tags {
					if tg == t && (tier < bestT || (tier == bestT && id < bestID)) {
						bestID, bestT = id, tier
					}
				}
			}
		}
		if bestID != "" {
			at := min(3, len(seq))
			seq = append(seq[:at], append([]string{bestID}, seq[at:]...)...)
			inSeq[bestID] = true
		}
	}
	for _, s := range situ {
		add(s.id)
	}
	// 已选海克斯: 送了鞋就不买鞋; 点名的装备提到最前面(已有的在下面会跳过)
	if adj.noBoots {
		hasBoots = true
	}
	if len(adj.front) > 0 {
		front := map[string]bool{}
		var ns []string
		for _, id := range adj.front {
			if db.Items[id] != nil && !front[id] {
				front[id] = true
				ns = append(ns, id)
				inSeq[id] = true
			}
		}
		for _, id := range seq {
			if !front[id] {
				ns = append(ns, id)
			}
		}
		seq = ns
	}
	seq = filterExclSeq(seq, owned, picked)
	inSeq = make(map[string]bool, len(seq))
	for _, id := range seq {
		inSeq[id] = true
	}

	// 针对装要不要提前、提到第几件: 威胁 × 你的脆弱度, 按风格定门槛(itemplan_threat.go, LOGIC.md 第 5 节)
	urgentWhy := map[string]string{}
	if id, pos, why := urgentDefenseOpt(champ, core, rho, threat, owned, seq, forceBoost, picked, hasBoots, banned); id != "" {
		var todoIdx []int
		for i, x := range seq {
			if owned[x] == 0 && !(isBoots(x) && hasBoots) {
				todoIdx = append(todoIdx, i)
			}
		}
		at := len(seq)
		if pos < len(todoIdx) {
			at = todoIdx[pos]
		}
		ns := make([]string, 0, len(seq)+1)
		for i, x := range seq {
			if i == at {
				ns = append(ns, id)
			}
			if x != id {
				ns = append(ns, x)
			}
		}
		if at == len(seq) {
			ns = append(ns, id)
		}
		seq = filterExclSeq(ns, owned, picked)
		inSeq = make(map[string]bool, len(seq))
		for _, x := range seq {
			inSeq[x] = true
		}
		if inSeq[id] {
			urgentWhy[id] = why
			plan.StyleNote = itemName(id) + map[int]string{0: " 提到下一件", 1: " 提到第二件"}[pos]
		}
	}

	// 已有成装(按计划顺序, 计划外的排后面)
	var ownedFinals []string
	for _, id := range seq {
		if owned[id] > 0 {
			ownedFinals = append(ownedFinals, id)
		}
	}
	for _, id := range ownedOrder {
		if isFinal(id) && !inSeq[id] {
			ownedFinals = append(ownedFinals, id)
		}
	}
	nFinal := 0 // 成装件数(同一件买了两件算两件)
	for _, id := range ownedFinals {
		for k := 0; k < owned[id]; k++ {
			plan.Rows = append(plan.Rows, planRow{ID: id, State: "owned"})
			nFinal++
		}
	}
	// 待买: 按推荐顺序累计花钱和背包格, 已有小件按顺序分配(每个只抵扣一次, 用掉的腾出格子)
	pool := componentPool(owned)
	budget := gold
	slots := len(raw) // 已占的背包格(live.go 只给 0..5 格)
	blocked := !live
	left := 6 - nFinal
	for _, id := range seq {
		if left <= 0 {
			break
		}
		if owned[id] > 0 || (isBoots(id) && hasBoots) {
			continue
		}
		var poolBefore map[string]int // 配件提示用(只有第一件买不起时用得到)
		if !blocked && live {
			poolBefore = make(map[string]int, len(pool))
			for k, n := range pool {
				poolBefore[k] = n
			}
		}
		cost, used := payCost(id, pool)
		row := planRow{ID: id, State: "later", Cost: cost}
		if len(plan.Rows) == nFinal { // 第一件没买的 = 下一件
			row.State = "next"
			row.Why = whyOf(id)
			if w := dir.why[id]; w != "" && row.Why == "" {
				row.Why = w
			}
			if w := urgentWhy[id]; w != "" {
				row.Why = w
			}
			if w := adj.why[id]; w != "" {
				row.Why = w
			}
		}
		if !blocked {
			switch {
			case budget < float64(cost):
				row.Short = int(math.Ceil(float64(cost) - budget))
				blocked = true
				if poolBefore != nil { // 6 格满时若二级配件会消耗身上小件(slots+1-used<=6), 同样可先合成配件
					row.Buy, row.BuyAt = buyNowFit(id, poolBefore, budget, slots, owned, picked)
				}
			case slots+1-used > 6:
				row.Full = true
				blocked = true
			default:
				row.Afford = true
				budget -= float64(cost)
				slots += 1 - used
			}
		}
		plan.Rows = append(plan.Rows, row)
		left--
	}
	// 800 金便宜重伤小件先挂提醒(LOGIC.md 第 5 节): 对面强回复、队友无重伤、身上无重伤小件/成装、下一件不带重伤、且背包有空格
	if forceBoost["grievous"] >= 1.5 && (threat == nil || !threat.AllyGrievous) && len(raw) < 6 {
		haveGriev := false
		for id := range owned {
			if it := db.Items[id]; it != nil && hasTag(it.Tags, "grievous") {
				haveGriev = true
				break
			}
		}
		nextIsGriev := false
		if nFinal < len(plan.Rows) {
			if it := db.Items[plan.Rows[nFinal].ID]; it != nil && hasTag(it.Tags, "grievous") {
				nextIsGriev = true
			}
		}
		if !haveGriev && !nextIsGriev {
			gID := "3123" // 死刑宣告(800)
			switch {
			case champ.Class == "tank":
				gID = "3076" // 棘刺背心(800)
			case myDmg == "ap":
				gID = "3916" // 湮灭宝珠(800)
			}
			if db.Items[gID] != nil {
				cost := itemGold(gID)
				if live && gold >= float64(cost) {
					plan.GrievousNow = "对面回复强, 可先花 " + itoa(cost) + " 金挂【" + itemName(gID) + "】(重伤)"
				} else {
					plan.GrievousNow = "对面回复强, 攒够 " + itoa(cost) + " 金可先挂【" + itemName(gID) + "】(重伤)"
				}
			}
		}
	}
	// 满装替换建议已去掉: 装备档位和实战装备胜率对不上(db_report), 没有证据支撑「现在该卖掉它」
	switch {
	case live:
	case seenMe:
		plan.Note = "局内数据中断, 显示上次的装备"
	case fresh:
		plan.Note = "局内数据里没认出自己, 只显示推荐顺序"
	default:
		plan.Note = "等待局内数据…"
	}
	return plan
}

// formatThreatNote 由新鲜 liveThreat 生成 1 行局势摘要(供左侧覆层直显, 无显著信息返回空串)
func formatThreatNote(th *liveThreat) string {
	if th == nil {
		return ""
	}
	var parts []string
	switch {
	case th.AP >= 0.6:
		parts = append(parts, "法伤 "+itoa(int(th.AP*100))+"%")
	case th.AD >= 0.6:
		parts = append(parts, "物伤 "+itoa(int(th.AD*100))+"%")
	case th.AP+th.AD > 0.5:
		parts = append(parts, "混伤")
	}
	if th.Name != "" && th.Ratio >= 1.3 && th.Kills >= 4 {
		parts = append(parts, "最肥 "+th.Name+"("+th.KDA+")")
	}
	if th.Healers > 0 && th.AllyGrievous {
		parts = append(parts, "队友已有重伤")
	} else if th.Healers >= 2 || th.EnemyHeal >= 3 {
		parts = append(parts, "对面强回复")
	}
	if len(parts) == 0 {
		return ""
	}
	return "局势: " + strings.Join(parts, " · ")
}

// buyNow 买不起 id 时, 现在的钱能先买的它的配件(兼容旧签名, 按有空位算)
func buyNow(id string, pool map[string]int, budget float64) (string, int) {
	return buyNowFit(id, pool, budget, 0, nil, nil)
}

// buyNowFit 买不起 id 时, 现在的钱和背包格能先买的它的配件: 配方树里身上还没有的配件中, 现在付得起(扣掉身上能用上的小件)、
// 买完后不超 6 格(slots+1-used <= 6, 支持 6 格满时合并二级配件)、且不被互斥组锁死、本身价值最大的那个。
// 每个候选都按同一份身上小件算价钱(只买一件, 不会两个候选同时用掉同一个小件)
func buyNowFit(id string, pool map[string]int, budget float64, slots int, owned map[string]int, picked []string) (string, int) {
	db := curDB()
	canon := func(x string) string {
		if c := db.Items[x]; c != nil && c.Canon != "" {
			return c.Canon
		}
		return x
	}
	have := make(map[string]int, len(pool)) // 只用来跳过身上已有的配件(配方里同一配件要两个、身上有一个时跳过一个)
	for k, n := range pool {
		have[k] = n
	}
	var cands []string
	var walk func(x string, depth int)
	walk = func(x string, depth int) {
		it := db.Items[x]
		if it == nil || depth > 3 {
			return
		}
		for _, comp := range it.From {
			comp = canon(comp)
			if have[comp] > 0 {
				have[comp]--
				continue
			}
			if db.Items[comp] != nil {
				cands = append(cands, comp)
				walk(comp, depth+1)
			}
		}
	}
	walk(id, 0)
	groups := activeExclGroups(picked, owned)
	best, bestG, bestCost := "", 0, 0
	for _, comp := range cands {
		if exclCompBlockedByOwned(comp, owned, groups) {
			continue
		}
		tmp := make(map[string]int, len(pool))
		for k, n := range pool {
			tmp[k] = n
		}
		if cost, used := payCost(comp, tmp); float64(cost) <= budget && slots+1-used <= 6 && db.Items[comp].Gold > bestG {
			best, bestG, bestCost = comp, db.Items[comp].Gold, cost
		}
	}
	return best, bestCost
}

// componentPool 身上可用来合成的小件(规范 id → 个数), 供 payCost 按顺序消耗
func componentPool(owned map[string]int) map[string]int {
	db := curDB()
	pool := map[string]int{}
	for k, n := range owned {
		if c := db.Items[k]; c != nil && !c.Final {
			pool[k] = n
		}
	}
	return pool
}

// payCost 买这件还要花多少钱、会用掉几件身上的小件(腾出几格): 扣掉 pool 里能用上的小件(含二级合成件),
// 用掉的从 pool 里拿走
func payCost(id string, pool map[string]int) (int, int) {
	db := curDB()
	it := db.Items[id]
	if it == nil {
		return 0, 0
	}
	used := 0
	canon := func(x string) string {
		if c := db.Items[x]; c != nil && c.Canon != "" {
			return c.Canon
		}
		return x
	}
	var covered func(x string, depth int) int
	covered = func(x string, depth int) int {
		c := db.Items[x]
		if c == nil || depth > 3 {
			return 0
		}
		sum := 0
		for _, comp := range c.From {
			comp = canon(comp) // 配方里可能写的是变体 id, 身上的装备已归到规范 id
			if pool[comp] > 0 {
				pool[comp]--
				used++
				if ci := db.Items[comp]; ci != nil {
					sum += ci.Gold
				}
			} else {
				sum += covered(comp, depth+1)
			}
		}
		return sum
	}
	cost := max(0, it.Gold-covered(id, 0))
	return cost, used
}
