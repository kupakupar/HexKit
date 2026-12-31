// champions.go — 英雄统计聚合（iesdev 450 流派 + 海克斯 tier/装备 tier + aramgg/arammeta/OP.GG 合并）
package dbgen

import (
	"fmt"
	"log"
	"math"
	"sort"
	"strconv"
	"strings"
)

type iesStat struct {
	Games   int     `json:"games"`
	PR      float64 `json:"pick_rate"`
	WR      float64 `json:"win_rate"`
	ItemIDs any     `json:"itemIds"` // "a,b,c" 或 ["a","b"] 或 [1,2]
	ItemID  int     `json:"itemId"`
}

func (s iesStat) ids() []string {
	switch v := s.ItemIDs.(type) {
	case string:
		return strings.Split(v, ",")
	case []any:
		var out []string
		for _, x := range v {
			switch t := x.(type) {
			case string:
				out = append(out, t)
			case float64:
				out = append(out, strconv.Itoa(int(t)))
			}
		}
		return out
	}
	if s.ItemID > 0 {
		return []string{strconv.Itoa(s.ItemID)}
	}
	return nil
}

type iesBuild struct {
	BuildID struct {
		Tags string `json:"primary_tags_f3pie"`
	} `json:"build_id"`
	NameTags       []string                        `json:"name_tags"`
	Games          int                             `json:"games"`
	PR             float64                         `json:"pick_rate"`
	WR             float64                         `json:"win_rate"`
	Patch          string                          `json:"patch"`
	CoreItems      []iesStat                       `json:"coreItems"`
	ItemsAfterCore map[string]map[string][]iesStat `json:"itemsAfterCore"`
	Situational    []iesStat                       `json:"situationalItems"`
	StartingItems  []iesStat                       `json:"startingItems"`
	SummonerSpells []struct {
		iesStat
		IDs []int `json:"summonerSpellIds"`
	} `json:"summonerSpells"`
	SkillOrders []struct {
		iesStat
		Order []int `json:"skillOrder"`
	} `json:"skillOrders"`
	Keystone []struct {
		iesStat
		ID   int `json:"keystone_id"`
		Tree int `json:"treeId"`
	} `json:"keystone"`
	Runes []struct {
		iesStat
		Index int `json:"index"`
		ID    int `json:"runeId"`
		Tree  int `json:"treeId"`
	} `json:"runes"`
	Shards map[string][]struct {
		iesStat
		ID string `json:"shard_id"`
	} `json:"shards"`
}

var variantTagCN = map[string]string{
	"AD": "物理", "AP": "法术", "On-Hit": "攻击特效", "Lethality": "穿甲", "Crit": "暴击",
	"Bruiser": "战士", "Tank": "坦克", "Hybrid": "混伤", "Heal & Shield": "治疗护盾",
	"Support": "辅助", "Utility": "功能", "Mana": "法力", "Attack Speed": "攻速",
}

func cnTags(s []string) string {
	var out []string
	for _, t := range s {
		t = strings.TrimSpace(t)
		if cn, ok := variantTagCN[t]; ok {
			out = append(out, cn)
		} else if t != "" {
			out = append(out, t)
		}
	}
	return strings.Join(out, "·")
}

func r4(f float64) float64 { return math.Round(f*10000) / 10000 }

