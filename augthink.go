// augthink.go — 三选一的机制推理: 依次比较「能否触发 → 和已选搭配 → 和出装 → 对面阵容 → 己方短板 → 统计参考」
//
// 知识库 kb.json(内嵌): 每个海克斯需要什么(needs)、给什么(gives)、克制什么(good_vs)、补什么(team_adds);
// 每个英雄靠普攻还是技能、技能自带什么(护盾/治疗/位移/控制...)。由官方描述标注而来(Codex 初标 + 规则校验),
// 只在新版本出新海克斯/新英雄时重做; 推荐库自更新不动它。知识库没覆盖的卡, 推理那几步标「?」, 只看统计。
//
// 阵容特征只用英雄自身属性(职业/技能 + 该英雄长期平均的伤害构成/治疗/承伤), 不用本局的任何赛后数据(避免用结果推原因)。
// 汇总规则(透明、不调权重): 有硬伤(吃不到收益)的排除 → 比 ✓ 的个数, 差 2 个以上按推理 →
// 差距小按统计估计胜率决胜 → 推理赢家的估计胜率明显低于数据最高的那张时, 标「推理和数据有分歧」。
package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

type kbAug struct {
	Needs         []string `json:"needs"`
	Gives         []string `json:"gives"`
	GoodVs        []string `json:"good_vs"`
	TeamAdds      []string `json:"team_adds"`
	Timing        string   `json:"timing"`
	ChampSpecific string   `json:"champ_specific"`
	Note          string   `json:"note"`
	Confidence    string   `json:"confidence"`
	Derived       []string `json:"derived"` // 按机制从 gives 推出的克制/补短板(非标注)
}

type kbChamp struct {
	Attacks    int      `json:"attacks"`
	Abilities  int      `json:"abilities"`
	Has        []string `json:"has"`
	Roles      []string `json:"roles"`
	Note       string   `json:"note"`
	Confidence string   `json:"confidence"`
	Ranged     bool     `json:"ranged"` // 普攻距离 >= 325
	Mana       bool     `json:"mana"`   // 用法力
	Spells     []string `json:"spells"` // 技能名(被动、QWER), 判断「专属这个英雄技能」的海克斯
}

type knowledge struct {
	Version   string              `json:"version"`
	Patch     string              `json:"patch"`
	Augments  map[string]*kbAug   `json:"augments"`
	Champions map[string]*kbChamp `json:"champions"`
}

//go:embed kb.json
var kbRaw []byte

var kb = func() *knowledge {
	var k knowledge
	if err := json.Unmarshal(kbRaw, &k); err != nil || k.Augments == nil {
		return &knowledge{Augments: map[string]*kbAug{}, Champions: map[string]*kbChamp{}}
	}
	return &k
}()

func hasTag(l []string, t string) bool {
	for _, x := range l {
		if x == t {
			return true
		}
	}
	return false
}

// ---------- 阵容特征(只用英雄自身属性) ----------

type compInfo struct {
	known     bool
	n         int
	tanks     int // 前排
	healers   int
	shielders int
	hardCC    int
	ranged    int
	melee     int
	divers    int
	poke      int
	squishies int
	ap, ad    float64 // 伤害构成平均
	engage    int
	peel      int
	antiTank  int
	sustain   int
	marksmen  int
}

func compOf(ids []int) compInfo {
	db := curDB()
	var c compInfo
	for _, id := range ids {
		ch := champByID(id)
		k := kb.Champions[fmt.Sprint(id)]
		if ch == nil || k == nil || db == nil {
			continue
		}
		c.known = true
		c.n++
		front := isFrontlineChamp(ch)
		if front {
			c.tanks++
		}
		if isHealerChamp(ch) {
			c.healers++
		}
		if hasTag(k.Has, "ally_shield") {
			c.shielders++
		}
		if hasTag(k.Has, "hard_cc") {
			c.hardCC++
		}
		if k.Ranged {
			c.ranged++
		} else {
			c.melee++
		}
		if !k.Ranged && (hasTag(k.Has, "dash") || hasTag(k.Has, "engage")) && !hasTag(k.Roles, "tank") {
			c.divers++
		}
		if hasTag(k.Has, "poke") {
			c.poke++
		}
		if !front && (hasTag(k.Roles, "mage") || hasTag(k.Roles, "marksman") || hasTag(k.Roles, "assassin") || hasTag(k.Roles, "enchanter")) {
			c.squishies++
		}
		if hasTag(k.Has, "engage") {
			c.engage++
		}
		if hasTag(k.Has, "peel") || hasTag(k.Roles, "enchanter") {
			c.peel++
		}
		if hasTag(k.Has, "pct_hp_dmg") || hasTag(k.Has, "true_dmg") {
			c.antiTank++
		}
		if hasTag(k.Has, "ally_heal") || hasTag(k.Has, "ally_shield") {
			c.sustain++
		}
		if hasTag(k.Roles, "marksman") {
			c.marksmen++
		}
		c.ap += ch.Feat.AP
		c.ad += ch.Feat.AD
	}
	if c.n > 0 {
		c.ap /= float64(c.n)
		c.ad /= float64(c.n)
	}
	c.known = c.n >= 4 // 只认出一两个人时不对整队下结论
	return c
}

