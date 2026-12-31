// gui_aug_overlay.go — 局内三选一卡片标注与左键点击推断覆盖层
package main

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// ---------- 三选一标注 ----------

var augOv struct {
	sig     string
	visible bool
}

func augOverlayTick() {
	flushNotes()
	cards, tv, gw, gh, sig, hideWhy := augOverlayCardsWithWhy()
	toastMsg, hasToast := augHotkeyToast()
	if len(cards) == 0 {
		if augOv.visible && hideWhy != "" {
			logf("aug: 三选一还开着, 标注先收起: %s", hideWhy)
		}
		// 没有三选一卡片但有 2 秒热键轻反馈(F8 识别状态 / F9 隐藏提示): 借无焦点覆盖层顶部居中显示
		if hasToast {
			hwnd, gx, gy, ggw, ggh, ok := gameWinNow()
			if ok && gameIsForeground(hwnd) {
				alphaMode := lcuAutoGet().OverlayAlpha
				tsig := fmt.Sprintf("toast:%d,%d,%d,%d,%d,%s", gx, gy, ggw, ggh, alphaMode, toastMsg)
				if tsig == augOv.sig && augOv.visible {
					return
				}
				if cv := renderHotkeyToast(toastMsg, ggh, alphaMode); cv != nil {
					ox := gx + (ggw-cv.w)/2
					oy := gy + int(0.055*float64(ggh))
					if layeredShow(gui.augWin, cv, ox, oy, true) {
						augOv.sig, augOv.visible = tsig, true
					}
					return
				}
			}
		}
		hideWin(gui.augWin, &augOv.visible)
		augOv.sig = ""
		return
	}
	if hasToast {
		sig += "|toast:" + toastMsg
	}
	if sig == augOv.sig && augOv.visible {
		return
	}
	cv, ox, oy := renderAugLabelsWithToast(cards, tv, gw, gh, toastMsg)
	if cv == nil {
		return
	}
	if layeredShow(gui.augWin, cv, ox, oy, true) {
		augOv.sig, augOv.visible = sig, true
	}
}

// renderHotkeyToast 渲染 F8/F9 2 秒无焦点顶部轻量状态提示胶囊(零抢焦点)。
func renderHotkeyToast(msg string, gh int, alphaMode int) *canvas {
	if msg == "" || gh <= 0 {
		return nil
	}
	H := float64(gh)
	fs := int(math.Max(12, math.Min(24, 0.0135*H)))
	tw, th := textSize(msg, fs, true)
	padX := fs * 4 / 3
	padY := max(6, fs/2)
	w, h := tw+padX*2, th+padY*2
	if w <= 0 || h <= 0 || w > 2400 || h > 200 {
		return nil
	}
	cv := newCanvas(w, h)
	border, fg := cGold2, cGold1
	switch {
	case strings.Contains(msg, "黑屏") || strings.Contains(msg, "未检测") || strings.Contains(msg, "失败"):
		border, fg = cAmber, cAmber
	case strings.Contains(msg, "成功") || strings.Contains(msg, "恢复") || strings.Contains(msg, "隐藏"):
		border, fg = cBlue2, cBlue1
	}
	bg := rgba4{0.015, 0.045, 0.07, overlayPanelAlpha(alphaMode)}
	cv.fillRound(0, 0, float64(w), float64(h), float64(h)/2, bg)
	cv.strokeRound(0.75, 0.75, float64(w)-0.75, float64(h)-0.75, float64(h)/2, 1.5, border)
	cv.text((w-tw)/2, (h-th)/2, msg, fs, true, fg)
	return cv
}

type augCard struct {
	l, t, r, b int // 卡片矩形(屏幕坐标)
	label      string
	best       bool
	weak       bool
	reason     []augLine // 推荐卡: 卡片下部横幅
	textB      int       // 卡面描述文字最低处(屏幕坐标, 0 = 不知道), 横幅不能盖过它
	reroll     bool      // 建议刷新这张(卡下面的刷新按钮旁边标出来)
	also       bool      // 和推荐卡差不多, 也可以选
	badges     []string  // 卡底官方只读信号(潜力组合/额外强化/近期上新)
}

// augLine 横幅里的一行: kind 0 结论(大字) / 1 理由 / 2 次要(小字灰) / 3 提醒(琥珀色);
// prio 越小越重要, 横幅放不下时先丢 prio 大的(显示顺序不变)
type augLine struct {
	text string
	kind int
	prio int
}

// thinkView 推理面板(画在三张卡右边的空白处)
type thinkView struct {
	res       thinkResult
	names     []string
	ests      []float64
	grades    []string   // 合规隐胜率模式的档位字母(S/A/B/C/D)
	badges    [][]string // 每张卡的卡底官方信号
	also      []bool     // 和推荐卡差不多的(面板里名字用青色)
	band      string     // 本局乐队 id(面板底部的乐队提醒, bandadvice.go)
	hideWR    bool       // 合规仅显示档位(隐藏胜率)
	alphaMode int
	scaleMode int
	x, y      int // 左上角(屏幕坐标)
	w         int
}

func augOverlayCards() ([]augCard, *thinkView, int, int, string) {
	cards, tv, gw, gh, sig, _ := augOverlayCardsWithWhy()
	return cards, tv, gw, gh, sig
}