func (g *generator) buildChampions(db *outDB, champs map[string]*ddChamp, augEnabled map[string]bool) {
	only := map[string]bool{}
	for _, s := range strings.Split(g.opt.Only, ",") {
		if s = strings.TrimSpace(s); s != "" {
			only[s] = true
		}
	}
	// 海克斯大乱斗 英雄 tier
	var ct struct {
		Data []struct {
			ID    string `json:"champion_id"`
			Stats struct {
				Tier int `json:"tier"`
			} `json:"stats"`
		} `json:"data"`
	}
	must(g.fetchJSON(iesBase+"aram_mayhem_champions", &ct))
	ctier := map[string]int{}
	for _, r := range ct.Data {
		ctier[r.ID] = r.Stats.Tier
	}
	// ARAM 赛后统计: 胜率 + 伤害构成 + 阵容特征
	var pm struct {
		Data []struct {
			ID    int                `json:"champion_id"`
			Games int                `json:"games"`
			WR    float64            `json:"win_rate"`
			Stats map[string]float64 `json:"postmatch_stats"`
		} `json:"data"`
	}
	must(g.fetchJSON(iesBase+"champion_postmatch_stats?queue_id=HOWLING_ABYSS_ARAM&region=WORLD", &pm))
	type raw struct{ heal, cc, tank, mag, phy, tru float64 }
	feats := map[string]*raw{}
	pmWR := map[string][2]float64{}
	for _, r := range pm.Data {
		if r.Games < 200 {
			continue
		}
		gr := float64(r.Games)
		s := r.Stats
		id := strconv.Itoa(r.ID)
		feats[id] = &raw{
			heal: (s["total_heal"] + s["total_heals_on_teammates"] + s["total_damage_shielded_on_teammates"]) / gr,
			cc:   s["time_c_cing_others"]/gr + 3*s["enemy_champion_immobilizations"]/gr,
			tank: (s["damage_self_mitigated"] + s["total_damage_taken"]) / gr,
			mag:  s["magic_damage_dealt_to_champions"], phy: s["physical_damage_dealt_to_champions"],
			tru: s["true_damage_dealt_to_champions"],
		}
		pmWR[id] = [2]float64{r.WR, gr}
	}
	pct := func(get func(*raw) float64) map[string]float64 {
		type kv struct {
			k string
			v float64
		}
		var l []kv
		for k, f := range feats {
			l = append(l, kv{k, get(f)})
		}
		sort.Slice(l, func(a, b int) bool { return l[a].v < l[b].v })
		out := map[string]float64{}
		for i, x := range l {
			out[x.k] = r4(float64(i) / float64(len(l)-1))
		}
		return out
	}
	pHeal := pct(func(r *raw) float64 { return r.heal })
	pCC := pct(func(r *raw) float64 { return r.cc })
	pTank := pct(func(r *raw) float64 { return r.tank })

	ids := make([]string, 0, len(champs))
	for id := range champs {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(a, b int) bool { x, _ := strconv.Atoi(ids[a]); y, _ := strconv.Atoi(ids[b]); return x < y })

	variantTags := map[string]int{}
	mayhemPatch := map[string]int{}
	var mayhemMiss []string
	mayhemOPGG, mayhemAM, mayhemCarry := 0, 0, 0
	oldDB := g.loadOldDB()
	augPatch := map[string]int{}
	var augMiss []string
	g.arammetaInit()
	if g.am.off != "" {
		log.Printf("arammeta 不可用(只用 aramgg): %s", g.am.off)
	}
	var amMiss []string
	defer func() {
		g.mayhemFresh = mayhemOPGG + mayhemAM
		finishAramgg(db)
		augPatch = map[string]int{}
		for _, c := range db.Champions {
			if len(c.AWR) > 0 && c.AWRPatch != "" {
				augPatch[c.AWRPatch]++
			}
		}
		best, bestN := "", 0
		for p, n := range augPatch {
			if n > bestN {
				best, bestN = p, n
			}
		}
		db.AugWRPatch = best
		db.Sources["augwr"] = "aramgg 每英雄海克斯历史胜率(玩家客户端上传, 地区 WORLD, ≥255 局) " + best
		cnVer, cnDate := g.buildCNChampStats(db)
		db.ChampTierCut = champTierCut
		g.finishArammeta(db)
		db.AugTWPatch = g.am.patch
		nTW := 0
		for _, c := range db.Champions {
			if len(c.MWR) > 0 {
				nTW++
			}
		}
		log.Printf("海克斯胜率(arammeta 台服): %d 个英雄有数据, 版本 %s; 缺 %d 个 %s", nTW, g.am.patch, len(amMiss), g.am.off)
		for i, m := range amMiss {
			if i < 10 {
				log.Printf("  台服海克斯胜率缺失: %s", m)
			}
		}
		fitAugEstimates(db, g.am.patch)
		stageNote := g.finishStage(db, g.am.patch != patchMinor(db.DDragon))
		if n := carryStage(db, oldDB); n > 0 {
			stageNote += fmt.Sprintf("; 这次数据不够的 %d 张沿用上一份库(上个版本的减半)", n)
		}
		log.Printf("海克斯分轮修正: %s", stageNote)
		if nTW > 0 {
			db.Sources["augwr_tw"] = "arammeta 台服每英雄海克斯胜率 " + g.am.patch
		}
		mayhemSrcNote := fmt.Sprintf("OP.GG %d / arammeta %d", mayhemOPGG, mayhemAM)
		db.Meta = map[string]*outMeta{
			"static":   {Patch: db.DDragon, Note: "Data Dragon zh_CN 英雄/装备/符文/召唤师技能"},
			"tiers":    {Patch: db.Patch, Date: db.StatsDate, Note: "iesdev aram_mayhem_*: 每英雄海克斯档位(估计模型的先验)、装备档位、全局海克斯档位"},
			"builds":   {Patch: db.Patch, Date: db.StatsDate, Note: "iesdev champion_builds 极地大乱斗(450) 流派/符文/技能/召唤师技能"},
			"mayhem":   {Patch: strings.Join(keysOf(mayhemPatch), "/"), Note: "海克斯实战出装(" + mayhemSrcNote + ") 每英雄 核心组合/鞋/出门装/单件热度/召唤师技能/技能加点" + carryNote(mayhemCarry)},
			"augwr":    {Patch: best, Note: fmt.Sprintf("aramgg 每英雄海克斯历史胜率(玩家客户端匿名上传, 地区 WORLD, ≥255 局; 取自%s); 版本分布 %v", g.aramggVia(), augPatch)},
			"champwr":  {Patch: cnVer, Date: cnDate, Note: "aramgg champions-stats 国服海克斯英雄胜率(来源 tencent CN), 英雄档位由它按固定切点推出"},
			"augwr_tw": {Patch: g.am.patch, Note: "arammeta 台服每英雄海克斯胜率(公开数据文件, 收缩值按分轮原始值/反收缩还原) " + g.am.note},
		}
		if m := db.AugModel; m != nil {
			db.Meta["stage"] = &outMeta{Patch: g.am.patch, Note: "arammeta 台服分轮(第几屏)胜率偏差, 跨英雄合并收缩: " + stageNote}
			db.Meta["estimate"] = &outMeta{Patch: m.Patch, Note: fmt.Sprintf("海克斯估计胜率 = 英雄基准(国服英雄胜率) + 合并加成; 先验 = iesdev 档位差 %v; τ²=%.2fe-4, 过时版本 δ²=%.2fe-4; %s",
				m.TierOff, m.Tau2*1e4, m.Stale*1e4, m.Note)}
		}
		log.Printf("海克斯胜率(aramgg): %d 个英雄有数据, 版本分布 %v; 缺 %d 个; 估计模型先验差 %v", sumMap(augPatch), augPatch, len(augMiss), db.AugTierOff)
		for _, m := range augMiss {
			log.Printf("  海克斯胜率缺失: %s", m)
		}
		log.Printf("海克斯大乱斗出装(%s): %d 个英雄有数据, 版本分布 %v(其中 %d 个样本不够、沿用上一份库); 缺 %d 个", mayhemSrcNote, sumMap(mayhemPatch), mayhemPatch, mayhemCarry, len(mayhemMiss))
		for _, m := range mayhemMiss {
			log.Printf("  海克斯出装缺失: %s", m)
		}
		var ps []string
		for p := range mayhemPatch {
			ps = append(ps, p)
		}
		sort.Strings(ps)
		db.Sources["mayhem"] = "海克斯大乱斗(ARAM_MAYHEM) 实战装备统计(" + mayhemSrcNote + ") " + strings.Join(ps, "/")
	}()
	for i, id := range ids {
		if len(only) > 0 && !only[id] {
			continue
		}
		dc := champs[id]
		c := &outChamp{Name: dc.Name, Title: dc.Title, Key: dc.ID, Tags: dc.Tags, Tier: ctier[id], iesTier: ctier[id], TierSrc: "iesdev",
			ITier: map[string]int{}, Aug: map[string]int{}}
		if len(dc.Tags) > 0 {
			c.Class = strings.ToLower(dc.Tags[0])
		}
		if f := feats[id]; f != nil {
			tot := f.mag + f.phy + f.tru
			if tot > 0 {
				c.Feat.AP, c.Feat.AD, c.Feat.True = r4(f.mag/tot), r4(f.phy/tot), r4(f.tru/tot)
			}
			c.Feat.Heal, c.Feat.CC, c.Feat.Tank = pHeal[id], pCC[id], pTank[id]
			c.ARAMWR, c.ARAMGame = r4(pmWR[id][0]), int(pmWR[id][1])
		} else {
			// 无统计: 用 ddragon info 粗估
			m, a := float64(dc.Info.Magic), float64(dc.Info.Attack)
			if m+a > 0 {
				c.Feat.AP, c.Feat.AD = r4(m/(m+a)), r4(a/(m+a))
			}
		}
		switch {
		case c.Feat.AP >= 0.6:
			c.Dmg = "ap"
		case c.Feat.AD >= 0.6:
			c.Dmg = "ad"
		default:
			c.Dmg = "mixed"
		}

		// 海克斯大乱斗 每英雄 强化/装备 tier
		var mc struct {
			Data []struct {
				Data struct {
					Augments map[string]struct{ Tier int } `json:"augments"`
					Items    map[string]struct{ Tier int } `json:"items"`
				} `json:"data"`
			} `json:"data"`
		}
		if err := g.fetchJSON(iesBase+"aram_mayhem_champion?champion_id="+id, &mc); err == nil && len(mc.Data) > 0 {
			for aid, t := range mc.Data[0].Data.Augments {
				if augEnabled[aid] && t.Tier > 0 {
					c.Aug[aid] = t.Tier
				}
			}
			for iid, t := range mc.Data[0].Data.Items {
				if it := db.Items[iid]; it != nil && it.Final && t.Tier > 0 {
					c.ITier[iid] = t.Tier
				}
			}
		} else if err != nil {
			log.Printf("  %s %s 海克斯数据缺失: %v", id, dc.Name, err)
		}

		// 本英雄各海克斯的历史胜率/档位/三件套(aramgg, 玩家客户端上传)
		if p, err := g.buildAramggChamp(c, id, augEnabled); err != nil {
			augMiss = append(augMiss, dc.Name+"("+err.Error()+")")
		} else {
			augPatch[p]++
		}
		// 台服同口径数据(arammeta), 还原放到最后(要先用全体数据拟合反收缩常数)
		if g.am.tl != nil {
			if err := g.buildArammetaChamp(c, id, augEnabled); err != nil {
				amMiss = append(amMiss, dc.Name+"("+err.Error()+")")
			}
		}

		// 极地大乱斗出装(含流派)
		var cb struct {
			Data []*iesBuild `json:"data"`
		}
		if err := g.fetchJSON(iesBase+"champion_builds?champion_id="+id+"&queue_id=HOWLING_ABYSS_ARAM", &cb); err != nil {
			log.Printf("  %s %s 出装数据缺失: %v", id, dc.Name, err)
		}
		sort.Slice(cb.Data, func(a, b int) bool { return cb.Data[a].Games > cb.Data[b].Games })
		for vi, b := range cb.Data {
			if vi > 0 && (b.PR < 0.05 || len(c.Variants) >= 4) {
				continue
			}
			v := convertBuild(db, b)
			if v == nil {
				continue
			}
			for _, t := range b.NameTags {
				variantTags[t]++
			}
			c.Variants = append(c.Variants, v)
		}
		// 海克斯大乱斗队列的出装: 优先 OP.GG; 样本不够/失败时直接由已下载的 arammeta 实战出装接管;
		// 两源均不可用才沿用上一份库里上个版本以内的, 也没有就不加(运行时退回极地大乱斗出装)
		if mv, patch, err := g.opggMayhemVariant(db, c, dc.ID); err == nil {
			mv.Patch = patch
			c.Variants = append(c.Variants, mv)
			mayhemPatch[patch]++
			mayhemOPGG++
		} else if amv, amP, amErr := g.buildArammetaMayhemVariant(db, c, id, dc.ID); amErr == nil {
			amv.Patch = amP
			c.Variants = append(c.Variants, amv)
			mayhemPatch[amP]++
			mayhemAM++
		} else if ov := carryMayhemVariant(db, oldDB, id); ov != nil {
			c.Variants = append(c.Variants, ov)
			mayhemPatch[ov.Patch]++
			mayhemCarry++
		} else {
			mayhemMiss = append(mayhemMiss, dc.Name+"(opgg:"+err.Error()+", am:"+amErr.Error()+")")
		}
		db.Champions[id] = c
		if (i+1)%20 == 0 {
			log.Printf("  英雄进度 %d/%d", i+1, len(ids))
		}
	}
	log.Printf("流派标签分布: %v", variantTags)
}