// enemyTraits 对面阵容命中了哪些 good_vs 特征 → 中文说明
func enemyTraits(e compInfo) map[string]string {
	t := map[string]string{}
	if !e.known {
		return t
	}
	if e.tanks >= 2 {
		t["tanks"] = fmt.Sprintf("对面 %d 个前排", e.tanks)
	}
	if e.squishies >= 3 {
		t["squishies"] = fmt.Sprintf("对面 %d 个脆皮", e.squishies)
	}
	if e.healers >= 2 {
		t["healers"] = fmt.Sprintf("对面 %d 个回复/治疗", e.healers)
	}
	if e.ap >= 0.6 {
		t["ap_heavy"] = fmt.Sprintf("对面法伤占 %.0f%%", e.ap*100)
	}
	if e.ad >= 0.6 {
		t["ad_heavy"] = fmt.Sprintf("对面物伤占 %.0f%%", e.ad*100)
	}
	if e.hardCC >= 3 {
		t["cc_heavy"] = fmt.Sprintf("对面 %d 个硬控", e.hardCC)
	}
	if e.poke >= 2 {
		t["poke"] = fmt.Sprintf("对面 %d 个消耗", e.poke)
	}
	if e.divers >= 2 {
		t["divers"] = fmt.Sprintf("对面 %d 个突进", e.divers)
	}
	if e.ranged >= 3 {
		t["ranged"] = fmt.Sprintf("对面 %d 个远程", e.ranged)
	}
	if e.melee >= 3 {
		t["melee"] = fmt.Sprintf("对面 %d 个近战", e.melee)
	}
	if e.shielders >= 2 {
		t["shields"] = fmt.Sprintf("对面 %d 个护盾", e.shielders)
	}
	return t
}

// allyGaps 己方(含自己)缺什么 → 中文说明
func allyGaps(a compInfo, e compInfo) map[string]string {
	g := map[string]string{}
	if !a.known {
		return g
	}
	if a.tanks == 0 {
		g["frontline"] = "己方没有前排"
	}
	if a.peel == 0 && a.marksmen > 0 {
		g["peel"] = "己方射手没人保护"
	}
	if a.engage == 0 {
		g["engage"] = "己方缺开团"
	}
	if a.sustain == 0 {
		g["sustain"] = "己方没有治疗/护盾"
	}
	if e.known && e.tanks >= 2 && a.antiTank == 0 {
		g["anti_tank"] = "己方缺破坦手段"
	}
	return g
}

// ---------- 逐步推理 ----------

// 一格的判定: 2 强 ✓, 1 ✓, 0 ·(无关/中性), -1 ✗(不太合), -2 硬伤(吃不到收益), 9 ?(知识库没覆盖)
type thinkStep struct {
	Label string
	Marks []int
	Whys  []string // 每张卡这一步的理由
	Why   string   // 面板上显示的一句: 先说被扣分的卡, 再说推荐卡
}

// augAdjDetail 单张卡在统一估值 V 中的各项情境修正拆分（供 decisions.go 记录与后续校准先验）
type augAdjDetail struct {
	Needs   float64 `json:"needs,omitempty"`
	Item    float64 `json:"item,omitempty"`
	Soft    float64 `json:"soft,omitempty"`
	Combo   float64 `json:"combo,omitempty"`
	Sticker float64 `json:"sticker,omitempty"`
}

type thinkResult struct {
	Steps    []thinkStep
	Best     int
	Score    []int
	Excluded []bool
	Conflict string         // 机制上明显更顺的是另一张(数据更看好推荐卡)时的提示
	Switch   string         // 改推了另一张时的理由
	SwitchBy string         // 情境修正改变推荐的主因: combo(社区组合) / trap(避开陷阱组合) / needs(胜率最高那张吃不到收益) / situ(本局情况)
	SwitchOf int            // 胜率最高(没加情境修正时会推)的那张; 推荐没变 = -1
	Combo    []string       // 每张卡卡顶上的组合标记: 「组合」/「陷阱」/空
	Covered  bool           // 知识库覆盖了英雄和至少两张卡
	V        []float64      // 统一估值 = 估计胜率 + 情境修正(没有胜率数据的卡为 0)
	Adj      []float64      // 情境修正(合计 ±3 个点以内 + 贴纸)
	AdjParts []augAdjDetail // 每张卡的情境修正分项(needs/item/soft/combo/sticker)
	AdjWhy   []string       // 情境修正里最大的那一项的理由
	AllBad   bool           // 能参与推理的卡全被排除(或都没覆盖), 推荐退回统计
}

// augSwitchMax 胜率差多少以内允许按本局情况(已选搭配/对面阵容/己方短板/已有装备)改推另一张。
// 2026-10-17 用台服独立对局检验: 差 <0.5/1/2 个点时由推理决胜, 选中卡的平均胜率分别少 0.008/0.027/0.12 个点
// (这个检验看不到本局情况的价值, 所以只放宽到 1 个点)
const augSwitchMax = 0.01

// within1pp 两个估计差不到 1 个点(库里估计保留 4 位小数, 换成整数万分位比较, 边界判断各处一致)
func within1pp(a, b float64) bool {
	return math.Round(math.Abs(a-b)*1e4) < math.Round(augSwitchMax*1e4)
}

var needCN = map[string]string{
	"attacks": "靠普攻", "abilities": "靠技能", "crit": "要暴击", "shield_giver": "要会给护盾", "heal_giver": "要会治疗",
	"ally_buffs": "要能给队友加状态", "dash": "要有位移", "melee": "限近战", "ranged": "限远程", "mana": "要用法力",
	"takes_damage": "要扛伤害", "cc": "要有控制",
}

