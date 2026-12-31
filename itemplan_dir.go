// itemplan_dir.go — 局内出装跟着玩家实际买的装备走
//
// 用户 10-18: 「左边装备推荐不太会跟着我的出装思路变更」。原来固定用一个流派的第一套核心三件, 玩家买了别的
// (比如先出心之钢走坦克、或者换了一件核心), 待买列表只是把买过的划掉, 后面照旧推原来那一套。
//
// 现在:
//  1. 核心三件从本英雄所有流派(海克斯大乱斗: 海克斯实战统计 + 极地大乱斗各流派)的「核心三件套」里, 挑和身上装备
//     最贴近的那一套: 已有成装每件 +3, 已有小件能合成的每件 +1, 局数多的略加分, 默认流派/海克斯实战略加分。
//     身上什么都对不上时不改(和以前一样)。之后的第四件/情境装/鞋用那一套所在的流派。
//  2. 情境装排序加上「和已有成装同一方向」: 已有成装里各属性(法强/攻击/暴击/攻击特效/坦度……)的占比,
//     候选装备有同样属性就加分(只影响排序, 不强插)。
//
// 统计口径: 核心三件套是「整局最终出了这三件」的对局, 拿来当「已经出了其中一两件时后面接什么」是近似,
// 但比「不管你买了什么都推同一套」贴近; 换了方向会在出装窗口写一行说明。
package main

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// dirStyleTags 用来判断出装方向的属性(太泛的 hp/急速 也算, 但权重按装备标签数摊薄)
var dirStyleTags = map[string]bool{
	"ap": true, "ad": true, "crit": true, "onhit": true, "aspd": true, "armpen": true, "mpen": true,
	"hp": true, "armor": true, "mr": true, "haste": true, "vamp": true, "shield": true, "mana": true,
}

type buildDir struct {
	v     *dbVariant         // 第四件/情境装/鞋用这个流派
	core  []string           // 核心三件(按出装顺序)
	boots string             // 换了方向时跟这套搭的鞋(空 = 用流派默认)
	alt   *dbVariant         // 换了方向时核心最像的极地大乱斗流派(情境装候选也从它那里补)
	minor bool               // 走的不是默认流派的第一套(小众方向): 第四、五件先看 alt 流派的
	dmg   string             // 按已有装备定下来的核心是纯法强(ap)/纯攻击(ad)时, 情境装里反方向的纯伤害装降权
	note  string             // 换了方向时的说明
	why   map[string]string  // 装备 → 「跟你已有的 X 是一套」
	style map[string]float64 // 已有成装的属性占比
}

// tankAnchorItems 明确的坦克路线核心锚点装(区别于荆棘之甲/女妖/兰顿等纯反制防装):
// 玩家首件直出心之钢/日炎/璀璨回响/凛冬之临/冰脉护手时, 允许在未手选流派下跨流派切到坦克核心
var tankAnchorItems = map[string]bool{
	"3084": true, // 心之钢
	"3068": true, // 日炎圣盾
	"6664": true, // 璀璨回响
	"3119": true, // 凛冬之临(含 3121 末日寒冬规范化)
	"6662": true, // 冰脉护手
}

// buildDirection 按身上的装备找最贴近的核心三件; def = 原来的流派, userPicked = 玩家在选人面板手动选过流派
func buildDirection(c *dbChamp, mayhem bool, def *dbVariant, userPicked bool, owned map[string]int, rho float64) buildDir {
	return buildDirectionOpt(c, mayhem, def, userPicked, false, owned, rho, nil)
}