func convertBuild(db *outDB, b *iesBuild) *outVariant {
	if b.Games < 100 {
		return nil
	}
	v := &outVariant{
		ID:    strings.ToLower(strings.NewReplacer(" ", "", ",", "-", "&", "").Replace(b.BuildID.Tags)),
		Name:  cnTags(b.NameTags),
		Tags:  cnTags(strings.Split(b.BuildID.Tags, ",")),
		Games: b.Games, PR: r4(b.PR), WR: r4(b.WR),
	}
	if v.ID == "" {
		v.ID = "main"
	}
	if v.Name == "" {
		v.Name = "主流"
	}
	final := func(id string) bool { it := db.Items[id]; return it != nil && it.Final }
	canon := func(id string) string {
		if it := db.Items[id]; it != nil && it.Canon != "" {
			return it.Canon
		}
		return id
	}
	// 核心三件
	for _, s := range b.CoreItems {
		ids := s.ids()
		ok := len(ids) > 0
		for i := range ids {
			ids[i] = canon(strings.TrimSpace(ids[i]))
			if !final(ids[i]) {
				ok = false
			}
		}
		if ok && len(v.Core) < 3 {
			v.Core = append(v.Core, statRow{ids, s.Games, r4(s.PR), r4(s.WR)})
		}
	}
	coreSet := map[string]bool{}
	if len(v.Core) > 0 {
		for _, id := range v.Core[0].IDs {
			coreSet[id] = true
		}
		// 第四件: itemsAfterCore 的 key 是排序后的核心 id
		k := append([]string(nil), v.Core[0].IDs...)
		sort.Strings(k)
		if m := b.ItemsAfterCore[strings.Join(k, ",")]; m != nil {
			l := m["1"]
			sort.Slice(l, func(x, y int) bool { return l[x].Games > l[y].Games })
			seenNext := map[string]bool{}
			for _, s := range l {
				ids := s.ids()
				if len(ids) != 1 || len(v.Next) >= 4 {
					continue
				}
				id := canon(strings.TrimSpace(ids[0]))
				it := db.Items[id]
				if it == nil || !it.Final || it.Boots || seenNext[id] {
					continue
				}
				seenNext[id] = true
				v.Next = append(v.Next, statRow{[]string{id}, s.Games, r4(s.PR), r4(s.WR)})
			}
		}
	}
	// 情境装 + 鞋
	sit := b.Situational
	sort.Slice(sit, func(x, y int) bool { return sit[x].Games > sit[y].Games })
	seen := map[string]bool{}
	for _, s := range sit {
		id := canon(strconv.Itoa(s.ItemID))
		it := db.Items[id]
		if it == nil || !it.Final || seen[id] || s.Games < 30 {
			continue
		}
		seen[id] = true
		row := statRow{[]string{id}, s.Games, r4(s.PR), r4(s.WR)}
		if it.Boots {
			if len(v.Boots) < 4 {
				v.Boots = append(v.Boots, row)
			}
		} else if len(v.Situ) < 18 {
			v.Situ = append(v.Situ, row)
		}
	}
	// 召唤师技能
	for _, s := range b.SummonerSpells {
		if len(v.Spells) < 3 && len(s.IDs) == 2 {
			v.Spells = append(v.Spells, statRow{[]string{strconv.Itoa(s.IDs[0]), strconv.Itoa(s.IDs[1])}, s.Games, r4(s.PR), r4(s.WR)})
		}
	}
	// 技能加点: 场次最多的
	best := -1
	for i, s := range b.SkillOrders {
		if len(s.Order) >= 15 && (best < 0 || s.Games > b.SkillOrders[best].Games) {
			best = i
		}
	}
	if best >= 0 {
		s := b.SkillOrders[best]
		v.Skills = &outSkills{Order: s.Order, Games: s.Games, WR: r4(s.WR)}
	}
	// 出门装
	st := b.StartingItems
	sort.Slice(st, func(x, y int) bool { return st[x].Games > st[y].Games })
	for _, s := range st {
		if len(v.Start) < 2 && s.PR >= 0.05 {
			v.Start = append(v.Start, statRow{s.ids(), s.Games, r4(s.PR), r4(s.WR)})
		}
	}
	v.Runes = assembleRunes(b)
	return v
}