// fitCard 第 1 步: 这个英雄能不能吃到这张卡的收益
func fitCard(champ *dbChamp, kc *kbChamp, ka *kbAug, items map[string]bool, pickedCrit bool) (int, string) {
	if ka == nil || kc == nil {
		return 9, ""
	}
	if ka.ChampSpecific != "" && ka.ChampSpecific != "?" {
		for _, s := range kc.Spells {
			if s == ka.ChampSpecific {
				return 2, "专门强化你的【" + s + "】"
			}
		}
	}
	mark, why := 1, ""
	if ka.ChampSpecific == "?" { // 「强化本英雄某个技能」类: 游戏按英雄填技能, 前提仍要满足
		why = "强化" + champ.Title + "的某个技能(游戏按英雄挑选)"
	}
	fail := func(m int, w string) {
		if m < mark {
			mark, why = m, w
		}
	}
	for _, n := range ka.Needs {
		switch {
		case n == "attacks" && kc.Attacks == 0:
			fail(-2, champ.Title+"几乎不靠普攻")
		case n == "abilities" && kc.Abilities == 0:
			fail(-1, champ.Title+"不太靠技能")
		case n == "crit" && !hasTag(kc.Roles, "marksman") && !itemsHaveTag(items, "crit") && !pickedCrit:
			fail(-1, "没有暴击来源(非射手、出装和已选海克斯都不给暴击)")
		// 同时要求「治疗」和「护盾」的(治疗和护盾强度类)按「有其一即可」
		case (n == "shield_giver" || n == "heal_giver") && hasTag(ka.Needs, "shield_giver") && hasTag(ka.Needs, "heal_giver"):
			if !hasTag(kc.Has, "self_shield") && !hasTag(kc.Has, "ally_shield") && !hasTag(kc.Has, "self_heal") && !hasTag(kc.Has, "ally_heal") {
				fail(-2, champ.Title+"技能不带治疗或护盾")
			}
		case n == "shield_giver" && !hasTag(kc.Has, "self_shield") && !hasTag(kc.Has, "ally_shield"):
			fail(-2, champ.Title+"技能不带护盾")
		case n == "heal_giver" && !hasTag(kc.Has, "self_heal") && !hasTag(kc.Has, "ally_heal"):
			fail(-2, champ.Title+"技能不带治疗")
		case n == "ally_buffs" && !hasTag(kc.Has, "ally_heal") && !hasTag(kc.Has, "ally_shield") && !hasTag(kc.Roles, "enchanter"):
			fail(-2, champ.Title+"不能给队友加状态")
		case n == "dash" && !hasTag(kc.Has, "dash") && !hasTag(kc.Has, "blink"):
			fail(-2, champ.Title+"没有位移技能")
		case n == "melee" && kc.Ranged:
			fail(-2, "限近战, "+champ.Title+"是远程")
		case n == "ranged" && !kc.Ranged:
			fail(-2, "限远程, "+champ.Title+"是近战")
		case n == "mana" && !kc.Mana:
			fail(-2, champ.Title+"不用法力")
		case n == "cc" && !hasTag(kc.Has, "hard_cc") && !hasTag(kc.Has, "soft_cc"):
			fail(-1, champ.Title+"控制少")
		case n == "takes_damage" && !hasTag(kc.Roles, "tank") && !hasTag(kc.Roles, "fighter") && !hasTag(kc.Has, "frontline"):
			fail(-1, champ.Title+"不站前排")
		case strings.HasPrefix(n, "item:"):
			// 装备前提放在第 3 步说
		}
	}
	if mark == -2 && ka.Confidence == "low" { // 机制标注还没核对过(新版本新卡): 不硬排除, 只当提醒
		mark, why = -1, why+"(机制标注待核)"
	}
	if mark == 1 && ka.ChampSpecific == "" {
		var ok []string
		for _, n := range ka.Needs {
			if cn := needCN[n]; cn != "" {
				ok = append(ok, cn)
			}
		}
		if len(ok) > 0 {
			why = champ.Title + "满足「" + strings.Join(ok, "、") + "」"
		}
	}
	return mark, why
}

func itemsHaveTag(items map[string]bool, tag string) bool {
	db := curDB()
	for id := range items {
		if it := db.Items[id]; it != nil && hasTag(it.Tags, tag) {
			return true
		}
	}
	return false
}