// buildDirectionOpt 扩展 lockVariant(用户偏好锁定流派不因跟买漂移) 与 picked(生成改推说明前同步做互斥过滤)
func buildDirectionOpt(c *dbChamp, mayhem bool, def *dbVariant, userPicked, lockVariant bool, owned map[string]int, rho float64, picked []string) buildDir {
	db := curDB()
	d := buildDir{v: def, why: map[string]string{}, style: map[string]float64{}}
	if def != nil && len(def.Core) > 0 {
		d.core = styleCore(def, rho)
	}
	if db == nil || c == nil || def == nil {
		return d
	}
	finals := map[string]bool{} // 已有的成装(不含鞋)
	var finalNames []string
	comps := map[string]int{} // 已有的小件(规范 id → 件数)
	for id, n := range owned {
		it := db.Items[id]
		if it == nil {
			continue
		}
		switch {
		case it.Final && !it.Boots:
			finals[id] = true
		case !it.Final:
			comps[id] = n
		}
	}
	ids := make([]string, 0, len(finals))
	for id := range finals {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		finalNames = append(finalNames, itemName(id))
		it := db.Items[id]
		n := 0
		for _, t := range it.Tags {
			if dirStyleTags[t] {
				n++
			}
		}
		for _, t := range it.Tags {
			if dirStyleTags[t] {
				d.style[t] += 1 / float64(len(ids)) / math.Sqrt(float64(max(n, 1)))
			}
		}
	}
	if lockVariant || (len(finals) == 0 && len(comps) == 0) {
		return d
	}
	// 只买了一件纯反制防装(荆棘之甲/女妖面纱/兰顿等), 不够换到别的流派;
	// 带伤害属性的成装或明确的坦装核心锚点(心之钢/日炎/璀璨/凛冬/冰脉)视为明确路线意图
	dmgTags := map[string]bool{"ad": true, "ap": true, "crit": true, "onhit": true, "aspd": true, "armpen": true, "mpen": true}
	type cand struct {
		v      *dbVariant
		r      statRow
		score  float64
		ov, cv int
		dmgOv  bool // 对上的成装里有伤害装或坦装核心锚点
	}
	var best *cand
	for _, v := range c.variantsFor(mayhem) {
		for k, r := range v.Core {
			if k >= 3 || len(r.IDs) == 0 {
				continue
			}
			x := cand{v: v, r: r}
			pool := make(map[string]int, len(comps)) // 每个小件只能算给一件目标装备
			for id, n := range comps {
				pool[id] = n
			}
			for _, id := range r.IDs {
				if finals[id] {
					x.ov++
					if tankAnchorItems[id] {
						x.dmgOv = true
					}
					for _, t := range db.Items[id].Tags {
						x.dmgOv = x.dmgOv || dmgTags[t]
					}
					continue
				}
				if it := db.Items[id]; it == nil || it.Boots {
					continue
				}
				for cid, n := range pool {
					if n > 0 && itemBuildsFrom(id, cid, 0) {
						pool[cid]--
						x.cv++
						break
					}
				}
			}
			if v != def && x.ov < 2 && (x.ov == 0 || !x.dmgOv || userPicked) {
				// 换到别的流派要更强的证据: 两件成装对上, 或一件带伤害属性的成装对上且玩家没手动选过流派
				x.ov, x.cv = 0, min(x.cv, 1)
			}
			x.score = 3*float64(x.ov) + float64(x.cv) + 0.25*math.Log1p(float64(r.Games)) - 0.6*rho*coreDefShare(r.IDs) // 风格: 稳健偏坦的一套
			if v == def {
				x.score += 0.6
				if userPicked {
					x.score += 0.9 // 玩家手动选的流派: 要更明显的证据才换
				}
			}
			if mayhem && v.Mode == "mayhem" {
				x.score += 0.4
			}
			if best == nil || x.score > best.score {
				xx := x
				best = &xx
			}
		}
	}
	if best == nil || best.ov+best.cv == 0 {
		return d
	}
	baseCore := strings.Join(d.core, ",") // 没有已买装备时按风格挑的那套(换了才写说明)
	d.v, d.core = best.v, best.r.IDs
	nAP, nAD, n := 0, 0, 0
	for _, id := range best.r.IDs {
		it := db.Items[id]
		if it == nil || it.Boots {
			continue
		}
		n++
		for _, t := range it.Tags {
			switch t {
			case "ap":
				nAP++
			case "ad":
				nAD++
			}
		}
	}
	switch {
	case n > 0 && nAP == n && nAD == 0:
		d.dmg = "ap"
	case n > 0 && nAD == n && nAP == 0:
		d.dmg = "ad"
	}
	var with []string
	for _, id := range best.r.IDs {
		if finals[id] {
			with = append(with, itemName(id))
		}
	}
	if len(with) > 0 {
		for _, id := range best.r.IDs {
			if !finals[id] {
				d.why[id] = fmt.Sprintf("跟你已有的%s是一套(%d 局)", strings.Join(with, "、"), best.r.Games)
			}
		}
	}
	if strings.Join(best.r.IDs, ",") != baseCore {
		d.boots, d.alt = bootsWith(c, mayhem, best.r.IDs)
		d.minor = true
		// 改推说明前同步过滤商店互斥装, 避免说明里出现后续会被 filterExclSeq 删掉的装备
		validCore := filterExclSeq(best.r.IDs, owned, picked)
		var rest []string // 这套里还没出的(鞋另算: 身上有鞋/海克斯送鞋时待买里不会有, 说明里也不提)
		for _, id := range validCore {
			if it := db.Items[id]; !finals[id] && it != nil && !it.Boots {
				rest = append(rest, itemName(id))
			}
		}
		basis := "你的" + strings.Join(finalNames, "、")
		if len(finalNames) == 0 {
			basis = "你身上的小件"
		}
		if len(rest) > 0 {
			d.note = fmt.Sprintf("按%s改推 %s(%d 局这么出)", basis, strings.Join(rest, "、"), best.r.Games)
		}
		d.why = map[string]string{} // 上面已经说了, 下一件下面不再重复
	}
	return d
}