// assembleRunes 从逐符文统计拼出最常用的一整页
func assembleRunes(b *iesBuild) *outRunes {
	if len(b.Keystone) == 0 {
		return nil
	}
	ks := b.Keystone[0]
	for _, k := range b.Keystone {
		if k.Games > ks.Games {
			ks = k
		}
	}
	r := &outRunes{Primary: ks.Tree, Keystone: ks.ID, PR: r4(ks.PR), WR: r4(ks.WR)}
	pick := func(tree, idx int) (int, int) {
		bestID, bestG := 0, -1
		for _, x := range b.Runes {
			if x.Tree == tree && x.Index == idx && x.Games > bestG {
				bestID, bestG = x.ID, x.Games
			}
		}
		return bestID, bestG
	}
	for idx := 0; idx < 3; idx++ {
		if id, _ := pick(r.Primary, idx); id > 0 {
			r.Perks = append(r.Perks, id)
		}
	}
	// 副系: index 3/4 里场次最多的非主系
	treeG := map[int]int{}
	for _, x := range b.Runes {
		if (x.Index == 3 || x.Index == 4) && x.Tree != r.Primary {
			treeG[x.Tree] += x.Games
		}
	}
	for t, g := range treeG {
		if r.Secondary == 0 || g > treeG[r.Secondary] {
			r.Secondary = t
		}
	}
	for idx := 3; idx <= 4; idx++ {
		if id, _ := pick(r.Secondary, idx); id > 0 {
			r.SPerks = append(r.SPerks, id)
		}
	}
	for _, k := range []string{"offenseShard", "flexShard", "defenseShard"} {
		l := b.Shards[k]
		bestID, bestG := 0, -1
		for _, s := range l {
			if s.Games > bestG {
				n, _ := strconv.Atoi(s.ID)
				bestID, bestG = n, s.Games
			}
		}
		if bestID > 0 {
			r.Shards = append(r.Shards, bestID)
		}
	}
	return r
}