// augThink 对一次三选一做逐步推理; cs 是三张(或两张)识别出的卡
func augThink(cs []augChoice, ctx augCtx, ally, enemy []int) thinkResult {
	n := len(cs)
	res := thinkResult{Best: -1, Score: make([]int, n), Excluded: make([]bool, n)}
	db := curDB()
	if ctx.champ == nil || db == nil {
		return res
	}
	kc := kb.Champions[fmt.Sprint(ctx.champ.ID)]
	kas := make([]*kbAug, n)
	covered := 0
	for i, c := range cs {
		if !c.Ambig {
			kas[i] = kb.Augments[c.ID]
			if kas[i] != nil {
				covered++
			}
		}
	}
	res.Covered = kc != nil && covered >= 2
	items := map[string]bool{}
	for id := range ctx.owned {
		items[id] = true
	}
	for id := range ctx.plan {
		items[id] = true
	}
	allyIDs := teamIDs(ctx.champ.ID, ally)
	ac, ec := compOf(allyIDs), compOf(enemy)
	// 接入局内已按敌方实际出装修正的伤害占比(如 AP 韦鲁斯 / AD 卡莎), 与 live.go 保持口径一致
	if ec.known {
		if th := session.LiveThreatSnap(); th != nil && (th.AP > 0 || th.AD > 0) {
			ec.ap, ec.ad = th.AP, th.AD
		}
	}
	et, ag := enemyTraits(ec), allyGaps(ac, ec)
	newStep := func(label string) thinkStep {
		return thinkStep{Label: label, Marks: make([]int, n), Whys: make([]string, n)}
	}

	var pickedIDs []string
	var pickedKB []*kbAug
	pickedCrit := false
	for _, p := range ctx.picked {
		if k := kb.Augments[p]; k != nil {
			pickedIDs = append(pickedIDs, p)
			pickedKB = append(pickedKB, k)
			pickedCrit = pickedCrit || hasTag(k.Gives, "crit")
		}
	}
	// ① 能否触发
	s1 := newStep("能否触发")
	for i := range cs {
		m, why := fitCard(ctx.champ, kc, kas[i], items, pickedCrit)
		// 数据兜底: 标注可能把「有加成」误当成「必须具备」; 本英雄拿这张的实际表现不低于平均, 就不当硬伤
		if m <= -2 && cs[i].N > 0 && cs[i].Est >= cs[i].Mean {
			m, why = -1, why+"(但数据显示本英雄拿它不差)"
		}
		s1.Marks[i], s1.Whys[i] = m, why
		if m <= -2 {
			res.Excluded[i] = true
		}
	}
	// ② 和已选海克斯搭配(含 4.0 暴击/攻击特效/生命/双抗/法力/急速机制协同)
	s2 := newStep("和已选搭配")
	if len(pickedKB) == 0 {
		s2.Why = "还没有已选海克斯(或没记录到)"
	}
	for i := range cs {
		ka := kas[i]
		if ka == nil {
			s2.Marks[i] = 9
			continue
		}
		if hit := augSynergyHit(cs[i].ID, ka, pickedIDs, pickedKB); hit != "" {
			s2.Marks[i], s2.Whys[i] = 1, hit
		} else if t, _, _ := augTrioFor(ctx, cs[i].ID); t != nil { // 统计证据只作提示, 不进推理分
			s2.Whys[i] = fmt.Sprintf("(仅供参考) 和已选(推测)是历史高胜率三件套 %.0f%%", t.WR*100)
		}
	}
	// ③ 和出装: 点名装备(推荐库 items + 知识库 needs 的 item:X + 4.0 升级兜底表, 过滤不可买奖励装)。
	// 遵循 LOGIC.md 不重复计算: 已买 +0.5pp, 换路线后在计划里 +0.3pp, 默认核心里未买仅展示不重复加分, 缺失前提 -0.5pp
	s3 := newStep("和出装")
	itemByName := buildFinalItemNameMap(db)
	defCore := defaultCoreSet(ctx.champ)
	itemAdj := make([]float64, n)
	for i, c := range cs {
		ka := kas[i]
		m, adjV, why := evalAugItemFit(db, c.ID, ka, ctx.owned, ctx.plan, defCore, itemByName)
		s3.Marks[i], itemAdj[i], s3.Whys[i] = m, adjV, why
	}
	// ④ 对面阵容
	s4 := newStep("对面阵容")
	if !ec.known {
		s4.Why = "对面阵容未知(局内接口没给)"
	}
	for i := range cs {
		ka := kas[i]
		if ka == nil {
			s4.Marks[i] = 9
			continue
		}
		for _, g := range ka.GoodVs {
			if why, ok := et[g]; ok {
				s4.Marks[i], s4.Whys[i] = 1, "克制: "+why
				break
			}
		}
	}
	// ⑤ 己方短板
	s5 := newStep("补己方短板")
	for i := range cs {
		ka := kas[i]
		if ka == nil {
			s5.Marks[i] = 9
			continue
		}
		for _, g := range ka.TeamAdds {
			if why, ok := ag[g]; ok {
				s5.Marks[i], s5.Whys[i] = 1, "补上: "+why
				break
			}
		}
	}
	// ⑥ 社区组合(arammayhem.com 人工整理, CC BY 4.0): 和(推测)已选的海克斯在本英雄的组合里
	s6 := newStep("社区组合")
	pickedSet := map[string]bool{}
	for _, p := range ctx.picked {
		pickedSet[p] = true
	}
	hits := make([]comboHitT, n)
	res.Combo = make([]string, n)
	for i, c := range cs {
		if c.Ambig {
			continue
		}
		h := comboFor(ctx.champ, c.ID, pickedSet)
		hits[i] = h
		switch {
		case h.multi && h.strength > 0:
			verb := "同属社区组合" // 组合还差别的卡
			if h.full {
				verb = "是社区组合"
			}
			s6.Marks[i], s6.Whys[i] = min(2, h.strength), "和已选的"+strings.Join(h.with, "")+verb
			if h.tag != "" {
				s6.Whys[i] += "(" + h.tag + ")"
			}
			res.Combo[i] = "组合"
		case h.multi && h.strength < 0:
			s6.Marks[i], s6.Whys[i] = -1, "和已选的"+strings.Join(h.with, "")+"被社区标为陷阱组合"
			res.Combo[i] = "陷阱"
		case h.single && h.strength < 0:
			s6.Marks[i], s6.Whys[i] = -1, "社区: 本英雄拿它被标为陷阱"
		case h.single:
			s6.Marks[i], s6.Whys[i] = 1, "社区: 本英雄的招牌海克斯("+h.tag+")"
		}
	}
	if len(pickedSet) == 0 {
		s6.Why = "还没有已选海克斯, 只看本英雄的招牌卡"
	}
	res.Steps = []thinkStep{s1, s2, s3, s4, s5, s6}

	// 汇总(数据为主; 2026-10-17 用台服独立对局检验后由「机制为主」改来, 见 TASK.md 3h):
	// ① 硬伤(且数据也不看好)的卡排除 → 估计胜率最高的推荐 →
	// 另一张估计差 <1 个点、而本局情况分(②已选搭配 ④对面阵容 ⑤己方短板 ③强化你已有的装备)更高时改推它。
	// 推理分(各步 ✓✗ 合计)只用来显示和提示「机制上另一张更顺」, 不再决定推荐
	for i := range cs {
		for _, st := range res.Steps {
			if m := st.Marks[i]; m > 0 && m != 9 {
				res.Score[i] += m
			} else if m == -1 {
				res.Score[i]--
			}
		}
	}
	res.SwitchOf = -1
	// 统一估值 V = 估计胜率(已含第几屏修正) + 情境修正(非贴纸项封顶 ±3 个点 + 心之钢贴纸) —— LOGIC.md 第 3 节。
	// 推荐、「也可以」、刷新期望值都用这同一个 V, 并保证 best == argmax(V)
	res.V, res.Adj, res.AdjWhy = make([]float64, n), make([]float64, n), make([]string, n)
	res.AdjParts = make([]augAdjDetail, n)
	parts := make([]adjParts, n)
	for i, c := range cs {
		p := adjParts{}
		p.setNeeds(s1.Marks[i], s1.Whys[i]) // 第 1 步已按「数据显示本英雄拿它不差」降过级
		if itemAdj[i] != 0 {                // 卡上点名的商店可买前提装备
			p.item, p.whyItem = itemAdj[i], s3.Whys[i]
		}
		for _, st := range []*thinkStep{&s2, &s4, &s5} { // 和已选搭配 / 克制对面 / 补己方短板: 各 0.3 个点, 合计不超过 0.6
			if m := st.Marks[i]; m > 0 && m != 9 && p.soft < 0.006 {
				p.soft += 0.003
				if p.whySoft == "" {
					p.whySoft = st.Whys[i]
				}
			}
		}
		p.setCombo(hits[i], s6.Whys[i])
		if st := stickerOf(c.Sticker); st != nil {
			p.sticker, p.whySticker = stickerValue(st, ctx.champ), "带心之钢贴纸「"+st.name+"」: "+st.desc
		}
		parts[i] = p
		res.AdjParts[i] = augAdjDetail{Needs: p.needs, Item: p.item, Soft: p.soft, Combo: p.combo, Sticker: p.sticker}
		res.Adj[i], res.AdjWhy[i] = p.total(), p.mainWhy()
		if c.Est > 0 {
			res.V[i] = c.Est + res.Adj[i]
		}
	}
	usable := func(i int) bool { return !cs[i].Ambig && !res.Excluded[i] } // 没有胜率数据时的推理退路用
	// 找出有效基础值(Est + 贴纸)最高和纯 Est 最高的卡; 定性的非贴纸情境修正不能凭空推翻 >3pp 有效基础值差(除非基准卡本身吃不到收益或是陷阱),
	// 限制直接体现在 res.V 中, 从而始终严格保持 res.Best == argmax(res.V)
	byEst, byEff, nEst, nHard := -1, -1, 0, 0
	for i, c := range cs {
		if c.Ambig || c.Est <= 0 {
			continue
		}
		nEst++
		if parts[i].hard {
			nHard++
		}
		if byEst < 0 || c.Est > cs[byEst].Est {
			byEst = i
		}
		effI := c.Est + parts[i].sticker
		if byEff < 0 || effI > cs[byEff].Est+parts[byEff].sticker {
			byEff = i
		}
	}
	if byEff >= 0 && !parts[byEff].hard && parts[byEff].combo >= 0 {
		effTop := cs[byEff].Est + parts[byEff].sticker
		for i, c := range cs {
			if i == byEff || c.Ambig || c.Est <= 0 {
				continue
			}
			if c.Est+parts[i].sticker < effTop-0.03 && res.V[i] >= res.V[byEff] {
				res.V[i] = res.V[byEff] - 0.0001
				res.Adj[i] = res.V[i] - c.Est
			}
		}
	}
	best := -1
	for i, c := range cs {
		if c.Ambig || c.Est <= 0 {
			continue
		}
		if best < 0 || res.V[i] > res.V[best] || (res.V[i] == res.V[best] && c.Est > cs[best].Est) {
			best = i
		}
	}
	res.AllBad = nEst > 0 && nHard == nEst        // 三张都确实吃不到收益: 照数据推, 但界面要说明
	if best >= 0 && byEst >= 0 && best != byEst { // 情境修正改变了推荐: 记下起决定作用的那一项(横幅/日志用)
		res.SwitchOf = byEst
		res.Switch, res.SwitchBy = switchReason(parts[best], parts[byEst], cs[byEst].Name)
	}
	if best < 0 { // 没有胜率数据: 按推理(知识库覆盖的卡), 平分看档位(和 markBest 同一个顺序)
		for i := range cs {
			if usable(i) && kas[i] != nil && (best < 0 || res.Score[i] > res.Score[best] ||
				(res.Score[i] == res.Score[best] && augRank(cs[i]) < augRank(cs[best]))) {
				best = i
			}
		}
	}
	if best < 0 { // 全部被排除/没覆盖: 退回统计(估计一样或都没有时看档位)
		res.AllBad = true
		for i, c := range cs {
			if !c.Ambig && (best < 0 || c.Est > cs[best].Est || (c.Est == cs[best].Est && augRank(c) < augRank(cs[best]))) {
				best = i
			}
		}
	}
	if best >= 0 && cs[best].Est > 0 {
		// 机制上明显更顺(推理分高 2 以上)的是另一张: 提示一句, 推荐不变
		for j := range cs {
			if j != best && usable(j) && kas[j] != nil && res.Score[j]-res.Score[best] >= 2 && cs[best].Est >= cs[j].Est {
				res.Conflict = fmt.Sprintf("机制上「%s」更顺, 但本英雄拿这张的胜率更高", cs[j].Name)
				break
			}
		}
	}
	// 推荐的这张看机制「吃不到收益」(扣 2 个点后数据仍领先, 数据为主): 横幅说清楚, 免得像推荐了一张用不上的卡
	if best >= 0 && res.Excluded[best] && cs[best].Est > 0 && res.Conflict == "" {
		alt := -1
		for j := range cs {
			if j != best && !res.Excluded[j] && cs[j].Est > 0 && (alt < 0 || cs[j].Est > cs[alt].Est) {
				alt = j
			}
		}
		if alt >= 0 {
			res.Conflict = fmt.Sprintf("看机制「%s」吃不到收益(%s), 但本英雄拿它的胜率高 %.1f 个点, 以数据为准",
				cs[best].Name, s1.Whys[best], (cs[best].Est-cs[alt].Est)*100)
		}
	}
	res.Best = best
	// 每步的一句话: 先说被扣分/排除的卡, 再说推荐卡为什么好, 都没有就说第一张打勾的
	for k := range res.Steps {
		st := &res.Steps[k]
		if st.Why != "" {
			continue
		}
		pick := -1
		for i, m := range st.Marks {
			if m < 0 && st.Whys[i] != "" {
				pick = i
				break
			}
		}
		if pick < 0 && best >= 0 && st.Marks[best] > 0 && st.Marks[best] != 9 && st.Whys[best] != "" {
			pick = best
		}
		if pick < 0 {
			for i, m := range st.Marks {
				if m > 0 && m != 9 && st.Whys[i] != "" {
					pick = i
					break
				}
			}
		}
		if pick >= 0 {
			st.Why = "「" + cs[pick].Name + "」" + st.Whys[pick]
		}
	}
	return res
}