func augOverlayCardsWithWhy() ([]augCard, *thinkView, int, int, string, string) {
	flags := lcuAutoGet()
	if flags.NoOverlay {
		return nil, nil, 0, 0, "", ""
	}
	ok, why, h, orgX, orgY, orgW, orgH, champ, cs := augOverlaySnapshot(*flagDev)
	hideWhy := why
	if len(cs) == 0 {
		if ok {
			hideWhy = "卡没有位置"
		}
		if pc, gw, gh, sig := pentaOverlayCards(); len(pc) > 0 { // 五杀乐队技能卡(pentaui.go)
			return pc, nil, gw, gh, sig, ""
		}
		return nil, nil, 0, 0, "", hideWhy
	}
	if h != 0 {
		x, y, w, hh, okr := clientRect(h)
		if !okr || x != orgX || y != orgY || w != orgW || hh != orgH || !gameIsForeground(h) {
			hideWhy = "游戏窗口变了或不在前台"
			return nil, nil, 0, 0, "", hideWhy
		}
	}
	// 第几屏(每次都记, 用来数屏和扣掉刷新池里见过的卡)
	var ids []string
	for _, c := range cs {
		ids = append(ids, c.ID)
	}
	round := noteScreen(ids)
	// 推荐和文字只按「这几张卡 + 刷新按钮状态 + 已选 + 第几屏 + 覆层显示偏好」算一次, 之后每次只更新位置:
	// 三选一开着时对手在买装备、自己在涨钱, 出装计划/局势每秒都在变, 跟着重算会让推荐文字一直变(用户 10-16、10-18 反馈)
	key := augContentKeyWithFlags(cs, round, champ, flags)
	augFrozen.Lock()
	ct := augFrozen.c
	if augFrozen.key != key || ct == nil {
		prev := augFrozen.key
		ct = buildAugContentWithFlags(cs, round, champ, flags)
		augFrozen.key, augFrozen.c = key, ct
		augFrozen.Unlock()
		augContentChanged(prev, key, ct)
	} else {
		augFrozen.Unlock()
	}
	tv := ct.placeThink(cs, orgX, orgY, orgW, orgH)
	noteAugShown(ct.cs, tv, round) // 即使隐藏右侧对比面板, 仍向 decisions.go 写入完整推理记录
	if flags.HideThinkPanel {
		tv = nil
	}
	var cards []augCard
	var sig strings.Builder
	fmt.Fprintf(&sig, "ui:%v,%v,%d,%d|", flags.HideWinRate, flags.HideThinkPanel, flags.OverlayAlpha, flags.OverlayScale)
	for i, c := range cs {
		cd := ct.cards[i]
		cd.l, cd.t, cd.r, cd.b = orgX+c.CardL, orgY+c.CardT, orgX+c.CardR, orgY+c.CardB
		cd.textB = 0
		if c.TextB > c.CardT {
			cd.textB = orgY + c.TextB
		}
		cards = append(cards, cd)
		fmt.Fprintf(&sig, "%d,%d,%d,%d,%s,%v,%v,%v;", cd.l, cd.t, cd.r, cd.b, cd.label, cd.reason, cd.reroll, cd.badges)
	}
	if tv != nil {
		fmt.Fprintf(&sig, "think:%d,%d,%d,%v,%s,%v", tv.x, tv.y, tv.w, tv.res.Steps, tv.res.Conflict, tv.badges)
	}
	return cards, tv, orgW, orgH, sig.String(), ""
}

// augFrozen 当前这组卡算好的推荐内容(见 augOverlayCards)
var augFrozen struct {
	sync.Mutex
	key string
	c   *augContent
}

// augChangeLog 同一屏里标注内容变了就记一行(为什么变: 卡/刷新按钮/已选/第几屏), 每局最多 40 行 —— 用户说「信息乱跳」时看这个
var augChangeLog struct {
	sync.Mutex
	game int64
	n    int
	best string
}

func augContentChanged(prev, key string, ct *augContent) {
	best := ""
	for i, c := range ct.cs {
		if c.Best {
			best = itoa(i+1) + ":" + c.Name
		}
	}
	game := session.GameID()
	augChangeLog.Lock()
	defer augChangeLog.Unlock()
	if augChangeLog.game != game {
		augChangeLog.game, augChangeLog.n, augChangeLog.best = game, 0, ""
	}
	if prev == "" || augChangeLog.n >= 40 {
		augChangeLog.best = best
		return
	}
	pf, kf := strings.Split(prev, "|"), strings.Split(key, "|")
	var why []string
	names := []string{"对局", "英雄", "库", "第几屏", "已选", "装备/阵容/流派/显示", "卡"}
	for i := range kf {
		if i < len(pf) && i < len(names) && pf[i] != kf[i] {
			if names[i] == "卡" {
				why = append(why, "卡/刷新按钮 "+pf[i]+" → "+kf[i])
			} else {
				why = append(why, names[i]+" "+pf[i]+" → "+kf[i])
			}
		}
	}
	augChangeLog.n++
	changed := ""
	if best != augChangeLog.best {
		changed = ", 推荐 " + augChangeLog.best + " → " + best
	}
	augChangeLog.best = best
	logf("aug: 标注重算(%s)%s", strings.Join(why, "; "), changed)
}

type augContent struct {
	cs    []augChoice // 加了分轮修正、标了推荐的卡(和显示顺序一致)
	tv    *thinkView  // 内容; 位置每次按卡片重算
	cards []augCard   // 只有文字和标记; 矩形每次填
}

// augContentKey 决定推荐内容的输入(默认读取当前配置开关)。
func augContentKey(cs []augChoice, round, champ int) string {
	return augContentKeyWithFlags(cs, round, champ, lcuAutoGet())
}

// augContentKeyWithFlags 决定推荐内容的输入: 对局/英雄/库/第几屏/已选/覆层显示偏好 + 每张卡(卡位、哪张、刷新按钮状态、贴纸、卡底信号)
func augContentKeyWithFlags(cs []augChoice, round, champ int, flags lcuAutoFlags) string {
	game, picked, items, itemsOK, nAlly, nEnemy, vid, _ := session.AugContentInputs(champ)
	gen := ""
	db := curDB()
	if db != nil {
		gen = db.Generated
	}
	// 自己的成装(买了/卖了成装, 装备前提会变)、手选流派、装备/阵容从不知道变知道、显示开关切换: 这些要重算;
	// 金币、对手的装备每秒在变, 不进键(推荐卡的统计部分不依赖它们, 机制理由按刚打开时的局势写)
	var finals []string
	for _, it := range items {
		id := strconv.Itoa(it)
		if db != nil && db.Items[id] != nil && db.Items[id].Final {
			finals = append(finals, id)
		}
	}
	sort.Strings(finals)
	prefs := getChampPrefs(champ)
	bans := slices.Clone(prefs.BanItems)
	sort.Strings(bans)
	ctxKey := fmt.Sprintf("%v/%v/%v/%s/%s/%s/st:%s/pf:%s:%s:%s/ui:%v:%v:%d:%d",
		itemsOK, nAlly > 0, nEnemy > 0, vid, strings.Join(finals, ","), headlinerNow(),
		flags.BuildStyle, prefs.LockVariant, prefs.PrefBoot, strings.Join(bans, ","),
		flags.HideWinRate, flags.HideThinkPanel, flags.OverlayAlpha, flags.OverlayScale)
	var b strings.Builder
	fmt.Fprintf(&b, "%d|%d|%s|%d|%s|%s|", game, champ, gen, round, picked, ctxKey)
	for _, c := range cs {
		fmt.Fprintf(&b, "%d:%s:%d:%v:%s:%s;", c.Slot, c.ID, c.Reroll, c.Ambig, c.Sticker, strings.Join(c.Badges, ","))
	}
	return b.String()
}

// placeThink 推理面板放在三张卡右边(按现在的卡片位置)
func (ct *augContent) placeThink(cs []augChoice, orgX, orgY, orgW, orgH int) *thinkView {
	if ct.tv == nil {
		return nil
	}
	tv := *ct.tv
	maxR, minT := 0, 1<<30
	for _, c := range cs {
		maxR, minT = max(maxR, orgX+c.CardR), min(minT, orgY+c.CardT)
	}
	pw := int(0.28 * float64(orgH))
	tv.x, tv.y, tv.w = maxR+int(0.03*float64(orgH)), minT, pw
	if tv.x+pw > orgX+orgW-int(0.01*float64(orgH)) { // 右边放不下(窄屏): 只用卡片上的横幅
		tv.w = 0
	}
	return &tv
}

