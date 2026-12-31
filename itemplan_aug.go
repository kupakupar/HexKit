// itemplan_aug.go — 已选海克斯对局内出装的影响
//
// 只做机制明确的几类(Codex 审过, 通用的 needs → 装备标签映射会给出坏建议, 不做):
//   - 升级/任务类海克斯点名的装备: 任选其一的挑最合适的一件、要凑齐的全排上, 提到待买最前面
//   - 「王中王，靴中靴」直接送一双升级鞋: 不再推荐买鞋
//   - 物理转魔法 / 魔法转物理: 出装方向本来就对就不动; 方向相反且英雄有对应流派、玩家没手动选过流派时换流派,
//     否则只提示
//   - 少数改变装备收益的海克斯(技能触发攻击特效、技能能暴击等): 情境装排序上轻微加权, 不强插
//   - 「命运之武器」(4.0)不做: 台服 arammeta 的 destinyItem 是「同英雄带不带这张卡时持有某装备的胜率差」,
//     没看购买顺序、也不知道哪件真是命运之武器(GPT 10-31 读过它的源码), 不能当「第一件出什么」的依据
//
// 已选海克斯是按三选一时最后点的卡推测的, 每条调整都在出装窗口写出来, 推测错了能看出来
package main

import (
	"sort"
	"strings"
)

var (
	augAllOf = map[string]bool{"1361": true, "2141": true, "1156": true} // 任务: 这些装备要凑齐
	// 任务完成后前置装备会合成奖励装备: 身上有奖励就不再提前置
	augQuestReward = map[string]string{"1361": "虚空献祭", "2141": "终极九头蛇", "1156": "沃格勒特的巫师帽"}
	// 描述未带【】或 kb 漏标的升级/任务前提装备兜底表(运行时与旧库兼容; 含不可买成装如 228002 仅作「已满足」判定)
	augExtraItems = map[string][]string{
		"1156": {"3089", "3157"},                         // 沃格勒特的巫师帽: 死亡之帽 + 中娅沙漏
		"1318": {"3157", "228002"},                       // 升级：中娅: 中娅沙漏(已有 228002 巫师帽同样视为已满足, buyable 过滤保底只推 3157)
		"1336": {"3031"},                                 // 升级：无尽之刃
		"1996": {"3078", "3100", "3508", "6662", "2510"}, // 升级：耀光: 任一咒刃成装
		"2157": {"6333"},                                 // 升级：死亡之舞
		"3150": {"4646"},                                 // 升级：风暴狂涌
	}
	// 情境装轻微加权(只影响排序, 不触发强插)
	augSoftTags = map[string]map[string]float64{
		"1029": {"onhit": 1.0},                   // 虚幻武器: 技能也能施加攻击特效
		"1030": {"ap": 0.6},                      // 尤里卡: 法强转技能急速
		"1048": {"crit": 1.0},                    // 珠光护手: 技能可以暴击
		"1077": {"crit": 0.6},                    // 灵魂虹吸: 暴击治疗 + 25% 暴击
		"1080": {"crit": 0.6},                    // 会心防御: 暴击减伤 + 25% 暴击
		"1092": {"crit": 0.8},                    // 易损: 装备和持续伤害可以暴击
		"1118": {"crit": 0.6, "healshield": 0.5}, // 会心治疗: 治疗护盾暴击
		"1328": {"crit": 0.6, "aspd": 0.4},       // 暴击律动
		"2010": {"crit": 0.6, "onhit": 0.4},      // 双发快射: 暴击多一次攻击特效
		"2016": {"onhit": 0.6, "crit": 0.4},      // 注魔: 攻击特效魔法伤害可暴击
		"2018": {"aspd": 0.6, "haste": 0.4},      // 纯粹主义者 - 术师: 攻速转技能急速
		"2102": {"hp": 0.8},                      // 高压锅: 灼烧受益于最大生命值
		"3018": {"crit": 0.8},                    // 大腕(4.0): 暴击伤害 + 攻速转暴击伤害
		"3049": {"armor": 0.6},                   // 装甲冲击(4.0): 伤害随护甲提高
		"3051": {"mana": 0.7},                    // 蓝色屏障(4.0): 花费法力值获得护盾
		"3058": {"ad": 0.6, "onhit": 0.6},        // 嗡嗡怪兽(4.0): 攻击力转攻速 + 魔法攻击特效
		"3059": {"mana": 0.8, "ap": 0.5},         // 没法力，没问题(4.0): 装备法力值转法强 +15% 法强
		"3060": {"haste": 0.9},                   // 单曲红人(4.0): 技能急速大幅提升指定技能伤害
		"3063": {"hp": 0.8, "armpen": 0.4},       // 溺水之赠礼(4.0): 额外生命值转穿甲
		"3086": {"onhit": 0.6},                   // 小蜜蜂！！！(4.0): 附带攻击特效
		"3123": {"crit": 1.0},                    // 珠光手镯(4.0): 指定技能可以暴击, 送 25% 暴击
		"3263": {"armor": 0.4, "mr": 0.4},        // 超坚定风采(16.23): 额外双抗与韧性
		"3264": {"mr": 0.6},                      // 秘术卫士(16.23): 额外魔抗提升 25%
		"3265": {"armor": 0.6},                   // 坚不可破(16.23): 额外护甲提升 25%
	}
	augBootsGift = "1343"                                        // 王中王，靴中靴
	augConvert   = map[string]string{"1205": "ap", "1206": "ad"} // 物理转魔法 / 魔法转物理
)