// ---------- 社区组合(arammayhem.com 人工整理的「英雄 + 海克斯组合」, CC BY 4.0) ----------

// comboWindow 和已选凑成社区组合的卡, 胜率比最高那张低多少以内仍推荐它: 黑科技 1 个点, 强/多卡组合 2 个点, 神级 3 个点。
// 依据(2026-10-17 对照): 数据集里的标签只打在单卡组合上(神级 91% 在本英雄同稀有度前 1/3, 强 68%, 没标签 45%);
// 多卡组合都没有标签, 但网站编辑评级绝大多数是 S、组成卡单看数据中位在前 18%, 按「强」处理。
// 这几个点数是分寸, 没有条件数据能证明正好合适
var comboWindow = [4]float64{0, 0.01, 0.02, 0.03}

// poolAdjFunc 刷新卡池里每张卡的情境修正(只算最主要的两项: 和已选凑社区组合、吃不到收益), 和三选一的 V 一致
// adjParts 三选一一张卡的情境修正(LOGIC.md 第 3 节), 三选一和刷新卡池共用同一套规则
type adjParts struct {
	needs, item, soft, combo             float64
	whyNeeds, whyItem, whySoft, whyCombo string
	hard                                 bool // 确实吃不到收益(数据也不反对): 加分项不能把它救回来
	// 心之钢贴纸(heartsteel.go): 实打实的属性, 不受「吃不到收益」和 ±3 点封顶影响
	sticker    float64
	whySticker string
}