// augGradeLetter 将海克斯估计表现(或档位兜底)映射为 S/A/B/C/D 档位字母(单调于 Est-Mean, 供合规隐胜率模式用)。
func augGradeLetter(c augChoice) (string, bool) {
	if c.Ambig {
		return "", true
	}
	if c.Est > 0 {
		base := c.Mean
		if base <= 0 {
			base = 0.50
		}
		d := c.Est - base
		switch {
		case d >= 0.025:
			return "S", false
		case d >= 0.010:
			return "A", false
		case d >= -0.008:
			return "B", false
		case d >= -0.022:
			return "C", true
		default:
			return "D", true
		}
	}
	t := c.Tier
	if t <= 0 {
		t = c.GTier
	}
	switch t {
	case 1:
		return "S", false
	case 2:
		return "A", false
	case 3:
		return "B", false
	case 4:
		return "C", true
	case 5:
		return "D", true
	}
	return "", true
}

// buildAugContent 算推荐、标签、理由横幅、刷新建议(读取当前配置开关)。
func buildAugContent(in []augChoice, round, champ int) *augContent {
	return buildAugContentWithFlags(in, round, champ, lcuAutoGet())
}

// buildAugContentWithFlags 算推荐、标签、理由横幅、刷新建议(cs 会被复制, 不改调用方的; HideWinRate 仅改文案不改底层估值 V 排序)
func buildAugContentWithFlags(in []augChoice, round, champ int, flags lcuAutoFlags) *augContent {
	cs := append([]augChoice(nil), in...)
	hideWR := flags.HideWinRate
	// 分轮修正(同一张卡在第 1 屏和第 4 屏选, 胜率能差好几个点)
	if db := curDB(); db != nil && round > 0 {
		for i := range cs {
			if cs[i].Est > 0 {
				adj := stageAdj(db.Augments[cs[i].ID], round)
				cs[i].Est = clampP(cs[i].Est + adj)
				cs[i].StageAdj = adj
			}
		}
	}
	markBest(cs)
	ctx := augContextNow(champ)
	// 数据为主: 推荐 = 估计胜率最高; 知识库覆盖了英雄和至少两张卡时, 胜率差不多的按本局情况改推, 并写机制理由
	var tv *thinkView
	if th := augThink(cs, ctx, ctx.ally, ctx.enemy); th.Covered && th.Best >= 0 {
		for i := range cs {
			cs[i].Best = i == th.Best
		}
		tv = &thinkView{
			res:       th,
			band:      headlinerNow(),
			hideWR:    hideWR,
			alphaMode: flags.OverlayAlpha,
			scaleMode: flags.OverlayScale,
		}
		for _, c := range cs {
			tv.names = append(tv.names, c.Name)
			tv.ests = append(tv.ests, c.Est)
			g, _ := augGradeLetter(c)
			tv.grades = append(tv.grades, g)
			tv.badges = append(tv.badges, slices.Clone(c.Badges))
		}
	}
	also := alsoOK(cs, tv)
	if tv != nil {
		tv.also = also
	}
	reroll, rerollBest := rerollAdviceEV(cs, tv, ctx.champ, round, ctx)
	ct := &augContent{cs: cs, tv: tv}
	for i, c := range cs {
		cd := augCard{best: c.Best, reroll: reroll[i], also: also[i], badges: slices.Clone(c.Badges)}
		cd.label, cd.weak = augPillMode(c, hideWR)
		grade, _ := augGradeLetter(c)
		if also[i] && (c.Est > 0 || (hideWR && grade != "")) {
			if hideWR {
				if grade != "" {
					cd.label = "也可以 · " + grade + " 档"
				} else {
					cd.label = "也可以"
				}
			} else {
				cd.label = fmt.Sprintf("也可以 · %.1f%%", c.Est*100)
			}
		}
		if tv != nil && i < len(tv.res.Combo) && tv.res.Combo[i] != "" && (c.Est > 0 || (hideWR && grade != "")) { // 和已选凑成社区组合/陷阱
			if hideWR {
				if grade != "" {
					cd.label = tv.res.Combo[i] + " · " + grade + " 档"
				} else {
					cd.label = tv.res.Combo[i]
				}
			} else {
				cd.label = fmt.Sprintf("%s · %.1f%%", tv.res.Combo[i], c.Est*100)
			}
			cd.weak = tv.res.Combo[i] == "陷阱"
		}

		if c.Best {
			if hideWR {
				cd.label = "★ 值得考虑"
				if grade != "" {
					cd.label = "★ 值得考虑 · " + grade + " 档"
				}
			} else {
				cd.label = "★ 推荐"
				if c.Est > 0 {
					cd.label = fmt.Sprintf("★ 推荐 · %.1f%%", c.Est*100) // 和另外两张卡顶上是同一个数
				}
			}
			var others []augChoice
			for j, o := range cs {
				if j != i {
					others = append(others, o)
				}
			}
			cd.reason = augReasonMode(c, others, max(0, 3-len(cs)), ctx, hideWR)
			if tv != nil {
				cd.reason = thinkBanner(tv, i, cd.reason)
			}
			if _, up := commandLineUp(cs); up != "" {
				txt := "命令行乐队: 这屏第一次刷新会升一档稀有度"
				rerollCache.Lock()
				if rerollCache.upOK {
					txt += "(刷新建议已算进去)"
				}
				rerollCache.Unlock()
				cd.reason = append(cd.reason, augLine{txt, 3, 1})
			}
			if rerollBest { // 期望值上推荐卡自己也值得刷(兜底卡和它差不多)
				cd.reason = append(cd.reason, augLine{"这张也可以先刷: 有差不多的兜底, 刷出更好的机会大", 3, 2})
			}
			if n := countTrue(also); n > 0 && len(cd.reason) > 0 && (tv == nil || tv.res.Switch == "") { // 有和它差不多的: 结论换成「按习惯选」, 推荐理由降一行
				head := "这两张差不多, 按你的习惯选"
				if n >= 2 {
					head = "这三张差不多, 按你的习惯选"
				}
				rest := cd.reason[1:]
				if old := cd.reason[0].text; !strings.HasPrefix(old, "机制上") && !strings.HasPrefix(old, "三张都") && !strings.HasPrefix(old, "本英雄") {
					rest = append([]augLine{{old, 1, 1}}, rest...) // 具体理由留着(降一行)
				}
				cd.reason = append([]augLine{{head, 0, 0}}, rest...)
			}
		}
		if f := augPatchFlag(c.ID); f != "" {
			cd.label = f + " · " + cd.label
		}
		if st := stickerOf(c.Sticker); st != nil { // 心之钢贴纸(heartsteel.go): 已算进估值
			cd.label += " · 贴纸" + st.name
			if c.Best {
				if hideWR {
					cd.reason = append(cd.reason, augLine{"带贴纸「" + st.name + "」: " + sanitizeHideWRText(st.desc) + "(已计入评估)", 1, 1})
				} else {
					cd.reason = append(cd.reason, augLine{"带贴纸「" + st.name + "」: " + st.desc + "(已算进推荐)", 1, 1})
				}
			}
		}
		ct.cards = append(ct.cards, cd)
	}
	return ct
}