// augAdjust 已选海克斯带来的出装调整
type augAdjust struct {
	front   []string           // 提到待买最前面的装备(按顺序)
	why     map[string]string  // 装备 → 理由(待买第一件下面显示)
	soft    map[string]float64 // 情境装标签加权
	noBoots bool               // 送了鞋
	convert string             // 转换方向 ap / ad(取最后选的那个)
	convBy  string             // 转换海克斯名
	notes   []string           // 出装窗口里的说明
}

func dmgTypeName(t string) string {
	if t == "ap" {
		return "法强"
	}
	return "攻击力"
}

// variantDmgType 流派的伤害方向: 450 流派看 id 前缀; 海克斯实战流派优先看实际核心装备(双修英雄按第一套核心算)
func variantDmgType(c *dbChamp, v *dbVariant) string {
	switch {
	case v == nil:
		return ""
	case v.Mode == "mayhem":
		if len(v.Core) > 0 {
			if d := coreDmg(c, v.Core[0].IDs); d != "" {
				return d
			}
		}
		if c.Dmg == "ap" || c.Dmg == "ad" {
			return c.Dmg
		}
		return "mixed"
	case v.ID == "ap" || strings.HasPrefix(v.ID, "ap-"):
		return "ap"
	case v.ID == "ad" || strings.HasPrefix(v.ID, "ad-"):
		return "ad"
	}
	return "mixed"
}

// augItemCandidates 汇总某张海克斯关联的装备候选:
//   - all: 含奖励/任务成装(用于判断身上是否已满足, 例如 1318 升级：中娅 已有 228002 巫师帽即算满足)
//   - buyCands: 严格过滤 buyable(id) 的商店可买前提装(杜绝 994403 金铲铲、228002 巫师帽等不可买奖励装进入待买或被 Step 3 误罚)
func augItemCandidates(db *recoDB, augID string, itemByName map[string]string) (all, buyCands []string) {
	if db == nil {
		return nil, nil
	}
	seen := map[string]bool{}
	addC := func(id string) {
		if id != "" && !seen[id] && db.Items[id] != nil {
			seen[id] = true
			all = append(all, id)
			if buyable(id) {
				buyCands = append(buyCands, id)
			}
		}
	}
	if a := db.Augments[augID]; a != nil {
		for _, id := range a.Items {
			addC(id)
		}
	}
	if k := kb.Augments[augID]; k != nil {
		for _, n := range k.Needs {
			if strings.HasPrefix(n, "item:") {
				addC(itemByName[strings.TrimPrefix(n, "item:")])
			}
		}
	}
	for _, id := range augExtraItems[augID] {
		addC(id)
	}
	return all, buyCands
}