// setNeeds 第 1 步的结论: -2 吃不到收益(硬) / -1 收益偏低
func (p *adjParts) setNeeds(mark int, why string) {
	switch {
	case mark <= -2:
		p.needs, p.whyNeeds, p.hard = -0.02, why, true
	case mark == -1:
		p.needs, p.whyNeeds = -0.005, why
	}
}

// setCombo 社区多卡组合: 2~3 张真组合凑齐 神级 +3 / 强 +2 / 其它 +1, 沾一张 +1;
// >=4 张大主题合集按主题协同折减(凑齐封顶 +1.2pp, 沾一张 +0.6pp); 陷阱 -3(单卡招牌已在本英雄胜率里)
func (p *adjParts) setCombo(h comboHitT, why string) {
	if !h.multi {
		return
	}
	switch {
	case h.strength > 0 && h.full:
		if h.size >= 4 {
			p.combo = math.Min(comboWindow[min(h.strength, 3)], 0.012)
		} else {
			p.combo = comboWindow[min(h.strength, 3)]
		}
	case h.strength > 0:
		if h.size >= 4 {
			p.combo = 0.006
		} else {
			p.combo = comboWindow[1]
		}
	case h.strength < 0:
		p.combo = -comboWindow[3]
	}
	p.whyCombo = why
}

// total 合计(封顶 ±3 个点); 硬性吃不到收益时只算扣分
func (p adjParts) total() float64 {
	t := p.needs
	for _, x := range []float64{p.item, p.soft, p.combo} {
		if !p.hard || x < 0 {
			t += x
		}
	}
	return math.Max(-0.03, math.Min(0.03, t)) + p.sticker
}

// mainWhy 绝对值最大的那一项的理由
func (p adjParts) mainWhy() string {
	why, big := "", 0.0
	for _, x := range []struct {
		v float64
		w string
	}{{p.needs, p.whyNeeds}, {p.item, p.whyItem}, {p.soft, p.whySoft}, {p.combo, p.whyCombo}, {p.sticker, p.whySticker}} {
		if math.Abs(x.v) > big && x.w != "" {
			why, big = x.w, math.Abs(x.v)
		}
	}
	return why
}

// switchReason 推荐卡 b 和胜率最高的卡 a 之间, 差得最多的那一项修正 = 改推的原因
func switchReason(b, a adjParts, aName string) (string, string) {
	type c struct {
		d       float64
		why, by string
	}
	best := c{d: -1}
	for _, x := range []c{
		{a.needsGap(b), "「" + aName + "」" + a.whyNeeds, "needs"},
		{b.combo - a.combo, map[bool]string{true: b.whyCombo, false: "「" + aName + "」" + a.whyCombo}[b.combo > 0], map[bool]string{true: "combo", false: "trap"}[b.combo > 0]},
		{b.item - a.item, map[bool]string{true: b.whyItem, false: "「" + aName + "」" + a.whyItem}[b.item > 0], "situ"},
		{b.soft - a.soft, b.whySoft, "situ"},
		{b.sticker - a.sticker, b.whySticker, "situ"},
	} {
		if x.d > best.d && strings.Trim(x.why, "「」"+aName) != "" {
			best = x
		}
	}
	if best.d <= 0 {
		return "", "situ"
	}
	return best.why, best.by
}

func (a adjParts) needsGap(b adjParts) float64 { return b.needs - a.needs }

// buildFinalItemNameMap 成装中文名 → 规范 ID(供 Step 3 与 poolAdjFunc 复用)
func buildFinalItemNameMap(db *recoDB) map[string]string {
	m := map[string]string{}
	if db == nil {
		return m
	}
	for id, it := range db.Items {
		if it.Final && it.Canon == "" {
			m[it.Name] = id
		}
	}
	return m
}