// alsoOK 和推荐卡差不多、也可以选的卡: 没被排除, 且估计胜率差不到 1 个点(固定阈值: 合并后的 sd 只是条件误差,
// 1.64 倍 sd 会宽到 2 个多点)。这种时候硬分高下没意义, 按玩家习惯选
func alsoOK(cs []augChoice, tv *thinkView) []bool {
	out := make([]bool, len(cs))
	best := -1
	for i, c := range cs {
		if c.Best {
			best = i
		}
	}
	if best < 0 {
		return out
	}
	b := cs[best]
	for i, c := range cs {
		if i == best || c.Ambig || c.Est <= 0 || b.Est <= 0 {
			continue
		}
		if tv != nil && len(tv.res.V) == len(cs) && tv.res.V[i] > 0 && tv.res.V[best] > 0 {
			hard := len(tv.res.Excluded) == len(cs) && tv.res.Excluded[i]
			out[i] = !hard && within1pp(tv.res.V[best], tv.res.V[i]) // 统一估值差不到 1 个点(确实吃不到收益的不算)
			continue
		}
		if tv != nil && len(tv.res.Excluded) == len(cs) && tv.res.Excluded[i] {
			continue
		}
		out[i] = within1pp(b.Est, c.Est)
	}
	return out
}

func countTrue(bs []bool) int {
	n := 0
	for _, b := range bs {
		if b {
			n++
		}
	}
	return n
}

// rerollAdviceEV 期望值决策(auground.go): 每张能刷的卡, 刷它(之后继续最优)比现在直接选最好的多出 ≥0.2 个点才建议。
// 按本局情况/社区组合改推的推荐卡不建议刷(推荐它的理由不在胜率里); 没有英雄数据时退回 rerollAdvice。
// 返回 每张是否建议刷 / 推荐卡自己是否建议刷
func rerollAdviceEV(cs []augChoice, tv *thinkView, champ *dbChamp, round int, ctx augCtx) ([]bool, bool) {
	adv := make([]bool, len(cs))
	best := -1
	for i, c := range cs {
		if c.Best {
			best = i
		}
	}
	if best < 0 || champ == nil || champ.ABase <= 0 || len(cs) == 0 {
		return rerollAdvice(cs, tv), false
	}
	vals := make([]float64, len(cs))
	can := make([]bool, len(cs))
	for i, c := range cs {
		vals[i] = c.Est
		if vals[i] <= 0 {
			vals[i] = champ.ABase // 没数据(新卡): 按英雄平均
		}
		if tv != nil && len(tv.res.V) == len(cs) && tv.res.V[i] > 0 {
			vals[i] = tv.res.V[i] // 统一估值(含情境修正), 和推荐用的是同一个数
		} else if tv != nil && len(tv.res.Excluded) == len(cs) && tv.res.Excluded[i] {
			vals[i] = math.Min(vals[i], champ.ABase-0.02) // 没数据又吃不到收益
		}
		if c.Ambig { // 认不准是哪张: 不能当可靠的兜底(否则可能建议刷掉唯一可靠的好卡)
			vals[i] = math.Min(vals[i], champ.ABase-0.02)
		}
		can[i] = c.Reroll == 1 && !c.Ambig
	}
	seen := seenAugs()
	base, upRarity := commandLineUp(cs)
	var sig strings.Builder
	var its []string
	for id := range ctx.owned {
		its = append(its, id)
	}
	for id := range ctx.plan {
		its = append(its, "p"+id)
	}
	sort.Strings(its)
	fmt.Fprintf(&sig, "%s|%d|%s|%d|%s|%s|%s|", champ.Key, round, curDB().Generated, len(seen), upRarity, strings.Join(ctx.picked, ","), strings.Join(its, ",")) // 库/见过的卡/乐队/已选/出装变了都要重算
	for i, c := range cs {
		fmt.Fprintf(&sig, "%s:%.4f:%v:%s;", c.ID, vals[i], can[i], c.Sticker)
	}
	rerollCache.Lock()
	gain := rerollCache.gain
	if rerollCache.sig != sig.String() || len(gain) != len(cs) {
		adj := poolAdjFunc(ctx)
		pool := rerollPool(champ, base, round, seen, adj)
		var up []float64
		if upRarity != "" {
			up = rerollPool(champ, upRarity, round, seen, adj)
		}
		bonus := make([]float64, len(cs))
		for i, c := range cs {
			if st := stickerOf(c.Sticker); st != nil { // 贴纸跟着卡位: 刷出来的新卡也带着(和估值同一个数)
				bonus[i] = stickerValue(st, champ)
			}
		}
		gain = rerollEVSlots(vals, can, pool, up, bonus)
		rerollCache.upOK = upRarity != "" && len(up) >= 5 && len(pool) >= 5
		rerollCache.sig, rerollCache.gain = sig.String(), gain
	}
	rerollCache.Unlock()
	// 只标最值得先刷的那一张(三张都标「建议刷新」看着像识别乱了; 刷完一张会重算, 还值得刷就再标下一张)
	top := -1
	for i := range cs {
		if can[i] && gain[i] >= 0.002 && (top < 0 || gain[i] > gain[top]) {
			top = i
		}
	}
	if top >= 0 {
		adv[top] = true
	}
	return adv, adv[best]
}

// commandLineUp 命令行乐队(每屏第一次刷新升一档稀有度): 本屏原稀有度(多数卡的稀有度, 升过档的那张不算)和
// 下一次刷新会升到的稀有度。第一次刷新已经用掉(有刷新按钮用掉了 / 有张卡比原稀有度高)、有按钮看不出、棱彩屏、
// 不是命令行乐队: 升档为空
func commandLineUp(cs []augChoice) (base, up string) {
	cnt := map[string]int{}
	for _, c := range cs {
		cnt[c.Rarity]++
	}
	for r, n := range cnt {
		if n > cnt[base] || (n == cnt[base] && rarityRank(r) < rarityRank(base)) {
			base = r
		}
	}
	if headlinerNow() != "CommandLine" || nextRarity(base) == base || base == "" {
		return base, ""
	}
	for _, c := range cs {
		if c.Reroll != 1 || rarityRank(c.Rarity) > rarityRank(base) {
			return base, ""
		}
	}
	return base, nextRarity(base)
}

func rarityRank(r string) int {
	switch r {
	case "silver":
		return 1
	case "gold":
		return 2
	case "prismatic":
		return 3
	}
	return 0
}