// styleCore 还没有已买装备带方向时, 按出装风格在默认流派的前三套核心里挑: 稳健挑防御属性多的、激进挑输出多的,
// 局数不到第一套的 35% 的不挑(冷门套路不因为风格就推)
func styleCore(v *dbVariant, rho float64) []string {
	if len(v.Core) == 0 {
		return nil
	}
	best, bestS := v.Core[0].IDs, math.Inf(-1)
	top := float64(v.Core[0].Games)
	for k, r := range v.Core {
		if k >= 3 || len(r.IDs) == 0 || float64(r.Games) < 0.35*top {
			continue
		}
		s := math.Log(float64(max(r.Games, 1))) - 2.5*rho*coreDefShare(r.IDs)
		if s > bestS {
			best, bestS = r.IDs, s
		}
	}
	return best
}

// coreDefShare 一套核心(不含鞋)的平均防御属性占比
func coreDefShare(ids []string) float64 {
	db := curDB()
	n, s := 0, 0.0
	for _, id := range ids {
		if it := db.Items[id]; it != nil && !it.Boots {
			n++
			s += itemDefShare(id)
		}
	}
	if n == 0 {
		return 0.5
	}
	return s / float64(n)
}

// bootsWith 和这套核心一起出现最多的鞋(和那套所在的流派): 各流派核心三件套里(极地大乱斗的三件套含鞋)和它重叠最多的那套带的鞋
// (海克斯实战的三件套不含鞋, 流派默认鞋是混着各种出装的: 卡莎走法强时默认还是狂战士胫甲)
func bootsWith(c *dbChamp, mayhem bool, core []string) (string, *dbVariant) {
	db := curDB()
	in := map[string]bool{}
	for _, id := range core {
		in[id] = true
	}
	best, bestOv, bestG := "", 0, 0
	var bestV *dbVariant
	for _, v := range c.variantsFor(mayhem) {
		for _, r := range v.Core {
			ov, boots := 0, ""
			for _, id := range r.IDs {
				if it := db.Items[id]; it != nil && it.Boots {
					boots = id
				} else if in[id] {
					ov++
				}
			}
			if boots != "" && ov > 0 && (ov > bestOv || (ov == bestOv && r.Games > bestG)) {
				best, bestOv, bestG, bestV = boots, ov, r.Games, v
			}
		}
	}
	return best, bestV
}

// itemBuildsFrom final 的配方里(含二级合成件)有没有 comp
func itemBuildsFrom(final, comp string, depth int) bool {
	db := curDB()
	it := db.Items[final]
	if it == nil || depth > 3 {
		return false
	}
	for _, x := range it.From {
		if c := db.Items[x]; c != nil && c.Canon != "" {
			x = c.Canon
		}
		if x == comp || itemBuildsFrom(x, comp, depth+1) {
			return true
		}
	}
	return false
}

// styleBonus 候选装备和已有成装同一方向的加分(按候选装备的标签数摊薄, 0~约 1)
func (d buildDir) styleBonus(id string) float64 {
	it := curDB().Items[id]
	if it == nil || len(d.style) == 0 {
		return 0
	}
	n, s := 0, 0.0
	for _, t := range it.Tags {
		if dirStyleTags[t] {
			n++
			s += d.style[t]
		}
	}
	bonus := 0.0
	if n > 0 {
		bonus = s / math.Sqrt(float64(n))
	}
	if d.dmg != "" { // 核心是纯法强/纯攻击: 反方向的纯伤害装(只有对面那种伤害属性)明显降权
		has := map[string]bool{}
		for _, t := range it.Tags {
			has[t] = true
		}
		other := map[string]string{"ap": "ad", "ad": "ap"}[d.dmg]
		if has[other] && !has[d.dmg] {
			bonus -= 1.5
		}
	}
	return bonus
}