// computeAugAdjust 由已选海克斯算出调整(不改任何状态); owned = 身上的成装(规范 id → 件数)
func computeAugAdjust(c *dbChamp, picked []string, seq []string, owned map[string]int) augAdjust {
	db := curDB()
	adj := augAdjust{why: map[string]string{}, soft: map[string]float64{}}
	if db == nil || c == nil {
		return adj
	}
	itemByName := map[string]string{}
	for id, it := range db.Items {
		if it.Final && it.Canon == "" {
			itemByName[it.Name] = id
		}
	}
	pos := map[string]int{}
	for i, id := range seq {
		pos[id] = i + 1
	}
	inFront := map[string]bool{}
	for _, p := range picked {
		a := db.Augments[p]
		if a == nil {
			continue
		}
		name := "「" + a.Name + "」"
		if p == augBootsGift { // 它点名的是各种鞋(送的那双), 不是要买的
			adj.noBoots = true
			adj.notes = append(adj.notes, name+"送了一双升级鞋, 不用买鞋")
			continue
		}
		for tag, w := range augSoftTags[p] {
			adj.soft[tag] += w
		}
		// 点名装备: 推荐库 items + 知识库 needs 的 item:X + 4.0 升级兜底表
		allCand, cand := augItemCandidates(db, p, itemByName)
		if len(cand) == 0 || owned[itemByName[augQuestReward[p]]] > 0 { // 无商店可买前提(如 1154 奖励金铲铲)或任务已完成
			continue
		}
		var take []string
		if augAllOf[p] {
			for _, id := range cand {
				if owned[id] == 0 {
					take = append(take, id)
				}
			}
		} else { // 任选其一: 身上已有任一件(含奖励装如 228002 巫师帽)就满足了; 否则从商店可买前提里挑最合适的
			have := false
			for _, id := range allCand {
				have = have || owned[id] > 0
			}
			if have {
				continue
			}
			sort.SliceStable(cand, func(i, j int) bool {
				pi, pj := pos[cand[i]], pos[cand[j]]
				if (pi > 0) != (pj > 0) {
					return pi > 0
				}
				if pi > 0 && pj > 0 {
					return pi < pj
				}
				return itemTierOf(c, cand[i]) < itemTierOf(c, cand[j])
			})
			take = cand[:1]
		}
		if len(take) == 0 {
			continue
		}
		var names []string
		for _, id := range take {
			if !inFront[id] {
				inFront[id] = true
				adj.front = append(adj.front, id)
				adj.why[id] = name + "要它"
			}
			names = append(names, "【"+db.Items[id].Name+"】")
		}
		adj.notes = append(adj.notes, name+"→ 先出"+strings.Join(names, ""))
	}
	return adj
}

// augConvertOf 已选里最后一个转换类海克斯: 方向 ap/ad 和名字
func augConvertOf(picked []string) (string, string) {
	db := curDB()
	t, n := "", ""
	for _, p := range picked {
		if x := augConvert[p]; x != "" && db != nil && db.Augments[p] != nil {
			t, n = x, db.Augments[p].Name
		}
	}
	return t, n
}

// applyConvert 物理转魔法/魔法转物理: 方向相反且有对应流派、玩家没手动选过流派时换流派; 返回(可能换过的)流派
func (adj *augAdjust) applyConvert(c *dbChamp, v *dbVariant, manual, mayhem bool) *dbVariant {
	if adj.convert == "" || v == nil {
		return v
	}
	by, want := "「"+adj.convBy+"」", adj.convert
	cur := variantDmgType(c, v)
	if cur == want {
		adj.notes = append(adj.notes, by+": 你本来就出"+dmgTypeName(want)+", 出装不变")
		return v
	}
	var alt *dbVariant
	for _, x := range c.variantsFor(mayhem) {
		if variantDmgType(c, x) == want {
			alt = x
			break
		}
	}
	from, to := dmgTypeName("ad"), dmgTypeName("ap")
	if want == "ad" {
		from, to = to, from
	}
	switch {
	case alt != nil && !manual:
		adj.notes = append(adj.notes, by+"把"+from+"转成"+to+" → 改用「"+alt.Name+"」流派")
		return alt
	case alt != nil:
		adj.notes = append(adj.notes, by+"会把"+from+"转成"+to+", 可在面板换「"+alt.Name+"」流派")
	default:
		adj.notes = append(adj.notes, by+"会把"+from+"转成"+to+", 这个英雄没有"+to+"出装数据, 出装没改")
	}
	return v
}