// rerollAdvice 哪几张建议刷新(简单规则, 没有英雄数据时用)。每轮每张卡能刷一次、刷出同稀有度的另一张(出现过的不会再出现),
// 刷掉一张你本来就不会选的卡没有损失, 还多一次抽到更好的机会; 所以: 推荐卡不刷, 明显不如推荐卡的刷,
// 和推荐卡差不多的(胜率差不到 1 个点、或胜率更高但按本局情况没推它的)留着当备选。刷新按钮已用掉/看不出的不提示
func rerollAdvice(cs []augChoice, tv *thinkView) []bool {
	adv := make([]bool, len(cs))
	best := -1
	for i, c := range cs {
		if c.Best {
			best = i
		}
	}
	if best < 0 {
		return adv
	}
	b := cs[best]
	for i, c := range cs {
		if i == best || c.Ambig || c.Reroll != 1 {
			continue
		}
		excluded := tv != nil && len(tv.res.Excluded) == len(cs) && tv.res.Excluded[i]
		worse := b.Est > 0 && c.Est > 0 && c.Est < b.Est && !within1pp(b.Est, c.Est) // 没有胜率数据不算「更差」
		if excluded {
			worse = true // 吃不到收益
		} else if c.Est > 0 && c.Est > b.Est { // 推荐是按本局情况改推的: 胜率更高的那张是真备选
			worse = false
		}
		adv[i] = worse
	}
	return adv
}

// augPill 卡片顶边的小标签(默认显示胜率包装, 兼容已有调用与测试)。
func augPill(c augChoice) (string, bool) {
	return augPillMode(c, false)
}

// augPillMode 卡片顶边的小标签: hideWR=false 显示估计胜率; hideWR=true 合规仅显示 S/A/B/C/D 档位。
func augPillMode(c augChoice, hideWR bool) (string, bool) {
	if hideWR {
		if c.Ambig {
			return "无法确定", true
		}
		if g, weak := augGradeLetter(c); g != "" {
			return g + " 档", weak
		}
		return "无数据", true
	}
	switch {
	case c.Ambig:
		return "无法确定", true
	case c.Est > 0 && c.N > 0:
		return fmt.Sprintf("胜率 %.1f%%", c.Est*100), c.Est < c.Mean-0.01
	case c.Est > 0:
		return fmt.Sprintf("胜率约 %.1f%%", c.Est*100), c.Est < c.Mean-0.01
	case c.Mean == 0 && c.Tier > 0:
		return fmt.Sprintf("本英雄 T%d", c.Tier), c.Tier >= 4
	case c.Mean == 0 && c.GTier > 0:
		return fmt.Sprintf("全局 T%d", c.GTier), c.GTier >= 4
	}
	return "无数据", true
}

// augCtx 写理由用到的局内状态快照
type augCtx struct {
	champ  *dbChamp
	ally   []int           // 队友(不含自己)
	enemy  []int           // 对面(局内接口给了才有)
	picked []string        // 推测已选(三选一时点了哪张卡, 未经确认)
	owned  map[string]bool // 已有成装
	plan   map[string]bool // 推荐出装里还没买的
}

func augContextNow(champID int) augCtx {
	champID, picked, ally, enemy := session.AugOfferContext(champID)
	ctx := augCtx{champ: champByID(champID), ally: ally, enemy: enemy, picked: picked, owned: map[string]bool{}, plan: map[string]bool{}}
	if p := computeItemPlan(); p != nil && p.Champ == ctx.champ {
		for _, r := range p.Rows {
			if r.State == "owned" {
				ctx.owned[r.ID] = true
			} else {
				ctx.plan[r.ID] = true
			}
		}
	}
	return ctx
}

// augReason 推荐卡横幅的统计部分(默认含胜率包装, 兼容既有测试)。
func augReason(b augChoice, others []augChoice, missing int, ctx augCtx) []augLine {
	return augReasonMode(b, others, missing, ctx, false)
}

// augReasonMode 推荐卡横幅的统计部分(短, 最多三四行): 结论 → 和第二名比 → 装备前提 → 三件套。
// hideWR=true 时隐藏全部 % 胜率数字并改用档位/综合表现措辞。
// kind: 0 结论(大字) 1 普通 2 次要(灰) 3 提醒(琥珀色); prio 越小越先保留(放不下从大的丢)
func augReasonMode(b augChoice, others []augChoice, missing int, ctx augCtx, hideWR bool) []augLine {
	db := curDB()
	nm := func(c augChoice) string { return "「" + c.Name + "」" }
	var L []augLine
	add := func(kind, prio int, f string, a ...any) { L = append(L, augLine{fmt.Sprintf(f, a...), kind, prio}) }
	if b.Est <= 0 { // 英雄没有胜率数据: markBest 按档位选的
		if b.Tier > 0 {
			if hideWR {
				add(0, 0, "本英雄档位靠前(T%d)", b.Tier)
			} else {
				add(0, 0, "本英雄档位最高(T%d)", b.Tier)
			}
		} else {
			if hideWR {
				add(0, 0, "全局档位靠前(T%d)", b.GTier)
			} else {
				add(0, 0, "全局档位最高(T%d)", b.GTier)
			}
		}
		if hideWR {
			add(2, 5, "这个英雄暂无细分数据, 参考档位")
		} else {
			add(2, 5, "这个英雄没有海克斯胜率数据")
		}
	} else {
		if hideWR {
			add(0, 0, "本英雄综合表现靠前")
		} else {
			add(0, 0, "本英雄胜率最高")
		}
		// 和胜率第二高的比(三张卡顶上显示的是同一个估计胜率); 推荐由推理决定时可能更低, 两个方向都要说对
		var ru *augChoice
		for i := range others {
			if o := others[i]; !o.Ambig && o.Est > 0 && (ru == nil || o.Est > ru.Est) {
				ru = &others[i]
			}
		}
		if ru != nil {
			d := b.Est - ru.Est
			sd := math.Hypot(augSD(b), augSD(*ru))
			if hideWR {
				switch {
				case d >= 1.64*sd:
					add(1, 1, "表现明显高于%s", nm(*ru))
				case d >= 0.002:
					add(1, 1, "表现略高于%s(差距较小)", nm(*ru))
				case d > -0.002:
					add(1, 1, "表现和%s接近", nm(*ru))
				case -d >= 1.64*sd:
					add(3, 1, "纯数据上%s表现更高", nm(*ru))
				default:
					add(3, 1, "纯数据上%s略高(差距较小)", nm(*ru))
				}
			} else {
				switch {
				case d >= 1.64*sd:
					add(1, 1, "胜率比%s高 %.1f%%", nm(*ru), d*100)
				case d >= 0.002:
					add(1, 1, "胜率比%s高 %.1f%%(误差内)", nm(*ru), d*100)
				case d > -0.002:
					add(1, 1, "胜率和%s差不多", nm(*ru))
				case -d >= 1.64*sd:
					add(3, 1, "胜率上%s高 %.1f%%", nm(*ru), -d*100)
				default:
					add(3, 1, "胜率上%s略高 %.1f%%(误差内)", nm(*ru), -d*100)
				}
			}
		}
	}
	switch augPatchFlag(b.ID) {
	case "新卡":
		if hideWR {
			add(3, 2, "新卡, 尚无本版本统计评级")
		} else {
			add(3, 2, "新卡, 还没有这个版本的胜率数据")
		}
	case "本版改动":
		if hideWR {
			add(3, 2, "这个版本改过, 评级参考旧版本")
		} else {
			add(3, 2, "这个版本改过, 胜率还是旧版本的")
		}
	}
	// 点名装备: 有没有、在不在推荐出装里
	if a := db.Augments[b.ID]; a != nil && len(a.Items) > 0 && db.Items[a.Items[0]] != nil {
		have, plan := "", ""
		for _, id := range a.Items {
			if it := db.Items[id]; it != nil {
				if ctx.owned[id] && have == "" {
					have = it.Name
				} else if ctx.plan[id] && plan == "" {
					plan = it.Name
				}
			}
		}
		switch {
		case have != "":
			add(1, 2, "你已有【%s】, 吃得到效果", have)
		case plan != "":
			if hideWR {
				add(1, 2, "【%s】在预设出装里", plan)
			} else {
				add(1, 2, "【%s】在推荐出装里", plan)
			}
		default:
			add(3, 2, "需要【%s】, 出装里没有", db.Items[a.Items[0]].Name)
		}
	}
	// 和(推测)已选的历史高胜率三件套(只是筛选后的历史样本, 不参与排序)
	if t, _, lack := augTrioFor(ctx, b.ID); t != nil {
		if hideWR {
			if len(lack) == 0 {
				add(1, 3, "和已选的凑成热门三件套")
			} else {
				add(1, 3, "差%s凑成热门三件套", strings.Join(lack, ""))
			}
		} else {
			if len(lack) == 0 {
				add(1, 3, "和已选的凑成三件套(历史 %.0f%%)", t.WR*100)
			} else {
				add(1, 3, "差%s凑成三件套(历史 %.0f%%)", strings.Join(lack, ""), t.WR*100)
			}
		}
	}
	if missing > 0 {
		add(2, 4, "%d 张没认出, 没参与比较", missing)
	}
	return L
}