// defaultCoreSet 英雄默认海克斯流派第一套核心装备集合(用于区分默认出装 vs 玩家已买/换路线, 避免重复计算)
func defaultCoreSet(c *dbChamp) map[string]bool {
	out := map[string]bool{}
	if c == nil {
		return out
	}
	if v := c.pickVariant("", true); v != nil && len(v.Core) > 0 {
		for _, id := range v.Core[0].IDs {
			out[id] = true
		}
	}
	return out
}

// evalAugItemFit 评估第 3 步「和出装」的标记、情境修正分值与理由(augThink 与 poolAdjFunc 共用)
func evalAugItemFit(db *recoDB, augID string, ka *kbAug, owned, plan, defCore map[string]bool, itemByName map[string]string) (mark int, adj float64, why string) {
	allCand, buyCands := augItemCandidates(db, augID, itemByName)
	if len(buyCands) == 0 {
		if ka == nil {
			return 9, 0, ""
		}
		return 0, 0, ""
	}
	// 任务已完成(已持有奖励装): 不再计入前提加减分
	if rw := augQuestReward[augID]; rw != "" && owned[itemByName[rw]] {
		return 0, 0, ""
	}
	var ownedID, planID, firstName string
	for _, id := range allCand {
		if owned[id] {
			ownedID = id
			break
		}
	}
	for _, id := range buyCands {
		if it := db.Items[id]; it != nil {
			if firstName == "" {
				firstName = it.Name
			}
			if plan[id] && planID == "" {
				planID = id
			}
		}
	}
	switch {
	case ownedID != "":
		return 2, 0.005, "强化你已有的【" + db.Items[ownedID].Name + "】"
	case planID != "" && !defCore[planID]:
		return 2, 0.003, "强化你当前路线里的【" + db.Items[planID].Name + "】"
	case planID != "":
		// 仅在默认核心里且尚未购买: 已反映在本英雄历史胜率中, 只展示不重复加分(LOGIC.md §0.4)
		return 1, 0, "强化你出装里的【" + db.Items[planID].Name + "】"
	case firstName != "":
		return -1, -0.005, "要【" + firstName + "】, 出装里没有"
	case ka == nil:
		return 9, 0, ""
	}
	return 0, 0, ""
}

var (
	augCritConsumer = map[string]bool{"1048": true, "1077": true, "1080": true, "1092": true, "1118": true, "1328": true, "2010": true, "2016": true, "3018": true, "3123": true}
	augOnhitSet     = map[string]bool{"1029": true, "2010": true, "2016": true, "3058": true, "3086": true}
	augHPScaler     = map[string]bool{"1152": true, "2102": true, "3053": true, "3063": true}
	augResistScaler = map[string]bool{"3049": true, "3263": true, "3264": true, "3265": true}
	augResistGiver  = map[string]bool{"2076": true, "2138": true, "3263": true, "3264": true, "3265": true}
	augManaScaler   = map[string]bool{"3051": true, "3059": true}
	augHasteGiver   = map[string]bool{"1030": true, "2018": true}
)

// augSynergyHit 检查候选卡与已选海克斯之间的机制联动(含 4.0 暴击/特效/生命/双抗/法力/急速)
func augSynergyHit(cardID string, ka *kbAug, picked []string, pickedKB []*kbAug) string {
	if ka == nil || len(pickedKB) == 0 {
		return ""
	}
	for idx, pk := range pickedKB {
		pid := ""
		if idx < len(picked) {
			pid = picked[idx]
		}
		switch {
		case hasTag(ka.Needs, "attacks") && (hasTag(pk.Gives, "attack_speed") || hasTag(pk.Gives, "crit")):
			return "已选的加攻速/暴击, 这张靠普攻"
		case (hasTag(ka.Needs, "crit") || augCritConsumer[cardID]) && hasTag(pk.Gives, "crit"):
			return "已选的给暴击, 这张吃暴击收益"
		case hasTag(ka.Gives, "crit") && (hasTag(pk.Needs, "crit") || augCritConsumer[pid]):
			return "这张给暴击, 和已选暴击卡联动"
		case (hasTag(ka.Gives, "attack_speed") || hasTag(ka.Gives, "crit")) && hasTag(pk.Needs, "attacks"):
			return "这张加攻速/暴击, 已选的靠普攻"
		case (augOnhitSet[cardID] || hasTag(ka.Gives, "onhit")) && (hasTag(pk.Gives, "attack_speed") || hasTag(pk.Gives, "onhit") || augOnhitSet[pid]):
			return "和已选的攻速/攻击特效联动"
		case (hasTag(ka.Gives, "attack_speed") || hasTag(ka.Gives, "onhit")) && augOnhitSet[pid]:
			return "这张加攻速/特效, 放大已选特效卡"
		case hasTag(ka.Gives, "haste") && (hasTag(pk.Needs, "abilities") || pid == "3060"):
			return "这张加技能急速, 已选的吃技能急速"
		case (hasTag(ka.Needs, "abilities") || cardID == "3060") && (hasTag(pk.Gives, "haste") || augHasteGiver[pid]):
			return "已选的加技能急速, 这张吃技能收益"
		case (hasTag(ka.Gives, "shield") || hasTag(ka.Gives, "heal")) && (hasTag(pk.Needs, "shield_giver") || hasTag(pk.Needs, "heal_giver")):
			return "这张带护盾/治疗, 已选的强化它们"
		case augHPScaler[cardID] && (hasTag(pk.Gives, "hp") || augHPScaler[pid]):
			return "和已选的生命值成长卡联动"
		case augResistScaler[cardID] && (hasTag(pk.Gives, "armor") || hasTag(pk.Gives, "mr") || augResistGiver[pid]):
			return "和已选的双抗加成卡联动"
		case augManaScaler[cardID] && (hasTag(pk.Gives, "mana") || pid == "3036"):
			return "已选的给法力值, 这张按法力收益"
		}
	}
	return ""
}