// augTrioFor 本英雄历史高胜率三件套里, 含 id 且和(推测)已选海克斯交集最多的一组;
// 返回 另外两张的名字 / 其中还没选的; 没交集返回 nil
func augTrioFor(ctx augCtx, id string) (*dbTrio, []string, []string) {
	if ctx.champ == nil || len(ctx.picked) == 0 {
		return nil, nil, nil
	}
	db := curDB()
	picked := map[string]bool{}
	for _, p := range ctx.picked {
		picked[p] = true
	}
	var best *dbTrio
	bestHit := 0
	for i, t := range ctx.champ.Trios {
		in, hit := false, 0
		for _, x := range t.IDs {
			in = in || x == id
			if picked[x] && x != id {
				hit++
			}
		}
		if in && hit > bestHit {
			best, bestHit = &ctx.champ.Trios[i], hit
		}
	}
	if best == nil {
		return nil, nil, nil
	}
	var names, lack []string
	for _, x := range best.IDs {
		if x == id {
			continue
		}
		n := x
		if a := db.Augments[x]; a != nil {
			n = a.Name
		}
		names = append(names, "「"+n+"」")
		if !picked[x] {
			lack = append(lack, "「"+n+"」")
		}
	}
	return best, names, lack
}

func renderAugLabels(cards []augCard, tv *thinkView, gw, gh int) (*canvas, int, int) {
	return renderAugLabelsWithToast(cards, tv, gw, gh, "")
}

func renderAugLabelsWithToast(cards []augCard, tv *thinkView, gw, gh int, toastMsg string) (*canvas, int, int) {
	H := float64(gh)
	f := lcuAutoGet()
	alphaMode, scaleMode := f.OverlayAlpha, f.OverlayScale
	if tv != nil {
		alphaMode, scaleMode = tv.alphaMode, tv.scaleMode
	}
	us := overlayUserScale(scaleMode)
	fs := int(math.Max(12, math.Min(32, 0.017*H*us)))
	tagFS := int(math.Max(10, math.Min(26, 0.0118*H*us)))
	const margin = 24 // 外发光留边
	minX, minY, maxX, maxY := math.MaxInt32, math.MaxInt32, math.MinInt32, math.MinInt32
	hasBest := false
	cardsLeft, cardsRight := math.MaxInt32, math.MinInt32
	rerollTW, _ := textSize("← 建议刷新", tagFS, true)
	rerollPW := rerollTW + tagFS
	for _, c := range cards {
		topPad := fs * 2
		if len(c.badges) > 0 {
			topPad += tagFS*2 + 10 // 给顶上方的卡底官方只读信号胶囊留空
		}
		cx := (c.l + c.r) / 2
		pf := fs
		if c.best {
			pf = fs * 6 / 5
		}
		ptw, _ := textSize(c.label, pf, true)
		halfPW := (ptw+int(float64(pf)*1.3))/2 + 4
		cardL := min(c.l-margin, cx-halfPW)
		cardR := max(c.r+margin, cx+halfPW)
		if len(c.badges) > 0 {
			btw, _ := textSize(strings.Join(c.badges, " · "), tagFS, true)
			halfBW := (btw+tagFS)/2 + 4
			cardL = min(cardL, cx-halfBW)
			cardR = max(cardR, cx+halfBW)
		}
		minX, minY = min(minX, cardL), min(minY, c.t-topPad)
		maxX, maxY = max(maxX, cardR), max(maxY, c.b+margin)
		cardsLeft, cardsRight = min(cardsLeft, c.l), max(cardsRight, c.r)
		if c.reroll { // 刷新按钮旁的标签
			rx := cx + int(0.039*H) + rerollPW + 4
			maxX = max(maxX, rx)
			maxY = max(maxY, c.b+int(0.075*H))
		}
		hasBest = hasBest || c.best
	}
	var toastCV *canvas
	var toastX, toastY int
	if toastMsg != "" {
		if tc := renderHotkeyToast(toastMsg, gh, alphaMode); tc != nil {
			toastCV = tc
			toastX = (cardsLeft+cardsRight)/2 - tc.w/2
			toastY = minY - tc.h - 8
			minX = min(minX, toastX)
			maxX = max(maxX, toastX+tc.w)
			minY = min(minY, toastY)
		}
	}
	var panel *canvas
	if tv != nil && tv.w > 0 {
		panel = renderThinkPanel(tv, H)
		maxX, maxY = max(maxX, tv.x+panel.w), max(maxY, tv.y+panel.h)
		minY = min(minY, tv.y)
	}
	w, h := maxX-minX, maxY-minY
	if w <= 0 || h <= 0 || w > 6000 || h > 3000 || w*h > 6_000_000 {
		return nil, 0, 0
	}
	cv := newCanvas(w, h)
	cyan := func(a float32) rgba4 { return rgba4{cBlue2.r, cBlue2.g, cBlue2.b, a} }
	pill := func(cx, top float64, text string, f int, bg, border, fg rgba4) float64 {
		tw, th := textSize(text, f, true)
		pw, ph := float64(tw)+float64(f)*1.3, float64(th)+float64(f)*0.4
		px, py := cx-pw/2, top-ph*0.55 // 骑在卡片顶边上
		cv.fillRound(px, py, px+pw, py+ph, ph/2, bg)
		if border.a > 0 {
			cv.strokeRound(px, py, px+pw, py+ph, ph/2, 1.5, border)
		}
		cv.text(int(px+(pw-float64(tw))/2), int(py+(ph-float64(th))/2), text, f, true, fg)
		return py
	}
	drawBadges := func(cx, aboveY float64, badges []string) {
		if len(badges) == 0 {
			return
		}
		text := strings.Join(badges, " · ")
		tw, th := textSize(text, tagFS, true)
		pw, ph := float64(tw)+float64(tagFS)*1.0, float64(th)+float64(tagFS)*0.36
		px, py := cx-pw/2, aboveY-ph-5
		if py < 1 {
			py = 1
		}
		cv.fillRound(px, py, px+pw, py+ph, ph/2, rgba4{0.05, 0.04, 0.015, 0.88})
		cv.strokeRound(px, py, px+pw, py+ph, ph/2, 1.2, cAmber)
		cv.text(int(px+(pw-float64(tw))/2), int(py+(ph-float64(th))/2), text, tagFS, true, cAmber)
	}
	for _, c := range cards {
		l, t, r, b := float64(c.l-minX), float64(c.t-minY), float64(c.r-minX), float64(c.b-minY)
		if c.reroll { // 卡下面刷新按钮的右边: 「← 建议刷新」(按钮中心约在卡底下方 0.041H, 半宽 0.031H)
			bx, byc := (l+r)/2+0.031*H+0.008*H, b+0.041*H
			tw, th := textSize("← 建议刷新", tagFS, true)
			pw, ph := float64(tw)+float64(tagFS)*1.0, float64(th)+float64(tagFS)*0.45
			cv.fillRound(bx, byc-ph/2, bx+pw, byc+ph/2, ph/2, rgba4{0.03, 0.03, 0.02, 0.88})
			cv.strokeRound(bx, byc-ph/2, bx+pw, byc+ph/2, ph/2, 1.5, cAmber)
			cv.text(int(bx+(pw-float64(tw))/2), int(byc-float64(th)/2), "← 建议刷新", tagFS, true, cAmber)
		}
		if !c.best {
			if c.also { // 和推荐卡差不多: 不压暗, 一圈细青边
				cv.strokeRound(l-1, t-1, r+1, b+1, 14, 2, cyan(0.75))
				py := pill((l+r)/2, t, c.label, fs, rgba4{cBlack.r, cBlack.g, cBlack.b, 0.86}, cyan(0.9), cBlue2)
				drawBadges((l+r)/2, py, c.badges)
				continue
			}
			if hasBest { // 其它卡压暗一点, 推荐卡更跳出来(仍看得清字)
				cv.fillRound(l, t, r, b, 12, rgba4{0, 0, 0, 0.32})
			}
			col := cGold1
			if c.weak {
				col = cGrey1
			}
			py := pill((l+r)/2, t, c.label, fs, rgba4{cBlack.r, cBlack.g, cBlack.b, 0.86}, cGold4, col)
			drawBadges((l+r)/2, py, c.badges)
			continue
		}
		// 推荐卡: 外发光 + 边框贴着卡片外沿
		for i, a := range []float32{0.10, 0.18, 0.30} {
			d := float64(12 - i*4)
			cv.strokeRound(l-d, t-d, r+d, b+d, 14+d, 6, cyan(a))
		}
		cv.strokeRound(l-1, t-1, r+1, b+1, 14, 3.5, cyan(0.95))
		py := pill((l+r)/2, t, c.label, fs*6/5, cyan(0.97), rgba4{}, cBlack)
		drawBadges((l+r)/2, py, c.badges)
		if len(c.reason) > 0 {
			top := t + (b-t)*0.70 // 不知道描述到哪时, 最多用卡高下面 30%
			if c.textB > 0 {
				top = float64(c.textB-minY) + 0.010*H
			}
			drawAugBanner(cv, c.reason, l, t, r, b, top, H, us, alphaMode)
		}
	}
	if panel != nil {
		cv.blit(panel, tv.x-minX, tv.y-minY)
	}
	if toastCV != nil {
		cv.blit(toastCV, toastX-minX, toastY-minY)
	}
	return cv, minX, minY
}