// poolAdjFunc 刷新卡池里每张卡的情境修正(与 augThink 统一口径: 吃不到收益/已选搭配/点名装备/阵容/社区组合)
func poolAdjFunc(ctx augCtx) func(id string) float64 {
	db := curDB()
	if ctx.champ == nil || db == nil {
		return nil
	}
	kc := kb.Champions[fmt.Sprint(ctx.champ.ID)]
	items := map[string]bool{}
	for id := range ctx.owned {
		items[id] = true
	}
	for id := range ctx.plan {
		items[id] = true
	}
	picked := map[string]bool{}
	var pickedIDs []string
	var pickedKB []*kbAug
	pickedCrit := false
	for _, p := range ctx.picked {
		picked[p] = true
		if k := kb.Augments[p]; k != nil {
			pickedIDs = append(pickedIDs, p)
			pickedKB = append(pickedKB, k)
			pickedCrit = pickedCrit || hasTag(k.Gives, "crit")
		}
	}
	itemByName := buildFinalItemNameMap(db)
	defCore := defaultCoreSet(ctx.champ)
	ac, ec := compOf(teamIDs(ctx.champ.ID, ctx.ally)), compOf(ctx.enemy)
	if ec.known {
		if th := session.LiveThreatSnap(); th != nil && (th.AP > 0 || th.AD > 0) {
			ec.ap, ec.ad = th.AP, th.AD
		}
	}
	et, ag := enemyTraits(ec), allyGaps(ac, ec)
	round := currentAugRound()
	return func(id string) float64 {
		var p adjParts
		ka := kb.Augments[id]
		if ka != nil {
			m, _ := fitCard(ctx.champ, kc, ka, items, pickedCrit)
			// 与 augThink 第 1 步完全一致: 必须有真实样本(N>0)且含分轮修正后的估计 >= 英雄基准才降级硬伤
			if m <= -2 {
				nSamp := int(ctx.champ.AWR[id][1]) + int(ctx.champ.MWR[id][1])
				if e, ok := ctx.champ.AEst[id]; ok && nSamp > 0 && clampP(e[0]+stageAdj(db.Augments[id], round)) >= ctx.champ.ABase {
					m = -1
				}
			}
			p.setNeeds(m, "")
			if augSynergyHit(id, ka, pickedIDs, pickedKB) != "" && p.soft < 0.006 {
				p.soft += 0.003
			}
			for _, g := range ka.GoodVs {
				if _, ok := et[g]; ok && p.soft < 0.006 {
					p.soft += 0.003
					break
				}
			}
			for _, g := range ka.TeamAdds {
				if _, ok := ag[g]; ok && p.soft < 0.006 {
					p.soft += 0.003
					break
				}
			}
		}
		if _, iv, _ := evalAugItemFit(db, id, ka, ctx.owned, ctx.plan, defCore, itemByName); iv != 0 {
			p.item = iv
		}
		p.setCombo(comboFor(ctx.champ, id, picked), "")
		return p.total()
	}
}

var comboTagCN = map[string]string{"god": "神级", "strong": "强", "blackTech": "黑科技", "trap": "陷阱"}

type comboHitT struct {
	strength int      // 神级 3 / 强 2 / 黑科技或没标签 1 / 陷阱 -1 / 0 没有
	tag      string   // 中文标签
	with     []string // 已选里的组合成员(「名字」)
	size     int      // 组合总卡数(>=4 张大主题合集折减上限)
	multi    bool     // 多卡组合, 且已选里至少有一张其它成员
	full     bool     // 已选里有足够的其它成员(两张的组合凑齐; 更大的组合至少两张): 才按组合的窗口改推, 否则只按 1 个点
	single   bool     // 单卡组合(本英雄的招牌海克斯), 只显示不改推
}

func comboStrength(tags []string, multi bool) (int, string) {
	if len(tags) == 0 {
		if multi {
			return 2, ""
		}
		return 1, ""
	}
	best, name, trap := 0, "", false
	for _, t := range tags {
		s := map[string]int{"god": 3, "strong": 2, "blackTech": 1}[t]
		if s > best {
			best, name = s, comboTagCN[t]
		}
		trap = trap || t == "trap"
	}
	if best == 0 && trap {
		return -1, comboTagCN["trap"]
	}
	return best, name // 娱乐/bug: 0, 不用
}

// comboFor 这张卡在本英雄社区组合里的最佳一条: 优先和(推测)已选凑成的多卡组合(强度最高的; 只有陷阱时报陷阱),
// 没有就看单卡招牌(强/神级)
func comboFor(c *dbChamp, card string, picked map[string]bool) comboHitT {
	var out comboHitT
	if c == nil {
		return out
	}
	db := curDB()
	var trap *comboHitT
	for _, cb := range c.Combos {
		in := false
		for _, a := range cb.Augs {
			in = in || a == card
		}
		if !in {
			continue
		}
		s, tag := comboStrength(cb.Tags, len(cb.Augs) > 1)
		if len(cb.Augs) == 1 {
			if (s >= 2 || s < 0) && !out.multi && (out.strength == 0 || s > out.strength) {
				out = comboHitT{strength: s, tag: tag, single: true}
			}
			continue
		}
		var with []string
		for _, a := range cb.Augs {
			if a != card && picked[a] {
				name := a
				if x := db.Augments[a]; x != nil {
					name = x.Name
				}
				with = append(with, "「"+name+"」")
			}
		}
		if len(with) == 0 || s == 0 {
			continue
		}
		h := comboHitT{strength: s, tag: tag, with: with, size: len(cb.Augs), multi: true, full: len(with) >= min(len(cb.Augs)-1, 2)}
		if s < 0 {
			if trap == nil {
				trap = &h
			}
			continue
		}
		if !out.multi || (h.full && !out.full) || (h.full == out.full && (s > out.strength || (s == out.strength && len(with) > len(out.with)))) {
			out = h
		}
	}
	if !out.multi && trap != nil {
		return *trap
	}
	return out
}