// drawAugBanner 推荐卡下部的理由: 不画框, 卡片内框底部往上渐隐的暗色衬底 + 一条带菱形的细分隔线,
// 下面是结论(大字, 最多两行)和一两行小字。顶不超过 top(卡面描述文字下方); 放不下的低优先级行丢掉,
// 连结论都放不下就骑在卡片底边上
func drawAugBanner(cv *canvas, lines []augLine, l, t, r, b, top, H, userScale float64, alphaMode int) {
	if userScale <= 0 {
		userScale = 1
	}
	fsz := [4]int{
		int(math.Max(13, 0.0150*H*userScale)),
		int(math.Max(11, 0.0112*H*userScale)),
		int(math.Max(10, 0.0100*H*userScale)),
		int(math.Max(11, 0.0112*H*userScale)),
	}
	cols := [4]rgba4{cBlue2, {0.80, 0.88, 0.88, 1}, cGrey1, cAmber}
	kindOf := func(k int) int { return max(0, min(3, k)) }
	bx0, bx1 := l+(r-l)*0.07, r-(r-l)*0.07
	gap := float64(fsz[1]) * 0.45
	pad := float64(fsz[1]) * 0.9
	maxW := int(bx1 - bx0 - pad)
	by1 := b - (b-t)*0.06 // 卡片内框底边之上
	maxH := by1 - top
	shade := rgba4{0.01, 0.035, 0.055, overlayPanelAlpha(alphaMode)}
	parts := make([][]string, len(lines))
	need := make([]float64, len(lines))
	for i, ln := range lines {
		k := kindOf(ln.kind)
		parts[i] = wrapText(ln.text, fsz[k], maxW)
		if k == 0 && len(parts[i]) > 2 {
			parts[i] = parts[i][:2]
		}
		need[i] = float64(len(parts[i])) * (float64(fsz[k]) + gap)
		if k == 0 && i+1 < len(lines) {
			need[i] += gap * 0.6 // 结论和下面的小字之间多空一点
		}
	}
	order := make([]int, len(lines))
	for i := range order {
		order[i] = i
	}
	sort.SliceStable(order, func(x, y int) bool { return lines[order[x]].prio < lines[order[y]].prio })
	if len(order) > 0 && pad*2+need[order[0]] > maxH { // 描述下面连结论都放不下: 结论一行骑在卡片底边上
		i := order[0]
		f := fsz[kindOf(lines[i].kind)]
		hh := pad*1.2 + float64(f)
		y0 := b - hh/2
		cv.fillRound(bx0, y0, bx1, y0+hh, hh/2, shade)
		cv.strokeRound(bx0, y0, bx1, y0+hh, hh/2, 1.5, rgba4{cBlue2.r, cBlue2.g, cBlue2.b, 0.8})
		if len(parts[i]) > 0 {
			lw, lh := textSize(parts[i][0], f, true)
			cv.text(int((bx0+bx1)/2)-lw/2, int(y0+(hh-float64(lh))/2), parts[i][0], f, true, cols[kindOf(lines[i].kind)])
		}
		return
	}
	keep := make([]bool, len(lines))
	used := pad * 2
	for k, i := range order {
		if len(parts[i]) == 0 || (k > 0 && used+need[i] > maxH) {
			continue
		}
		keep[i] = true
		used += need[i]
	}
	by0 := by1 - used
	// 衬底: 上沿往上渐隐, 和卡面融在一起
	fade := pad * 1.6
	cv.vgrad(bx0, by0-fade, bx1, by0+pad*0.5, 0, rgba4{shade.r, shade.g, shade.b, 0}, shade)
	cv.fillRound(bx0, by0+pad*0.5-1, bx1, by1, 6, shade)
	// 分隔线 + 菱形
	ly := by0 + pad*0.15
	mid := (bx0 + bx1) / 2
	cyan := func(a float32) rgba4 { return rgba4{cBlue2.r, cBlue2.g, cBlue2.b, a} }
	cv.fillRect(bx0+(bx1-bx0)*0.12, ly, mid-7, ly+1.2, cyan(0.55))
	cv.fillRect(mid+7, ly, bx1-(bx1-bx0)*0.12, ly+1.2, cyan(0.55))
	cv.diamond(mid, ly+0.6, 4, cyan(0.9))
	y := by0 + pad
	for i, ln := range lines {
		if !keep[i] {
			continue
		}
		k := kindOf(ln.kind)
		for _, p := range parts[i] {
			lw, _ := textSize(p, fsz[k], k == 0)
			cv.text(int(mid)-lw/2, int(y), p, fsz[k], k == 0, cols[k])
			y += float64(fsz[k]) + gap
		}
		if k == 0 {
			y += gap * 0.6
		}
	}
}

// ---------- 已选海克斯(按点击推断) ----------

var augClick struct {
	sync.Mutex
	slot int    // 点的卡位(0..2, 按位置)
	id   string // 点的那张卡
	at   time.Time
	down bool
	// 诊断: 这一轮三选一期间看到的左键按下次数 / 最后一次的位置 / 有没有落在卡上
	downs, lastX, lastY int
	inCard              bool
}

// augClickLoop 三选一界面打开时每 30ms 看一次鼠标左键, 记下最后点了哪张卡
func augClickLoop() {
	for {
		time.Sleep(30 * time.Millisecond)
		active, rects, ids, slots := augClickTargets()
		st, _, _ := procGetAsyncKeyState.Call(0x01)
		down := st&0x8000 != 0
		if !active { // 不在三选一时也跟着按键状态(否则在这期间松开, 下一次按下会被当成一直按着)
			augClick.Lock()
			augClick.down = down
			augClick.Unlock()
			time.Sleep(100 * time.Millisecond)
			continue
		}
		augClick.Lock()
		if down && !augClick.down {
			var pt winPoint
			procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			augClick.downs++
			augClick.lastX, augClick.lastY = int(pt.X), int(pt.Y)
			for i, r := range rects {
				if int(pt.X) >= r[0] && int(pt.X) <= r[2] && int(pt.Y) >= r[1] && int(pt.Y) <= r[3] {
					augClick.slot, augClick.id, augClick.at = slots[i], ids[i], time.Now()
					augClick.inCard = true
				}
			}
		}
		augClick.down = down
		augClick.Unlock()
	}
}

// augOfferClosed 三选一界面消失时调用: 最近点过的那张卡 = 选中的海克斯
// augOfferClosed 三选一收起: 按最后点的卡记已选。点的卡位如果正在换卡确认中(刷新后马上点了新卡), 取那个卡位最新读到的
func augOfferClosed(choices []augChoice, latest [3]string) {
	augClick.Lock()
	id, slot, at := augClick.id, augClick.slot, augClick.at
	downs, lx, ly, inCard := augClick.downs, augClick.lastX, augClick.lastY, augClick.inCard
	augClick.at, augClick.downs, augClick.inCard = time.Time{}, 0, false
	augClick.Unlock()
	switch { // 诊断(已选海克斯一直记不到): 是读不到鼠标, 还是坐标对不上
	case downs == 0:
		logf("aug: 三选一收起, 期间没读到鼠标左键(游戏以管理员身份运行时读不到; 可试试也用管理员身份运行 HexKit)")
	case !inCard:
		var rs [][4]int
		for _, c := range choices {
			rs = append(rs, [4]int{c.CardL, c.CardT, c.CardR, c.CardB})
		}
		logf("aug: 三选一收起, 读到 %d 次左键但都不在卡上: 最后一次 (%d,%d) 卡框(相对游戏画面) %v", downs, lx, ly, rs)
	}
	if slot >= 0 && slot < 3 && latest[slot] != "" {
		id = latest[slot]
	}
	name := ""
	if a := curDB().Augments[id]; a != nil {
		name = a.Name
	}
	if at.IsZero() || time.Since(at) > 20*time.Second || name == "" {
		prior := session.AugPicked()
		decisionOffer("", prior) // 没记到点了哪张: 照样记下这一屏(赛后用战绩补「选了哪张」)
		return
	}
	prior, added := session.AppendAugPicked(id)
	logf("aug: 记录已选海克斯 %s", name)
	if added {
		decisionOffer(id, prior) // 在收起这一刻取快照(异步可能配上下一轮的卡)
	}
}

// augPatchFlag 新版本当天的标记: 新出的卡「新卡」, 这个版本改过描述的「本版改动」(胜率数据是旧版本的)
func augPatchFlag(id string) string {
	db := curDB()
	a := db.Augments[id]
	if a == nil {
		return ""
	}
	cur := minorPatch(db.DDragon)
	switch {
	case a.Since != "" && a.Since == cur:
		return "新卡"
	case a.Changed != "" && a.Changed == cur:
		return "本版改动"
	}
	return ""
}
