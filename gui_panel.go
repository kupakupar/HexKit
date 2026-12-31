// gui_panel.go — 原生控制面板(LoL 客户端风格, 自绘分层窗口, 多页签 + 滚轮视口 + 偏好与快捷设置)
//
// 选人阶段自动出现在客户端旁边: 英雄强度(按模式分海克斯/大乱斗口径)、板凳席(含唯一前排保护、点击直换)、
// 摇骰子、流派横向对比与锁定、核心/出门/偏好鞋/屏蔽情境装、技能加点、召唤师技能、符文/海克斯推荐。
// 局外支持「图鉴速查」(gui_panel_browse.go) 与「复盘诊断」(gui_panel_review.go) 及快捷设置抽屉。
// 标题栏可拖动; 托盘图标左键显示/隐藏; 全程复用 guiWndProc, 0 新增 syscall.NewCallback。
package main

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"
)

const (
	panelTabSelect = 0
	panelTabBrowse = 1
	panelTabReview = 2
)

type panelHit struct {
	x0, y0, x1, y1 int
	tip            string
	act            func()
	drag           bool
}

var panel struct {
	pressed         int // 鼠标按下时所在的按钮(松开时同一个按钮才执行)
	visible         bool
	userHidden      bool
	placed          bool
	lastPhase       string
	scale           float64
	hits            []panelHit
	hover           int
	sig             string
	tracking        bool
	titleH          int
	w, h            int
	tab             int // 0 选人 / 1 图鉴速查 / 2 复盘诊断
	scrollY         int
	maxScroll       int
	settingsOpen    bool // 快捷设置抽屉
	compareVariants bool // 流派横向对比小视图
}

var panelMsg struct {
	sync.Mutex
	text string
	err  bool
	at   time.Time
}

func setPanelMsg(text string, isErr bool) {
	panelMsg.Lock()
	panelMsg.text, panelMsg.err, panelMsg.at = text, isErr, time.Now()
	panelMsg.Unlock()
}

var (
	panelSyncMu sync.Mutex
	panelDirty  atomic.Bool
)

type panelUIState struct {
	tab             int
	scrollY         int
	settingsOpen    bool
	compareVariants bool
}

func panelStateSnap() panelUIState {
	panelSyncMu.Lock()
	defer panelSyncMu.Unlock()
	return panelUIState{
		tab:             panel.tab,
		scrollY:         panel.scrollY,
		settingsOpen:    panel.settingsOpen,
		compareVariants: panel.compareVariants,
	}
}

func panelStateUpdate(fn func(*panelUIState)) {
	panelSyncMu.Lock()
	st := panelUIState{
		tab:             panel.tab,
		scrollY:         panel.scrollY,
		settingsOpen:    panel.settingsOpen,
		compareVariants: panel.compareVariants,
	}
	fn(&st)
	panel.tab, panel.scrollY, panel.settingsOpen, panel.compareVariants = st.tab, st.scrollY, st.settingsOpen, st.compareVariants
	panelSyncMu.Unlock()
	panelDirty.Store(true)
}

func panelInvalidate() { panelDirty.Store(true) }

func panelVisible() bool { return panel.visible }

func panelTabName() string {
	switch panelStateSnap().tab {
	case panelTabBrowse:
		return "browse"
	case panelTabReview:
		return "review"
	default:
		return "select"
	}
}

func panelSettingsOpen() bool { return panelStateSnap().settingsOpen }

func panelSetTabByName(name string) {
	tab := panelTabSelect
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "browse", "codex":
		tab = panelTabBrowse
	case "review", "stats":
		tab = panelTabReview
	}
	panelStateUpdate(func(st *panelUIState) {
		st.tab = tab
		st.scrollY = 0
		st.settingsOpen = false
	})
}

// panelShowManual 托盘/第二实例触发的显示隐藏
func panelShowManual(show bool) {
	panel.userHidden = !show
	if show {
		panel.visible = true
		panelInvalidate()
		panelRender()
	} else {
		hideWin(gui.panel, &panel.visible)
		panel.hover, panel.pressed, panel.tracking = -1, -1, false
	}
}

type panelSnap struct {
	phase     string
	mayhem    bool
	inGame    bool
	connected bool
	lcuErr    string
	me        *dbChamp
	ally      []int
	variant   string
	bench     []benchChamp
	benchOn   bool
	rerolls   int
	rerollOK  bool
	queue     int
}

func takePanelSnap() panelSnap {
	sn := session.Snapshot()
	s := panelSnap{phase: sn.Phase, inGame: sn.InGame, lcuErr: sn.LCUErr, connected: sn.LCUErr == "",
		ally: sn.Ally, bench: sn.Bench, benchOn: sn.BenchOn, rerolls: sn.Rerolls,
		rerollOK: sn.RerollOK, queue: sn.QueueID, mayhem: sn.Mayhem}
	s.me = champByID(sn.MyChamp)
	if s.me != nil {
		s.variant = sn.VariantOf(s.me.ID, s.mayhem)
	}
	return s
}

func panelTick() {
	s := takePanelSnap()
	if s.phase != panel.lastPhase {
		if s.phase == "ChampSelect" {
			// 进选人自动切回「选人」页并收起设置抽屉
			panelStateUpdate(func(st *panelUIState) {
				st.tab = panelTabSelect
				st.settingsOpen = false
				st.scrollY = 0
			})
			if !panel.userHidden {
				panel.visible = true
				panel.placed = false
				panelInvalidate()
			}
		}
		if panel.lastPhase == "ChampSelect" {
			panel.userHidden = false
		}
		panel.lastPhase = s.phase
	}
	if s.inGame { // 局内不显示大窗口
		hideWin(gui.panel, &panel.visible)
		panel.hover, panel.pressed = -1, -1
		panel.userHidden = false
		return
	}
	if panel.visible {
		panelRender()
	}
}

// clientWindow LoL 客户端主窗口
func clientWindow() uintptr {
	if _, pid := findProcess("LeagueClientUx.exe"); pid != 0 {
		return largestWindow(pid)
	}
	return 0
}

func panelPlace(w, h int) (int, int) {
	var cr winRect
	have := false
	ref := gui.panel
	if hw := clientWindow(); hw != 0 {
		procGetWindowRect.Call(hw, uintptr(unsafe.Pointer(&cr)))
		have = cr.R-cr.L > 400
		ref = hw // 以客户端所在显示器为准
	}
	_, work := monitorRect(ref)
	if have {
		if int(cr.R)+w+8 <= int(work.R) {
			return int(cr.R) + 8, int(cr.T)
		}
		if int(cr.L)-w-8 >= int(work.L) {
			return int(cr.L) - w - 8, int(cr.T)
		}
	}
	return int(work.R) - w - 16, int(work.T) + 16
}

func panelMaxHeight(sc float64) int {
	want := int(math.Round(780 * sc))
	if gui.panel != 0 {
		_, work := monitorRect(gui.panel)
		if wh := int(work.B-work.T) - int(math.Round(32*sc)); wh > 300 {
			want = min(want, wh)
		}
	}
	return max(int(math.Round(440*sc)), want)
}

func panelRenderSig(s panelSnap, sc float64, msg, tip string) string {
	af := lcuAutoGet()
	var prefSig string
	if s.me != nil {
		pf := getChampPrefs(s.me.ID)
		prefSig = fmt.Sprintf("%s|%s|%v", pf.LockVariant, pf.PrefBoot, pf.BanItems)
	}
	uiSt := panelStateSnap()
	sig := fmt.Sprintf("%v|%s|%v|%d|%v|%v|%v|%d|%v|%s|%s|%d|%.2f|%s|%v|t%d|sy%d|st%v|cp%v|af:%+v|pf:%s|%s|rv%d",
		s.phase, s.variant, s.me != nil, s.queue, s.ally, s.bench, s.benchOn, s.rerolls,
		s.rerollOK, msg, tip, imgGen(), sc, s.lcuErr, s.mayhem,
		uiSt.tab, uiSt.scrollY, uiSt.settingsOpen, uiSt.compareVariants, af, prefSig, browseSig(), reviewCacheGen())
	if db := curDB(); db != nil {
		sig += "|" + db.Generated // 推荐库自更新切换后要重画
	}
	if gp, _ := gamePatch.Load().(string); gp != "" {
		sig += "|" + gp // 取到游戏版本后(推荐库落后时的提醒)要重画
	}
	if s.me != nil {
		sig += s.me.Key
	}
	return sig
}

func panelRender() {
	if !panel.visible {
		return
	}
	s := takePanelSnap()
	sc := dpiScale(gui.panel)
	panelMsg.Lock()
	msg, msgErr, msgAt := panelMsg.text, panelMsg.err, panelMsg.at
	panelMsg.Unlock()
	if time.Since(msgAt) > 6*time.Second {
		msg = ""
	}
	tip := ""
	if panel.hover >= 0 && panel.hover < len(panel.hits) {
		tip = panel.hits[panel.hover].tip
	}
	sig := panelRenderSig(s, sc, msg, tip)
	if !panelDirty.Swap(false) && sig == panel.sig {
		return
	}
	cv, hits := drawPanel(s, sc, msg, msgErr, tip)
	var x, y int
	placing := !panel.placed
	if placing {
		x, y = panelPlace(cv.w, cv.h)
	} else {
		var r winRect
		procGetWindowRect.Call(gui.panel, uintptr(unsafe.Pointer(&r)))
		x, y = int(r.L), int(r.T)
	}
	// 不超出所在显示器的工作区(多屏/缩放后)
	_, work := monitorRect(gui.panel)
	if placing {
		if hw := clientWindow(); hw != 0 {
			_, work = monitorRect(hw)
		}
	}
	x = max(int(work.L), min(x, int(work.R)-cv.w))
	y = max(int(work.T), min(y, int(work.B)-cv.h))
	if !layeredShow(gui.panel, cv, x, y, false) {
		return // 失败不提交状态, 下次重试
	}
	panel.sig, panel.hits, panel.w, panel.h = sig, hits, cv.w, cv.h
	if placing {
		panel.placed = true
	}
	z := hwndNoTopmost
	if s.phase == "ChampSelect" {
		z = hwndTopmost // 选人时盖在客户端上面
	}
	procSetWindowPos.Call(gui.panel, z, 0, 0, 0, 0, swpNoSize|swpNoMove|swpNoActivate)
	panel.visible = true
}

// ---------- 纯逻辑与绘图辅助 ----------

func tierColor(t int) (rgba4, rgba4) {
	switch t {
	case 1:
		return hexc(0xC89B3C, 1), cBlack
	case 2:
		return hexc(0x0AC8B9, 1), cBlack
	case 3:
		return hexc(0x5D7A8C, 1), cGold1
	case 4:
		return hexc(0x5B5A56, 1), hexc(0xD8D2C4, 1)
	}
	return hexc(0x3C3C41, 1), cGrey1
}

// aramTierOf 按普通极地大乱斗(450)胜率推出档位(固定切点, 避免与海克斯档位混用)。
func aramTierOf(wr float64) int {
	switch {
	case wr <= 0:
		return 0
	case wr >= 0.525:
		return 1
	case wr >= 0.50:
		return 2
	case wr >= 0.48:
		return 3
	case wr >= 0.465:
		return 4
	default:
		return 5
	}
}

// augRankGrade 合规隐胜率模式下把海克斯估计胜率/档位映射为 S/A/B/C/D 或 T1~T5(绝不输出 %)。
func augRankGrade(est, base float64, tier int) (string, rgba4, rgba4) {
	if est > 0 && base > 0 {
		d := est - base
		switch {
		case d >= 0.025:
			return "S", hexc(0xC89B3C, 0.96), cBlack
		case d >= 0.008:
			return "A", hexc(0x0A323C, 0.96), cBlue2
		case d >= -0.008:
			return "B", hexc(0x2D404E, 0.96), cGold1
		case d >= -0.022:
			return "C", hexc(0x3C3C41, 0.96), hexc(0xD8D2C4, 1)
		default:
			return "D", hexc(0x1E2328, 0.96), cGrey1
		}
	}
	if tier > 0 {
		bg, fg := tierColor(tier)
		return "T" + strconv.Itoa(tier), bg, fg
	}
	return "-", hexc(0x1E2328, 0.96), cGrey1
}

func drawTierBadge(cv *canvas, x, y int, t int, fs int, prefix string) int {
	label := prefix + "T" + strconv.Itoa(t)
	if t <= 0 {
		label = prefix + "-"
	}
	bg, fg := tierColor(t)
	tw, th := textSize(label, fs, true)
	w := tw + fs/2
	cv.fillRound(float64(x), float64(y), float64(x+w), float64(y+th), 3, bg)
	cv.text(x+fs/4, y, label, fs, true, fg)
	return w
}

func drawAugGradeBadge(cv *canvas, x, y int, est, base float64, tier, fs int) {
	lbl, bg, fg := augRankGrade(est, base, tier)
	tw, th := textSize(lbl, fs, true)
	w, h := float64(tw+fs/2), float64(th)
	cv.fillRound(float64(x), float64(y), float64(x)+w, float64(y)+h, 3, bg)
	cv.text(x+fs/4, y, lbl, fs, true, fg)
}

// panelFormatSkills 从加点序列推出「主升顺序」「前3级」「完整加点」(纯函数, 复用 skillPriority)。
func panelFormatSkills(order []int) (prio, early, full string) {
	if len(order) == 0 {
		return "", "", ""
	}
	keyOf := func(k int) string {
		if k >= 1 && k <= 4 {
			return []string{"", "Q", "W", "E", "R"}[k]
		}
		return "?"
	}
	prio = skillPriority(order)
	var e3, all []string
	for i, k := range order {
		s := keyOf(k)
		if i < 3 {
			e3 = append(e3, s)
		}
		if i < 15 {
			all = append(all, s)
		}
	}
	return prio, strings.Join(e3, "→"), strings.Join(all, " ")
}

func styleLabelShort(s string) string {
	switch s {
	case "aggr":
		return "激进"
	case "bal":
		return "均衡"
	case "safe":
		return "稳健"
	default:
		return "自动"
	}
}

func nextBuildStyle(cur string) string {
	switch cur {
	case "":
		return "aggr"
	case "aggr":
		return "bal"
	case "bal":
		return "safe"
	default:
		return ""
	}
}

type panelPainter struct {
	cv     *canvas
	hits   []panelHit
	W, pad int
	sc     float64
	yOff   int // 视口坐标偏移(bodyTop - scrollY), 用于精准悬停高亮
}

func (p *panelPainter) px(v float64) int { return int(math.Round(v * p.sc)) }

func (p *panelPainter) hover(x0, y0, x1, y1 int) bool {
	if panel.hover < 0 || panel.hover >= len(panel.hits) {
		return false
	}
	h := panel.hits[panel.hover]
	return h.x0 == x0 && h.y0 == y0+p.yOff && h.x1 == x1 && h.y1 == y1+p.yOff
}

func (p *panelPainter) button(x, y, w, h int, label string, act func(), tip string) {
	hv := p.hover(x, y, x+w, y+h)
	top, bot := hexc(0x1E2328, 1), hexc(0x1E2328, 1)
	border, fg := cGold4, hexc(0xCDBE91, 1)
	if hv {
		top, bot, border, fg = hexc(0x1E2328, 1), hexc(0x3A3424, 1), cGold2, cGold1
	}
	p.cv.vgrad(float64(x), float64(y), float64(x+w), float64(y+h), 2, top, bot)
	p.cv.strokeRound(float64(x)+0.5, float64(y)+0.5, float64(x+w)-0.5, float64(y+h)-0.5, 2, 1.5, border)
	tw, th := textSize(label, p.px(12), true)
	p.cv.text(x+(w-tw)/2, y+(h-th)/2, label, p.px(12), true, fg)
	p.hits = append(p.hits, panelHit{x, y, x + w, y + h, tip, act, false})
}

func (p *panelPainter) chip(x, y int, label string, active bool, act func(), tip string) (int, int) {
	fs := p.px(10.5)
	tw, th := textSize(label, fs, true)
	w, h := tw+p.px(12), th+p.px(6)
	bg, bd, fg := hexc(0x151D26, 0.85), cGrey2, cGrey1
	if active {
		bg, bd, fg = hexc(0x2A2618, 1), cGold2, cGold1
	} else if p.hover(x, y, x+w, y+h) {
		bd, fg = cGold4, cGold1
	}
	p.cv.fillRound(float64(x), float64(y), float64(x+w), float64(y+h), 2, bg)
	p.cv.strokeRound(float64(x)+0.5, float64(y)+0.5, float64(x+w)-0.5, float64(y+h)-0.5, 2, 1, bd)
	p.cv.text(x+p.px(6), y+p.px(3), label, fs, true, fg)
	p.hits = append(p.hits, panelHit{x, y, x + w, y + h, tip, act, false})
	return w, h
}

func (p *panelPainter) icon(x, y, size int, src, tip string, act func(), hl rgba4) {
	p.iconStyled(x, y, size, src, tip, act, hl, 1, false)
}

func (p *panelPainter) iconStyled(x, y, size int, src, tip string, act func(), hl rgba4, alpha float32, gray bool) {
	p.cv.fillRect(float64(x), float64(y), float64(x+size), float64(y+size), hexc(0x010A13, 1))
	p.cv.image(x, y, getIcon(src, size), alpha, gray)
	b := cGold5
	if hl.a > 0 {
		b = hl
	}
	if act != nil && p.hover(x, y, x+size, y+size) {
		b = cGold2
	}
	p.cv.strokeRound(float64(x)-0.5, float64(y)-0.5, float64(x+size)+0.5, float64(y+size)+0.5, 1, 1.5, b)
	p.hits = append(p.hits, panelHit{x, y, x + size, y + size, tip, act, false})
}

func (p *panelPainter) section(y int, title, sub string) int {
	p.cv.diamond(float64(p.pad+p.px(3)), float64(y+p.px(8)), float64(p.px(3.5)), cGold2)
	tw, _ := p.cv.text(p.pad+p.px(12), y, title, p.px(12.5), true, cGold1)
	x := p.pad + p.px(12) + tw + p.px(8)
	if sub != "" {
		sw, _ := p.cv.text(x, y+p.px(2), sub, p.px(10), false, cGrey15)
		x += sw + p.px(8)
	}
	if x < p.W-p.pad {
		p.cv.fillRect(float64(x), float64(y)+float64(p.px(9)), float64(p.W-p.pad), float64(y)+float64(p.px(9))+1, rgba4{cGold5.r, cGold5.g, cGold5.b, 0.8})
	}
	return y + p.px(23)
}

func (p *panelPainter) toggleRow(y int, label, sub string, checked bool, act func(), tip string) int {
	h := p.px(28)
	if sub != "" {
		h = p.px(38)
	}
	bg := hexc(0x0D1B2A, 0.65)
	if p.hover(p.pad, y, p.W-p.pad, y+h) {
		bg = hexc(0x182A3C, 0.92)
	}
	p.cv.fillRound(float64(p.pad), float64(y), float64(p.W-p.pad), float64(y+h), 3, bg)
	boxS := p.px(14)
	bx, by := p.pad+p.px(8), y+(h-boxS)/2
	if checked {
		p.cv.fillRound(float64(bx), float64(by), float64(bx+boxS), float64(by+boxS), 2, cBlue2)
		p.cv.text(bx+p.px(2), by-p.px(1), "✓", p.px(11), true, cBlack)
	} else {
		p.cv.strokeRound(float64(bx)+0.5, float64(by)+0.5, float64(bx+boxS)-0.5, float64(by+boxS)-0.5, 2, 1.2, cGold4)
	}
	tx := bx + boxS + p.px(8)
	if sub == "" {
		p.cv.text(tx, y+p.px(6), label, p.px(11.5), true, cGold1)
	} else {
		p.cv.text(tx, y+p.px(4), label, p.px(11.5), true, cGold1)
		p.cv.text(tx, y+p.px(20), sub, p.px(9.5), false, cGrey1)
	}
	p.hits = append(p.hits, panelHit{p.pad, y, p.W - p.pad, y + h, tip, act, false})
	return y + h + p.px(5)
}

// sliceBodyCanvas 把已绘内容画布按 [scrollY, scrollY+viewH) 裁成视口画布, 并平移裁剪热点。
func sliceBodyCanvas(full *canvas, hits []panelHit, viewH, scrollY int) (*canvas, []panelHit, int) {
	totalH := full.h
	maxScroll := max(0, totalH-viewH)
	if scrollY > maxScroll {
		scrollY = maxScroll
	}
	if scrollY < 0 {
		scrollY = 0
	}
	outH := min(viewH, totalH)
	out := newCanvas(full.w, outH)
	copy(out.px, full.px[scrollY*full.w*4:(scrollY+outH)*full.w*4])
	var vis []panelHit
	for _, h := range hits {
		ny0, ny1 := h.y0-scrollY, h.y1-scrollY
		if ny1 <= 0 || ny0 >= outH {
			continue
		}
		h.y0 = max(0, ny0)
		h.y1 = min(outH, ny1)
		vis = append(vis, h)
	}
	return out, vis, totalH
}

// ---------- 公共海克斯推荐区块(选人页与图鉴英雄详情页共用, 严格遵守 HideWinRate) ----------

func drawChampAugSection(p *panelPainter, db *recoDB, c *dbChamp, y int, hideWR bool, onClickAug func(id string)) int {
	byWR := c.ABase > 0
	sub := "按本英雄估计胜率 · 局内三选一会自动标注"
	if hideWR {
		sub = "按本英雄综合档位 · 局内三选一自动标注"
	} else if !byWR {
		sub = "本英雄 tier · 局内三选一会自动标注"
	}
	y = p.section(y, "海克斯推荐", sub)
	type ar struct {
		id  string
		t   int
		est float64
	}
	for _, rar := range []string{"prismatic", "gold", "silver"} {
		var l []ar
		seen := map[string]bool{}
		addAug := func(id string) {
			if a := db.Augments[id]; a != nil && a.Rarity == rar && !seen[id] {
				seen[id] = true
				_, est, _ := augEstimate(c, db, id)
				l = append(l, ar{id, c.Aug[id], est})
			}
		}
		for id := range c.Aug {
			addAug(id)
		}
		for id := range c.AEst {
			addAug(id)
		}
		sortAugs := func(i, j int) bool {
			if byWR && l[i].est != l[j].est {
				return l[i].est > l[j].est
			}
			ti, tj := l[i].t, l[j].t
			if ti == 0 {
				ti = 9
			}
			if tj == 0 {
				tj = 9
			}
			if ti != tj {
				return ti < tj
			}
			gi, gj := db.Augments[l[i].id].Tier, db.Augments[l[j].id].Tier
			if gi == 0 {
				gi = 9
			}
			if gj == 0 {
				gj = 9
			}
			if gi != gj {
				return gi < gj
			}
			return l[i].id < l[j].id
		}
		sortSlice(len(l), sortAugs, func(i, j int) { l[i], l[j] = l[j], l[i] })
		name, ncol := rarityCNColor(rar)
		p.cv.text(p.pad, y+p.px(8), name, p.px(11), true, ncol)
		x := p.pad + p.px(40)
		as := p.px(30)
		for i, a := range l {
			if i >= 7 {
				break
			}
			ag := db.Augments[a.id]
			var tip string
			if hideWR {
				grade, _, _ := augRankGrade(a.est, c.ABase, a.t)
				tip = fmt.Sprintf("%s · 档位 %s(%s) · %s", ag.Name, grade, augSampleText(c, a.id), ag.Desc)
			} else if byWR && a.est > 0 {
				tip = fmt.Sprintf("%s · 估计胜率 %.1f%%(%s) · %s", ag.Name, a.est*100, augSampleText(c, a.id), ag.Desc)
			} else if a.t > 0 {
				tip = fmt.Sprintf("%s · 本英雄 T%d · %s", ag.Name, a.t, ag.Desc)
			} else {
				tip = ag.Name + " · " + ag.Desc
			}
			var act func()
			if onClickAug != nil {
				aid := a.id
				act = func() { onClickAug(aid) }
			}
			p.icon(x, y, as, augSrc(a.id), tip, act, rgba4{})
			switch {
			case hideWR:
				drawAugGradeBadge(p.cv, x+as-p.px(14), y+as-p.px(11), a.est, c.ABase, a.t, p.px(8))
			case byWR && a.est > 0:
				drawPctBadge(p.cv, x+as-p.px(16), y+as-p.px(11), a.est, c.ABase, p.px(8))
			default:
				drawTierBadge(p.cv, x+as-p.px(14), y+as-p.px(11), a.t, p.px(8), "")
			}
			x += as + p.px(5)
		}
		y += as + p.px(8)
	}
	if cbs := panelCombos(c, p.W-p.pad*2, p.px(26)); len(cbs) > 0 {
		y = p.section(y, "社区组合", "arammayhem.com 整理 · 凑上时局内提示")
		x, as := p.pad, p.px(26)
		for _, cb := range cbs {
			var names []string
			for _, id := range cb.Augs {
				names = append(names, db.Augments[id].Name)
			}
			for _, id := range cb.Augs {
				var act func()
				if onClickAug != nil {
					aid := id
					act = func() { onClickAug(aid) }
				}
				p.icon(x, y, as, augSrc(id), "社区组合: "+strings.Join(names, " + ")+" · "+db.Augments[id].Name+" · "+db.Augments[id].Desc, act, rgba4{})
				x += as + p.px(3)
			}
			x += p.px(14)
		}
		y += as + p.px(8)
	}
	return y
}

// ---------- 快捷设置抽屉 ----------

func drawSettingsDrawer(W, pad, viewH, scrollY, bodyTop int, sc float64) (*canvas, []panelHit, int) {
	px := func(v float64) int { return int(math.Round(v * sc)) }
	full := newCanvas(W, px(1100))
	p := &panelPainter{cv: full, W: W, pad: pad, sc: sc, yOff: bodyTop - scrollY}
	f := lcuAutoGet()
	y := px(6)

	_, hb := p.chip(pad, y, "← 返回面板", false, func() {
		panelStateUpdate(func(st *panelUIState) {
			st.settingsOpen = false
			st.scrollY = 0
		})
	}, "收起快捷设置")
	full.text(pad+px(84), y+px(4), "所有写账号自动化默认关闭", px(10), false, cGrey15)
	y += hb + px(10)

	// 1. 出装风格
	y = p.section(y, "局内出装风格", "影响保命装提前门槛")
	x := pad
	for _, st := range []struct{ k, l, tip string }{
		{"", "自动", "按你最近对局的阵亡比自动判断"},
		{"aggr", "激进", "操作自信, 输出优先"},
		{"bal", "均衡", "默认平衡出装"},
		{"safe", "稳健", "更早补保命/防御装"},
	} {
		k := st.k
		cw, ch := p.chip(x, y, st.l, f.BuildStyle == k, func() {
			lcuAutoUpdate(func(a *lcuAutoFlags) { a.BuildStyle = k })
			setPanelMsg("出装风格已切换为「"+styleLabelShort(k)+"」", false)
			panelInvalidate()
		}, st.tip)
		x += cw + px(6)
		_ = ch
	}
	y += px(30)

	// 2. 合规与局内覆层
	y = p.section(y, "覆层与合规显示", "按 F9 局内可一键显隐左侧出装")
	y = p.toggleRow(y, "合规仅显示档位(隐藏胜率)", "隐藏面板与覆层胜率数字, 改为档位显示", f.HideWinRate, func() {
		nf := lcuAutoUpdate(func(a *lcuAutoFlags) { a.HideWinRate = !a.HideWinRate })
		if nf.HideWinRate {
			setPanelMsg("已开启仅显示档位模式(隐藏胜率)", false)
		} else {
			setPanelMsg("已恢复显示胜率", false)
		}
		panelInvalidate()
	}, "隐藏界面内胜率 %, 改显档位(底层推荐排序不变)")
	y = p.toggleRow(y, "局内左侧装备推荐", "", !f.NoItems, func() {
		lcuAutoUpdate(func(a *lcuAutoFlags) { a.NoItems = !a.NoItems })
		panelInvalidate()
	}, "开启/关闭局内左侧透明出装覆盖层")
	y = p.toggleRow(y, "海克斯三选一标注", "", !f.NoOverlay, func() {
		lcuAutoUpdate(func(a *lcuAutoFlags) { a.NoOverlay = !a.NoOverlay })
		panelInvalidate()
	}, "开启/关闭三选一卡片标注")
	y = p.toggleRow(y, "隐藏右侧「三张对比」面板", "三选一时只保留卡片顶/底标注", f.HideThinkPanel, func() {
		lcuAutoUpdate(func(a *lcuAutoFlags) { a.HideThinkPanel = !a.HideThinkPanel })
		panelInvalidate()
	}, "隐藏三张卡右侧的对比详情面板")
	y = p.toggleRow(y, "血包计时(小地图)", "", !f.NoRelic, func() {
		lcuAutoUpdate(func(a *lcuAutoFlags) { a.NoRelic = !a.NoRelic })
		panelInvalidate()
	}, "开启/关闭小地图血包倒计时")
	y = p.toggleRow(y, "强制无边框(窗口模式铺满)", "", f.ForceBorderless, func() {
		nf := lcuAutoUpdate(func(a *lcuAutoFlags) { a.ForceBorderless = !a.ForceBorderless })
		go borderlessToggled(nf.ForceBorderless)
		panelInvalidate()
	}, "将游戏设为窗口模式并自动去边框铺满显示器")

	// 暗底透明度 + 字号缩放
	full.text(pad, y+px(4), "左侧暗底", px(10.5), false, cGrey1)
	x = pad + px(60)
	for _, al := range []struct {
		v int
		l string
	}{{0, "标准"}, {1, "淡"}, {2, "深"}} {
		v := al.v
		cw, _ := p.chip(x, y, al.l, f.OverlayAlpha == v, func() {
			lcuAutoUpdate(func(a *lcuAutoFlags) { a.OverlayAlpha = v })
			panelInvalidate()
		}, "调节局内左侧出装暗底透明度")
		x += cw + px(6)
	}
	y += px(28)

	full.text(pad, y+px(4), "覆层字号", px(10.5), false, cGrey1)
	x = pad + px(60)
	for _, scOpt := range []struct {
		v int
		l string
	}{{1, "90%"}, {0, "100%"}, {2, "110%"}} {
		v := scOpt.v
		cw, _ := p.chip(x, y, scOpt.l, f.OverlayScale == v, func() {
			lcuAutoUpdate(func(a *lcuAutoFlags) { a.OverlayScale = v })
			panelInvalidate()
		}, "调节局内左侧出装字号缩放(放不下仍一件不省略)")
		x += cw + px(6)
	}
	y += px(32)

	// 3. 对局自动化(全部默认关)
	y = p.section(y, "对局自动化", "默认关闭 · 手动开启后生效")
	y = p.toggleRow(y, "自动接受对局", "", f.Accept, func() {
		lcuAutoUpdate(func(a *lcuAutoFlags) { a.Accept = !a.Accept })
		panelInvalidate()
	}, "找到对局时自动点击接受")
	y = p.toggleRow(y, "弱势英雄自动摇骰子", "当前 T4/T5 且稳定 3 秒时摇一次", f.Reroll, func() {
		lcuAutoUpdate(func(a *lcuAutoFlags) { a.Reroll = !a.Reroll })
		panelInvalidate()
	}, "大乱斗弱势英雄自动摇骰子")
	y = p.toggleRow(y, "对局结束自动开箱", "只合钥匙与开宝箱, 不动精粹/宝石", f.AutoOpen, func() {
		lcuAutoUpdate(func(a *lcuAutoFlags) { a.AutoOpen = !a.AutoOpen })
		panelInvalidate()
	}, "对局结束后自动合成钥匙碎片并开启宝箱")
	y = p.toggleRow(y, "海克斯大乱斗自动续局(单排)", "", f.AutoRequeue, func() {
		lcuAutoUpdate(func(a *lcuAutoFlags) { a.AutoRequeue = !a.AutoRequeue })
		panelInvalidate()
	}, "单排海克斯大乱斗结算后自动回房间并开始下一局")
	y = p.toggleRow(y, "普通大乱斗(450)自动续局(单排)", "", f.AutoRequeueARAM, func() {
		lcuAutoUpdate(func(a *lcuAutoFlags) { a.AutoRequeueARAM = !a.AutoRequeueARAM })
		panelInvalidate()
	}, "单排普通极地大乱斗(450)结算后自动回房间并开始下一局")

	y += px(10)
	return sliceBodyCanvas(full.cropH(y), p.hits, viewH, scrollY)
}

// ---------- 选人页主体 ----------

func drawSelectBody(s panelSnap, W, pad, viewH, scrollY, bodyTop int, sc float64, af lcuAutoFlags, compareVariants bool) (*canvas, []panelHit, int) {
	px := func(v float64) int { return int(math.Round(v * sc)) }
	full := newCanvas(W, px(1700))
	p := &panelPainter{cv: full, W: W, pad: pad, sc: sc, yOff: bodyTop - scrollY}
	db := curDB()
	hideWR := af.HideWinRate
	y := px(8)

	// 状态行 + 快捷出装风格切换胶囊
	status := "客户端未连接"
	if s.connected {
		status = map[string]string{"ChampSelect": "选人中", "Lobby": "房间中", "Matchmaking": "匹配中", "ReadyCheck": "确认对局",
			"EndOfGame": "结算中", "PreEndOfGame": "结算中", "WaitingForStats": "结算中", "None": "大厅"}[s.phase]
		if status == "" {
			status = s.phase
		}
		if s.mayhem {
			status += " · 海克斯大乱斗"
		} else if s.queue == 450 {
			status += " · 极地大乱斗"
		} else if s.queue > 0 {
			status += " · " + modeCN(s.queue, "")
		}
	} else if strings.Contains(s.lcuErr, "not logged") {
		status = "客户端还没登录"
	}
	dot := cRed
	if s.connected {
		dot = cBlue2
	}
	full.diamond(float64(pad)+float64(px(4)), float64(y)+float64(px(8)), float64(px(4)), dot)
	full.text(pad+px(14), y+px(1), status, px(11.5), true, cGold1)

	styleLbl := "风格: " + styleLabelShort(af.BuildStyle) + " ▾"
	stw, _ := textSize(styleLbl, px(10.5), true)
	p.chip(W-pad-stw-px(12), y-px(2), styleLbl, af.BuildStyle != "", func() {
		next := nextBuildStyle(lcuAutoGet().BuildStyle)
		lcuAutoUpdate(func(a *lcuAutoFlags) { a.BuildStyle = next })
		setPanelMsg("出装风格已切换为「"+styleLabelShort(next)+"」", false)
		panelInvalidate()
	}, "点击循环切换出装风格: 自动 / 激进 / 均衡 / 稳健")
	y += px(26)

	if warn := dbStaleNote(false); warn != "" { // 推荐库落后游戏版本
		for _, line := range wrapText(warn, px(11), W-pad*2) {
			full.text(pad, y, line, px(11), false, cAmber)
			y += px(17)
		}
		y += px(6)
	}

	if s.me == nil {
		y = p.section(y, "等待进入选人", "排队时可切换上方页签")
		for _, line := range []string{
			"进入大乱斗选人后，这里会自动显示英雄强度、板凳",
			"推荐(点头像直换)、流派对比、技能加点与海克斯。",
			"局内自动收起大窗：",
			"· 左侧实时出装(F9 一键显隐 · 支持左手小地图避让)",
			"· 三选一卡片自动标注(F8 手动扫描 + 轻反馈)",
		} {
			full.text(pad, y, line, px(11.5), false, cGrey1)
			y += px(19)
		}
		y += px(8)
		bw := (W - pad*2 - px(8)) / 2
		p.button(pad, y, bw, px(28), "打开图鉴速查", func() {
			panelStateUpdate(func(st *panelUIState) {
				st.tab = panelTabBrowse
				st.scrollY = 0
			})
		}, "局外速查 173 英雄与 259 张海克斯强度和曲线")
		p.button(pad+bw+px(8), y, bw, px(28), "查看本机复盘", func() {
			panelStateUpdate(func(st *panelUIState) {
				st.tab = panelTabReview
				st.scrollY = 0
			})
		}, "查看本机海克斯战绩复盘与观测健康诊断")
		y += px(38)
		return sliceBodyCanvas(full.cropH(y), p.hits, viewH, scrollY)
	}

	c := s.me
	prefs := getChampPrefs(c.ID)
	effVID := s.variant
	if prefs.LockVariant != "" { // 与 itemplan.go 保持完全一致: 已锁流派有效时优先显示锁流派
		for _, candV := range c.variantsFor(s.mayhem) {
			if candV.ID == prefs.LockVariant {
				effVID = prefs.LockVariant
				break
			}
		}
	}
	v := c.pickVariant(effVID, s.mayhem)

	// 英雄头(严格区分海克斯 vs 普通大乱斗 450 口径; HideWinRate 时仅显档位与定位)
	ps := px(56)
	full.fillRound(float64(pad)-2, float64(y)-2, float64(pad+ps)+2, float64(y+ps)+2, float64(ps)/2+2, cGold3)
	full.imageRound(pad, y, getIcon(champSrc(c), ps))
	nx := pad + ps + px(12)
	nw, _ := full.text(nx, y+px(2), c.Title, px(19), true, cGold1)
	full.text(nx+nw+px(8), y+px(9), c.Name, px(11), false, cGold2)
	bx := nx
	if s.mayhem {
		if c.Tier > 0 {
			bx += drawTierBadge(full, bx, y+px(33), c.Tier, px(11), "海克斯 ") + px(6)
		}
		if !hideWR && c.CNWR > 0 {
			full.text(bx, y+px(33), fmt.Sprintf("国服海克斯胜率 %.1f%%", c.CNWR*100), px(11), false, cGrey1)
		} else if hideWR {
			full.text(bx, y+px(33), roleCN(c.Class)+" · 仅显档位", px(11), false, cGrey1)
		}
	} else {
		at := aramTierOf(c.ARAMWR)
		if at > 0 {
			bx += drawTierBadge(full, bx, y+px(33), at, px(11), "大乱斗 ") + px(6)
		}
		if !hideWR && c.ARAMWR > 0 {
			full.text(bx, y+px(33), fmt.Sprintf("极地大乱斗胜率 %.1f%%", c.ARAMWR*100), px(11), false, cGrey1)
		} else if hideWR {
			full.text(bx, y+px(33), roleCN(c.Class)+" · 仅显档位", px(11), false, cGrey1)
		}
	}
	y += ps + px(12)

	// 板凳席(接入 Wave 1 benchIsBetter + soleTankWarn + 450 口径)
	if s.phase == "ChampSelect" && (s.benchOn || s.rerollOK) {
		y = p.section(y, "板凳席", "点击头像直接换")
		is := px(42)
		x := pad
		gapTag, gapText := benchCompGap(c, s.ally)
		var better, compFits []string
		anySoleWarn := false
		for _, b := range s.bench {
			bc := champByID(b.ID)
			if bc == nil {
				continue
			}
			hl := rgba4{}
			fill := champFillsGap(bc, gapTag)
			isBetter, soleWarn := benchIsBetter(c, bc, s.ally, s.mayhem)
			isCompFit := !isBetter && benchCompFit(c, bc, gapTag, s.ally)
			bTier := bc.Tier
			if !s.mayhem {
				if at := aramTierOf(bc.ARAMWR); at > 0 {
					bTier = at
				}
			}
			if isBetter {
				hl = cBlue2
				if soleWarn {
					hl = cAmber
					anySoleWarn = true
				}
				tag := fmt.Sprintf("T%d", bTier)
				if soleWarn {
					tag += "·失唯一前排"
				} else if fill != "" {
					tag += "·" + fill
				}
				better = append(better, fmt.Sprintf("%s(%s)", bc.Title, tag))
			} else if isCompFit {
				hl = cGold2
				if bTier > 0 {
					compFits = append(compFits, fmt.Sprintf("%s(T%d)", bc.Title, bTier))
				} else {
					compFits = append(compFits, bc.Title)
				}
			}
			id := b.ID
			var tip string
			if s.mayhem {
				if !hideWR && bc.CNWR > 0 {
					tip = fmt.Sprintf("%s · 海克斯 T%d · 国服胜率 %.1f%% · 点击换成它", bc.Title, bc.Tier, bc.CNWR*100)
				} else {
					tip = fmt.Sprintf("%s · 海克斯 T%d · 点击换成它", bc.Title, bc.Tier)
				}
			} else {
				if !hideWR && bc.ARAMWR > 0 {
					tip = fmt.Sprintf("%s · 极地大乱斗 T%d · 胜率 %.1f%% · 点击换成它", bc.Title, bTier, bc.ARAMWR*100)
				} else {
					tip = fmt.Sprintf("%s · 极地大乱斗 T%d · 点击换成它", bc.Title, bTier)
				}
			}
			if soleWarn {
				tip += " · ⚠ 会换掉队内唯一前排"
			} else if isBetter && fill != "" {
				tip += " · 可" + fill
			} else if isCompFit {
				tip += " · 强度相近可" + fill
			}
			p.icon(x, y, is, champSrc(bc), tip, func() {
				go func() {
					m, err := actionBenchSwap(id)
					setPanelMsg(firstNonEmpty(m, errText(err)), err != nil)
				}()
			}, hl)
			if bTier > 0 {
				drawTierBadge(full, x+px(2), y+is-px(13), bTier, px(9), "")
			}
			if soleWarn {
				full.text(x+is-px(12), y+px(1), "⚠", px(10), true, cAmber)
			}
			x += is + px(6)
			if x+is > W-pad {
				x = pad
				y += is + px(6)
			}
		}
		if len(s.bench) == 0 {
			full.text(pad, y+px(12), "板凳上还没有英雄", px(11), false, cGrey15)
		}
		y += is + px(8)
		if s.rerollOK {
			p.button(pad, y, px(120), px(26), "摇骰子 ×"+strconv.Itoa(s.rerolls), func() {
				go func() {
					m, err := actionReroll()
					setPanelMsg(firstNonEmpty(m, errText(err)), err != nil)
				}()
			}, "消耗一个骰子随机换英雄")
			y += px(32)
		}
		myTier := c.Tier
		modeLbl := "海克斯大乱斗"
		if !s.mayhem {
			modeLbl = "极地大乱斗"
			if at := aramTierOf(c.ARAMWR); at > 0 {
				myTier = at
			}
		}
		advice := ""
		adviceBar, adviceCol := cBlue2, cBlue1
		switch {
		case len(better) > 0:
			advice = "板凳上 " + strings.Join(better, "、") + " 明显更强"
			if anySoleWarn {
				adviceBar, adviceCol = cAmber, cAmber
			}
		case len(compFits) > 0:
			show := compFits
			if len(show) > 2 {
				show = show[:2]
			}
			fillLbl := map[string]string{"tank": "补前排", "ad": "补物理", "ap": "补法伤"}[gapTag]
			advice = gapText + "，板凳 " + strings.Join(show, "、") + " 可" + fillLbl
			adviceBar, adviceCol = cGold2, cGold1
		case myTier >= 4 && s.rerolls > 0:
			advice = c.Title + " 在" + modeLbl + "偏弱(T" + strconv.Itoa(myTier) + ")，可以摇骰子"
		case myTier > 0 && myTier <= 2:
			advice = c.Title + " 是 T" + strconv.Itoa(myTier) + " 强势英雄"
		}
		if advice != "" {
			maxAdvW := W - pad*2 - px(10)
			if tw, _ := textSize(advice, px(11.5), false); tw > maxAdvW {
				rs := []rune(advice)
				for len(rs) > 1 {
					rs = rs[:len(rs)-1]
					cand := string(rs) + "…"
					if cw, _ := textSize(cand, px(11.5), false); cw <= maxAdvW {
						advice = cand
						break
					}
				}
			}
			full.fillRect(float64(pad), float64(y), float64(pad+2), float64(y+px(20)), adviceBar)
			full.text(pad+px(8), y+px(2), advice, px(11.5), false, adviceCol)
			y += px(26)
		}
	}

	if v != nil {
		// 流派标签 + 锁流派 + 横向对比切换
		vs := c.variantsFor(s.mayhem)
		if len(vs) > 0 {
			x := pad
			rowH := px(24)
			for _, vv := range vs {
				label := vv.Tags
				if label == "" {
					label = vv.Name
				}
				w, h := textSize(label, px(11), true)
				w += px(14)
				h += px(8)
				on := vv.ID == v.ID
				if x+w > W-pad {
					x = pad
					y += h + px(5)
				}
				bg, bd, fg := hexc(0x1E2328, 0.6), cGrey2, cGrey1
				if on {
					bg, bd, fg = hexc(0x2A2618, 1), cGold2, cGold1
				} else if p.hover(x, y, x+w, y+h) {
					bd, fg = cGold4, cGold1
				}
				full.fillRect(float64(x), float64(y), float64(x+w), float64(y+h), bg)
				full.strokeRound(float64(x)+0.5, float64(y)+0.5, float64(x+w)-0.5, float64(y+h)-0.5, 0, 1, bd)
				full.text(x+px(7), y+px(4), label, px(11), true, fg)
				vid := vv.ID
				champID, mayhem := c.ID, s.mayhem
				tip := fmt.Sprintf("极地大乱斗统计 · 选取 %.0f%% · 胜率 %.1f%%", vv.PR*100, vv.WR*100)
				if hideWR {
					tip = fmt.Sprintf("极地大乱斗统计 · 约 %d 局", vv.Games)
				}
				if vv.Mode == "mayhem" {
					tip = fmt.Sprintf("海克斯大乱斗实战统计(%s) · 约 %d 局", strings.TrimSpace("OP.GG"+carriedPatch(vv)), vv.Games)
				}
				p.hits = append(p.hits, panelHit{x, y, x + w, y + h, tip, func() {
					session.SelectVariant(champID, mayhem, vid)
					if cur := getChampPrefs(champID).LockVariant; cur != "" && cur != vid {
						_ = setChampLockVariant(champID, "")
						setPanelMsg("已切换流派(原流派锁定已解除)", false)
					}
					panelInvalidate()
				}, false})
				x += w + px(5)
				rowH = h
			}
			// 锁流派按钮 & 对比视图按钮
			locked := prefs.LockVariant == v.ID
			lockLbl := "锁流派"
			lockTip := "锁定当前流派(局内禁止按已买装备自动切流派)"
			if locked {
				lockLbl = "已锁流派"
				lockTip = "当前已锁定该流派 · 点击解除锁定"
			}
			lw, _ := textSize(lockLbl, px(10.5), true)
			if x+lw+px(14) > W-pad {
				x = pad
				y += rowH + px(5)
			}
			champID, curVID, mayhem := c.ID, v.ID, s.mayhem
			cw, _ := p.chip(x, y+px(1), lockLbl, locked, func() {
				if locked {
					_ = setChampLockVariant(champID, "")
					setPanelMsg("已解除流派锁定", false)
				} else {
					session.SelectVariant(champID, mayhem, curVID)
					_ = setChampLockVariant(champID, curVID)
					setPanelMsg("已锁定当前流派(局内不随已买漂移)", false)
				}
				panelInvalidate()
			}, lockTip)
			x += cw + px(5)
			if len(vs) > 1 {
				cmpLbl := "流派对比"
				if compareVariants {
					cmpLbl = "收起对比"
				}
				cmw, _ := textSize(cmpLbl, px(10.5), true)
				if x+cmw+px(14) > W-pad {
					x = pad
					y += rowH + px(5)
				}
				cmpTip := "并排对比当前英雄各流派胜率、局数与核心三件"
				if hideWR {
					cmpTip = "并排对比当前英雄各流派局数与核心三件"
				}
				p.chip(x, y+px(1), cmpLbl, compareVariants, func() {
					panelStateUpdate(func(st *panelUIState) {
						st.compareVariants = !st.compareVariants
					})
				}, cmpTip)
			}
			y += rowH + px(8)

			// 流派横向对比小视图
			if compareVariants && len(vs) > 1 {
				for _, vv := range vs {
					rh := px(36)
					on := vv.ID == v.ID
					bg, bd := hexc(0x0D1B2A, 0.8), cGrey2
					if on {
						bg, bd = hexc(0x1E2018, 0.95), cGold2
					} else if p.hover(pad, y, W-pad, y+rh) {
						bd = cGold4
					}
					full.fillRound(float64(pad), float64(y), float64(W-pad), float64(y+rh), 3, bg)
					full.strokeRound(float64(pad)+0.5, float64(y)+0.5, float64(W-pad)-0.5, float64(y+rh)-0.5, 3, 1, bd)
					nm := vv.Tags
					if nm == "" {
						nm = vv.Name
					}
					full.text(pad+px(7), y+px(4), trimRunes(nm, 10), px(11), true, cGold1)
					wr, games := vv.WR, vv.Games
					if len(vv.Core) > 0 && vv.Core[0].WR > 0 {
						wr, games = vv.Core[0].WR, vv.Core[0].Games
					}
					st := fmt.Sprintf("胜率 %.1f%% · %d场", wr*100, games)
					if hideWR {
						st = fmt.Sprintf("约 %d 场 · 主流核心", games)
					}
					full.text(pad+px(7), y+px(19), st, px(9.5), false, cGrey1)
					// 右侧画核心三件缩略图
					if len(vv.Core) > 0 {
						ms := px(24)
						ids := vv.Core[0].IDs
						if len(ids) > 3 {
							ids = ids[:3]
						}
						rx := W - pad - px(6) - len(ids)*(ms+px(4))
						for _, iid := range ids {
							full.image(rx, y+px(6), getIcon(itemSrc(iid), ms), 1, false)
							full.strokeRound(float64(rx)-0.5, float64(y+px(6))-0.5, float64(rx+ms)+0.5, float64(y+px(6)+ms)+0.5, 1, 1, cGold5)
							rx += ms + px(4)
						}
					}
					vid, cid, mayhem := vv.ID, c.ID, s.mayhem
					p.hits = append(p.hits, panelHit{pad, y, W - pad, y + rh, "点击切换到流派「" + nm + "」", func() {
						session.SelectVariant(cid, mayhem, vid)
						if cur := getChampPrefs(cid).LockVariant; cur != "" && cur != vid {
							_ = setChampLockVariant(cid, "")
							setPanelMsg("已切换流派(原流派锁定已解除)", false)
						}
						panelInvalidate()
					}, false})
					y += rh + px(4)
				}
				y += px(4)
			}
		}

		// 核心出装
		if len(v.Core) > 0 {
			src := "极地大乱斗统计 · 最常见组合"
			if v.Mode == "mayhem" {
				src = "海克斯实战" + carriedPatch(v) + " · 最常见组合"
			}
			coreSub := fmt.Sprintf("%s · 胜率 %.1f%% · %d 场", src, v.Core[0].WR*100, v.Core[0].Games)
			if hideWR {
				coreSub = fmt.Sprintf("%s · %d 场", src, v.Core[0].Games)
			}
			y = p.section(y, "核心出装", coreSub)
			is := px(40)
			x := pad
			for i, id := range v.Core[0].IDs {
				if i > 0 {
					full.text(x-px(2), y+is/2-px(8), "›", px(14), true, cGold4)
					x += px(10)
				}
				it := db.Items[id]
				name := id
				if it != nil {
					name = it.Name + " · " + itoa(it.Gold) + " 金币"
				}
				p.icon(x, y, is, itemSrc(id), name, nil, rgba4{})
				x += is + px(6)
			}
			y += is + px(9)
			if combo, cost := startCombo(v); len(combo) > 0 {
				full.text(pad, y+px(7), "出门装", px(11), false, cGrey15)
				x := pad + px(52)
				ss := px(28)
				for _, st := range combo {
					tip := itemName(st[0]) + " · " + itoa(itemGold(st[0])) + " 金币"
					p.icon(x, y, ss, itemSrc(st[0]), tip, nil, rgba4{})
					if st[1] != "1" {
						full.text(x+ss-px(12), y+ss-px(12), "×"+st[1], px(9.5), true, cGold1)
					}
					x += ss + px(5)
				}
				full.text(x+px(4), y+px(7), fmt.Sprintf("共 %d 金币 · 选取 %.0f%%", cost, v.Start[0].PR*100), px(10), false, cGrey15)
				y += ss + px(8)
			}

			// 鞋子(点击可设/取消本机偏好鞋)
			var boots []statRow
			for _, r := range v.Boots {
				dup := false
				for _, x := range v.Core[0].IDs {
					dup = dup || (len(r.IDs) > 0 && r.IDs[0] == x)
				}
				if !dup {
					boots = append(boots, r)
				}
			}
			if len(boots) > 0 {
				full.text(pad, y+px(7), "鞋子", px(11), false, cGrey15)
				x := pad + px(52)
				ss := px(28)
				for i, r := range boots {
					if i >= 5 || len(r.IDs) == 0 {
						break
					}
					bid := r.IDs[0]
					isPref := prefs.PrefBoot == bid
					hl := rgba4{}
					tip := fmt.Sprintf("%s · 选取 %.0f%% · 点击设为偏好鞋", itemName(bid), r.PR*100)
					if isPref {
						hl = cBlue2
						tip = fmt.Sprintf("★ %s(当前偏好鞋) · 点击取消偏好", itemName(bid))
					}
					champID := c.ID
					p.icon(x, y, ss, itemSrc(bid), tip, func() {
						if isPref {
							_ = setChampPrefBoot(champID, "")
							setPanelMsg("已取消偏好鞋设置", false)
						} else {
							_ = setChampPrefBoot(champID, bid)
							setPanelMsg("已设偏好鞋「"+itemName(bid)+"」", false)
						}
						panelInvalidate()
					}, hl)
					if isPref {
						full.text(x+ss-px(10), y+px(1), "★", px(9), true, cBlue2)
					}
					x += ss + px(5)
				}
				y += ss + px(8)
			}

			// 备选 / 情境装(点击可屏蔽/恢复单件情境装, 同时列出已屏蔽项便于点选恢复)
			var situIDs []string
			seenS := map[string]bool{}
			addSitu := func(id string) {
				if id != "" && !seenS[id] && db.Items[id] != nil {
					seenS[id] = true
					situIDs = append(situIDs, id)
				}
			}
			for _, r := range v.Next {
				if len(r.IDs) > 0 {
					addSitu(r.IDs[0])
				}
			}
			for _, r := range v.Situ {
				if len(situIDs) >= 6 {
					break
				}
				if len(r.IDs) > 0 {
					addSitu(r.IDs[0])
				}
			}
			for _, bid := range prefs.BanItems {
				addSitu(bid)
			}
			if len(situIDs) > 0 {
				lbl := "备选"
				if v.Mode != "mayhem" {
					lbl = "第四件"
				}
				full.text(pad, y+px(7), lbl, px(11), false, cGrey15)
				x := pad + px(52)
				ss := px(28)
				for i, iid := range situIDs {
					if i >= 7 {
						break
					}
					if x+ss > W-pad {
						x = pad + px(52)
						y += ss + px(5)
					}
					banned := slices.Contains(prefs.BanItems, iid)
					hl := rgba4{}
					alpha, gray := float32(1), false
					tip := fmt.Sprintf("%s · 点击屏蔽该情境装(局内不推)", itemName(iid))
					if banned {
						hl, alpha, gray = cRed, 0.40, true
						tip = fmt.Sprintf("✕ %s(已屏蔽) · 点击恢复推荐", itemName(iid))
					}
					champID, itemID := c.ID, iid
					p.iconStyled(x, y, ss, itemSrc(iid), tip, func() {
						nowBan, _ := toggleChampBanItem(champID, itemID)
						if nowBan {
							setPanelMsg("已屏蔽「"+itemName(itemID)+"」(局内不推)", false)
						} else {
							setPanelMsg("已恢复「"+itemName(itemID)+"」", false)
						}
						panelInvalidate()
					}, hl, alpha, gray)
					if banned {
						full.text(x+ss-px(10), y+px(1), "✕", px(9.5), true, cRed)
					}
					x += ss + px(5)
				}
				y += ss + px(8)
			}

			// 技能加点(主升顺序 + 前 3 级)
			if v.Skills != nil && len(v.Skills.Order) >= 3 {
				prio, early, fullOrder := panelFormatSkills(v.Skills.Order)
				full.text(pad, y+px(2), "技能加点", px(11), false, cGrey15)
				pw, _ := full.text(pad+px(52), y+px(1), "主升 "+prio, px(11.5), true, cGold1)
				full.text(pad+px(60)+pw, y+px(2), "前3级 "+early, px(10.5), false, cBlue1)
				p.hits = append(p.hits, panelHit{pad, y, W - pad, y + px(20), "推荐加点顺序(1~15级): " + fullOrder, nil, false})
				y += px(24)
			}
		}

		// 召唤师技能
		if len(v.Spells) > 0 {
			sub := ""
			switch {
			case v.Spells[0].PR > 0:
				sub = fmt.Sprintf("选取 %.0f%%", v.Spells[0].PR*100)
			case v.SpellSrc == "mayhem":
				sub = "海克斯实战最常用"
			}
			y = p.section(y, "召唤师技能", sub)
			x := pad
			ss := px(32)
			for _, sid := range v.Spells[0].IDs {
				if sp := db.Spells[sid]; sp != nil {
					p.icon(x, y, ss, spellSrc(sp.Image), sp.Name, nil, rgba4{})
					x += ss + px(6)
				}
			}
			champID, vid := c.ID, v.ID
			p.button(x+px(8), y+px(3), px(96), px(26), "一键设置", func() {
				go func() {
					m, err := actionSpells(champID, vid, 0)
					setPanelMsg(firstNonEmpty(m, errText(err)), err != nil)
				}()
			}, "设为推荐的召唤师技能(保留你的闪现 D/F 习惯)")
			y += ss + px(12)
		}

		// 普通大乱斗: 符文; 海克斯大乱斗: 海克斯推荐
		if !s.mayhem && v.Runes != nil {
			rn := v.Runes
			y = p.section(y, "符文", fmt.Sprintf("选取 %.0f%%", rn.PR*100))
			x := pad
			if r := db.Runes[strconv.Itoa(rn.Keystone)]; r != nil {
				p.icon(x, y, px(36), runeSrc(r), r.Name+" · "+r.Desc, nil, cGold3)
				x += px(42)
			}
			for _, id := range append(append([]int{}, rn.Perks...), rn.SPerks...) {
				if r := db.Runes[strconv.Itoa(id)]; r != nil {
					p.icon(x, y+px(6), px(26), runeSrc(r), r.Name+" · "+r.Desc, nil, rgba4{})
					x += px(30)
				}
			}
			y += px(44)
			champID, vid := c.ID, v.ID
			p.button(pad, y, px(120), px(26), "一键配置符文", func() {
				go func() {
					m, err := actionRunes(champID, vid)
					setPanelMsg(firstNonEmpty(m, errText(err)), err != nil)
				}()
			}, "写入名字以 HexKit 开头的符文页(原地更新, 不删页)")
			y += px(34)
		}
		if s.mayhem || v.Runes == nil {
			y = drawChampAugSection(p, db, c, y, hideWR, func(aid string) {
				browseUpdate(func(b *panelBrowseState) {
					b.mode = 1
					b.selectedChamp = 0
					b.selectedAug = aid
				})
				panelStateUpdate(func(st *panelUIState) {
					st.tab = panelTabBrowse
					st.scrollY = 0
				})
			})
		}
	}

	y += px(8)
	return sliceBodyCanvas(full.cropH(y), p.hits, viewH, scrollY)
}

// panelFootText 计算面板底栏文案与颜色; HideWinRate 开启时兜底清理上一帧残留的 hover 提示, 避免首帧泄漏 %/胜率。
func panelFootText(s panelSnap, msg string, msgErr bool, tip string, hideWR bool) (string, rgba4) {
	foot, fcol := tip, cGrey1
	if hideWR && foot != "" {
		foot = sanitizeHideWRText(foot)
	}
	if msg != "" {
		foot, fcol = msg, cBlue2
		if msgErr {
			fcol = cRed
		}
	}
	if foot == "" {
		foot = dataFootnote(s.me)
		fcol = cGrey15
	}
	return foot, fcol
}

// ---------- 主面板组合(固定顶栏 + 页签 + 可滚主体 + 固定底栏) ----------

func drawPanel(s panelSnap, sc float64, msg string, msgErr bool, tip string) (*canvas, []panelHit) {
	px := func(v float64) int { return int(math.Round(v * sc)) }
	W := px(356)
	pad := px(13)
	af := lcuAutoGet()
	maxH := panelMaxHeight(sc)

	titleH := px(38)
	tabH := px(30)
	bodyTop := titleH + tabH
	panel.titleH = titleH

	// 预先量底栏文字行数
	foot, fcol := panelFootText(s, msg, msgErr, tip, af.HideWinRate)
	footLines := wrapText(foot, px(10.5), W-pad*2)
	footH := px(12) + max(1, len(footLines))*px(16) + px(8)
	maxBodyH := max(px(220), maxH-bodyTop-footH)

	// 绘制当前主体视口
	uiSt := panelStateSnap()
	var bodyCV *canvas
	var bodyHits []panelHit
	var totalH int
	switch {
	case uiSt.settingsOpen:
		bodyCV, bodyHits, totalH = drawSettingsDrawer(W, pad, maxBodyH, uiSt.scrollY, bodyTop, sc)
	case uiSt.tab == panelTabBrowse:
		bodyCV, bodyHits, totalH = drawBrowseViewport(curDB(), W, pad, maxBodyH, uiSt.scrollY, bodyTop, sc, af.HideWinRate)
	case uiSt.tab == panelTabReview:
		bodyCV, bodyHits, totalH = drawReviewViewport(W, pad, maxBodyH, uiSt.scrollY, bodyTop, sc, af.HideWinRate)
	default:
		bodyCV, bodyHits, totalH = drawSelectBody(s, W, pad, maxBodyH, uiSt.scrollY, bodyTop, sc, af, uiSt.compareVariants)
	}

	panel.maxScroll = max(0, totalH-maxBodyH)
	clampedScroll := uiSt.scrollY
	if clampedScroll > panel.maxScroll {
		clampedScroll = panel.maxScroll
	}
	if clampedScroll < 0 {
		clampedScroll = 0
	}
	if clampedScroll != uiSt.scrollY {
		panelStateUpdate(func(st *panelUIState) { st.scrollY = clampedScroll })
	}

	winH := bodyTop + bodyCV.h + footH
	out := newCanvas(W, winH)
	out.vgrad(0, 0, float64(W), float64(winH), float64(px(4)), hexc(0x0B1A2B, 1), hexc(0x010A13, 1))

	hp := &panelPainter{cv: out, W: W, pad: pad, sc: sc, yOff: 0}

	// 标题栏
	out.vgrad(0, 0, float64(W), float64(titleH), float64(px(4)), hexc(0x0E1F33, 1), hexc(0x06101C, 1))
	out.fillRect(0, float64(titleH-1), float64(W), float64(titleH), cGold4)
	lx := float64(pad) + float64(px(9))
	out.diamond(lx, float64(titleH)/2, float64(px(9)), cGold2)
	out.diamond(lx, float64(titleH)/2, float64(px(7)), cBlack)
	out.diamond(lx, float64(titleH)/2, float64(px(4.5)), cBlue2)
	tw, _ := out.text(pad+px(24), px(7), "HEXKIT", px(14.5), true, cGold2)
	out.text(pad+px(24)+tw+px(7), px(10), "海克斯助手", px(10.5), false, cGrey1)

	// 右上角: 设置抽屉按钮 + 隐藏按钮
	hideX := W - px(32)
	setW := px(44)
	setX := hideX - setW - px(6)
	hp.hits = append(hp.hits, panelHit{0, 0, setX - px(4), titleH, "", nil, true}) // 标题栏空白可拖动
	hp.chip(setX, px(8), "设置", uiSt.settingsOpen, func() {
		panelStateUpdate(func(st *panelUIState) {
			st.settingsOpen = !st.settingsOpen
			st.scrollY = 0
		})
	}, "快捷开关覆层、合规隐胜率、出装风格与自动化")

	hvClose := hp.hover(hideX, px(7), hideX+px(24), px(31))
	col := cGrey1
	if hvClose {
		col = cGold1
	}
	out.fillRect(float64(hideX)+float64(px(6)), float64(px(19)), float64(hideX)+float64(px(18)), float64(px(20.5)), col)
	hp.hits = append(hp.hits, panelHit{hideX, px(7), hideX + px(24), px(31), "隐藏到托盘(托盘图标左键再打开)", func() { panelShowManual(false) }, false})

	// 顶栏三页签: 选人 / 图鉴速查 / 复盘诊断
	out.fillRect(0, float64(titleH), float64(W), float64(bodyTop), hexc(0x071320, 0.96))
	out.fillRect(0, float64(bodyTop-1), float64(W), float64(bodyTop), cGold5)
	tabW := W / 3
	tabs := []struct {
		id    int
		label string
		tip   string
	}{
		{panelTabSelect, "选人", "选人推荐、板凳换人、流派对比与出装偏好"},
		{panelTabBrowse, "图鉴速查", "173 英雄与 259 海克斯速查、分轮曲线与适配英雄"},
		{panelTabReview, "复盘诊断", "本机海克斯决策复盘、个人战绩与识别健康诊断"},
	}
	for i, tb := range tabs {
		tx0 := i * tabW
		tx1 := tx0 + tabW
		if i == len(tabs)-1 {
			tx1 = W
		}
		active := !uiSt.settingsOpen && uiSt.tab == tb.id
		fg := cGrey1
		if active {
			fg = cGold1
			out.fillRect(float64(tx0), float64(titleH), float64(tx1), float64(bodyTop-1), hexc(0x13263A, 0.95))
			out.fillRect(float64(tx0+px(14)), float64(bodyTop-px(2)), float64(tx1-px(14)), float64(bodyTop), cGold2)
		} else if hp.hover(tx0, titleH, tx1, bodyTop) {
			fg = cGold1
		}
		lw, lh := textSize(tb.label, px(11.5), active)
		out.text(tx0+(tx1-tx0-lw)/2, titleH+(tabH-lh)/2, tb.label, px(11.5), active, fg)
		tid := tb.id
		hp.hits = append(hp.hits, panelHit{tx0, titleH, tx1, bodyTop, tb.tip, func() {
			panelStateUpdate(func(st *panelUIState) {
				st.tab = tid
				st.settingsOpen = false
				st.scrollY = 0
			})
		}, false})
	}

	// 合并主体画布与平移后的主体热点
	out.blit(bodyCV, 0, bodyTop)
	var hits []panelHit
	hits = append(hits, hp.hits...)
	for _, h := range bodyHits {
		h.y0 += bodyTop
		h.y1 += bodyTop
		hits = append(hits, h)
	}

	// 滚动条指示(内容超出一屏时在右边画细金条)
	if panel.maxScroll > 0 && bodyCV.h > px(20) {
		trackH := bodyCV.h - px(8)
		thumbH := max(px(22), int(float64(trackH)*float64(bodyCV.h)/float64(totalH)))
		thumbY := bodyTop + px(4) + int(float64(trackH-thumbH)*float64(clampedScroll)/float64(panel.maxScroll))
		sbX := float64(W - px(6))
		out.fillRound(sbX, float64(bodyTop+px(4)), sbX+float64(px(3)), float64(bodyTop+bodyCV.h-px(4)), 1.5, hexc(0x1E2A38, 0.7))
		out.fillRound(sbX, float64(thumbY), sbX+float64(px(3)), float64(thumbY+thumbH), 1.5, cGold3)
	}

	// 固定底栏
	fy := bodyTop + bodyCV.h
	out.fillRect(0, float64(fy), float64(W), float64(winH), hexc(0x040B14, 0.96))
	out.fillRect(float64(pad), float64(fy), float64(W-pad), float64(fy)+1, rgba4{cGold5.r, cGold5.g, cGold5.b, 0.8})
	ly := fy + px(8)
	for _, line := range footLines {
		out.text(pad, ly, line, px(10.5), false, fcol)
		ly += px(16)
	}

	out.strokeRound(0.5, 0.5, float64(out.w)-0.5, float64(out.h)-0.5, float64(px(4)), 1.5, cGold4)
	return out, hits
}

func firstNonEmpty(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	if strings.Contains(s, "not logged") {
		return "客户端还没登录"
	}
	return s
}

// wrapText 按像素宽度折行
func wrapText(s string, fs, maxW int) []string {
	var lines []string
	cur := ""
	alnum := func(r rune) bool {
		return r < 128 && (r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	}
	for _, r := range s {
		next := cur + string(r)
		if w, _ := textSize(next, fs, false); w > maxW && cur != "" {
			// 不在数字/英文单词中间断行(「333 局」不要断成「33」「3 局」): 把这一串整体挪到下一行
			rs := []rune(cur)
			k := len(rs)
			for alnum(r) && k > 0 && alnum(rs[k-1]) {
				k--
			}
			if k > 0 && k < len(rs) {
				lines = append(lines, string(rs[:k]))
				cur = string(rs[k:]) + string(r)
			} else {
				lines = append(lines, cur)
				cur = string(r)
			}
			if len(lines) >= 3 {
				break
			}
			continue
		}
		cur = next
	}
	if cur != "" && len(lines) < 4 {
		lines = append(lines, cur)
	}
	return lines
}

func sortSlice(n int, less func(i, j int) bool, swap func(i, j int)) {
	for i := 1; i < n; i++ {
		for j := i; j > 0 && less(j, j-1); j-- {
			swap(j, j-1)
		}
	}
}

// ---------- 鼠标与滚轮/快捷键盘 ----------

func lpXY(lp uintptr) (int, int) { return int(int16(lp & 0xffff)), int(int16(lp >> 16 & 0xffff)) }

func panelHitAt(x, y int) int {
	for i := len(panel.hits) - 1; i >= 0; i-- {
		h := panel.hits[i]
		if x >= h.x0 && x < h.x1 && y >= h.y0 && y < h.y1 {
			return i
		}
	}
	return -1
}

// panelScrollBy 滚轮滚动视口(delta > 0 向上滚, delta < 0 向下滚)。
func panelScrollBy(delta int) bool {
	if panel.maxScroll <= 0 || delta == 0 {
		return false
	}
	sc := panel.scale
	if sc <= 0 {
		sc = 1
	}
	step := int(math.Round(54 * sc))
	cur := panelStateSnap().scrollY
	next := cur - delta*step/120
	if next < 0 {
		next = 0
	}
	if next > panel.maxScroll {
		next = panel.maxScroll
	}
	if next == cur {
		return false
	}
	panelStateUpdate(func(st *panelUIState) { st.scrollY = next })
	return true
}

func panelProc(msg uint32, wp, lp uintptr) (uintptr, bool) {
	switch msg {
	case wmNcHitTest:
		sx, sy := lpXY(lp)
		var r winRect
		procGetWindowRect.Call(gui.panel, uintptr(unsafe.Pointer(&r)))
		i := panelHitAt(sx-int(r.L), sy-int(r.T))
		if i >= 0 && panel.hits[i].drag {
			return 2, true // HTCAPTION: 拖动
		}
		return 1, true
	case wmMouseWheel:
		delta := int(int16(wp >> 16))
		panel.scale = dpiScale(gui.panel)
		if panelScrollBy(delta) {
			panelRender()
		}
		return 0, true
	case 0x0102: // WM_CHAR: Esc 返回/收起抽屉, 图鉴列表页支持直接敲字母过滤
		ch := rune(wp)
		uiSt := panelStateSnap()
		if ch == 27 { // Esc
			switch {
			case uiSt.settingsOpen:
				panelStateUpdate(func(st *panelUIState) { st.settingsOpen, st.scrollY = false, 0 })
				panelRender()
				return 0, true
			case uiSt.tab == panelTabBrowse:
				bs := browseSnap()
				switch {
				case bs.selectedChamp > 0 || bs.selectedAug != "":
					browseUpdate(func(b *panelBrowseState) {
						b.selectedChamp = 0
						b.selectedAug = ""
					})
					panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
					panelRender()
				case bs.query != "":
					browseUpdate(func(b *panelBrowseState) { b.query = "" })
					panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
					panelRender()
				}
				return 0, true
			}
			return 0, true
		}
		if uiSt.tab == panelTabBrowse && !uiSt.settingsOpen {
			bs := browseSnap()
			if bs.selectedChamp == 0 && bs.selectedAug == "" {
				switch {
				case ch == 8: // Backspace
					if len(bs.query) > 0 {
						rs := []rune(bs.query)
						browseUpdate(func(b *panelBrowseState) { b.query = string(rs[:len(rs)-1]) })
						panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
						panelRender()
					}
				case (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9'):
					if len(bs.query) < 12 {
						browseUpdate(func(b *panelBrowseState) { b.query += strings.ToLower(string(ch)) })
						panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
						panelRender()
					}
				}
				return 0, true
			}
		}
	case wmMouseMove:
		x, y := lpXY(lp)
		i := panelHitAt(x, y)
		if i >= 0 && panel.hits[i].drag {
			i = -1
		}
		if !panel.tracking {
			tme := trackMouseEvent{Flags: 2 /*TME_LEAVE*/, HwndTrack: gui.panel}
			tme.Size = uint32(unsafe.Sizeof(tme))
			procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			panel.tracking = true
		}
		if i != panel.hover {
			panel.hover = i
			panelRender()
		}
		return 0, true
	case wmMouseLeave:
		panel.tracking = false
		if panel.hover != -1 {
			panel.hover = -1
			panelRender()
		}
		return 0, true
	case 0x0010: // WM_CLOSE(Alt+F4 等): 只隐藏, 不销毁
		panelShowManual(false)
		return 0, true
	case wmLButtonDown:
		x, y := lpXY(lp)
		panel.pressed = panelHitAt(x, y)
		return 0, true
	case wmSetCursor:
		if panel.hover >= 0 && panel.hover < len(panel.hits) && panel.hits[panel.hover].act != nil {
			hand, _, _ := procLoadCursorW.Call(0, 32649 /*IDC_HAND*/)
			procSetCursor.Call(hand)
			return 1, true
		}
	case wmLButtonUp:
		x, y := lpXY(lp)
		i := panelHitAt(x, y)
		pressed := panel.pressed
		panel.pressed = -1
		if i >= 0 && i == pressed && panel.hits[i].act != nil { // 按下和松开在同一个按钮上才执行
			panel.hits[i].act()
			if panel.visible {
				panelInvalidate()
				panelRender()
			}
		}
		return 0, true
	}
	return 0, false
}

// drawPctBadge 海克斯网格角标: 估计胜率的整数百分比(高于英雄均值青色, 低于灰色)
func drawPctBadge(cv *canvas, x, y int, est, mean float64, fs int) {
	txt := strconv.Itoa(int(math.Round(est * 100)))
	tw, th := textSize(txt, fs, true)
	w, h := float64(tw+fs/2), float64(th)
	bg, fg := hexc(0x0A323C, 0.95), cBlue2
	if est < mean {
		bg, fg = hexc(0x1E2328, 0.95), cGrey1
	}
	cv.fillRound(float64(x), float64(y), float64(x)+w, float64(y)+h, 3, bg)
	cv.text(x+fs/4, y, txt, fs, true, fg)
}

// augSampleText 一张卡的样本说明(悬停提示): 两来源各多少局, 版本和页脚不同的标出来
func augSampleText(c *dbChamp, id string) string {
	var parts []string
	if w, ok := c.AWR[id]; ok {
		t := fmt.Sprintf("aramgg %d 局", int(w[1]))
		if v := c.AWRMinor[id]; v != "" {
			t += " " + v
		}
		parts = append(parts, t)
	}
	if w, ok := c.MWR[id]; ok {
		parts = append(parts, fmt.Sprintf("台服 %d 局", int(w[1])))
	}
	if len(parts) == 0 {
		if t := c.Aug[id]; t > 0 {
			return fmt.Sprintf("无样本, 按 T%d 档先验", t)
		}
		return "无样本"
	}
	return strings.Join(parts, " + ")
}

// dataFootnote 面板底部: 各来源的版本(合规隐胜率时不提「胜率」)
func dataFootnote(c *dbChamp) string {
	db := curDB()
	if db == nil {
		return "托盘右键设置"
	}
	hideWR := lcuAutoGet().HideWinRate
	augLbl := "海克斯胜率 "
	if hideWR {
		augLbl = "海克斯数据 "
	}
	var parts []string
	if m := db.Meta["mayhem"]; m != nil && m.Patch != "" {
		parts = append(parts, "出装 OP.GG "+m.Patch)
	}
	wr := db.AugWRPatch
	if c != nil && c.AWRPatch != "" {
		wr = c.AWRPatch
	}
	switch {
	case wr != "" && db.AugTWPatch != "":
		parts = append(parts, augLbl+"aramgg "+wr+" + 台服 "+db.AugTWPatch)
	case wr != "":
		parts = append(parts, augLbl+"aramgg "+wr)
	case db.AugTWPatch != "":
		parts = append(parts, augLbl+"台服 "+db.AugTWPatch)
	}
	if m := db.Meta["champwr"]; m != nil && m.Patch != "" {
		parts = append(parts, "英雄数据 "+m.Patch)
	}
	if len(parts) == 0 {
		parts = append(parts, "数据 "+db.Patch+" · "+db.StatsDate)
	}
	return strings.Join(parts, " · ") + " · 托盘右键设置"
}

// panelCombos 选人面板显示的社区多卡组合: 按组成卡的平均估计胜率排, 一行放得下几条放几条
func panelCombos(c *dbChamp, width, as int) []dbCombo {
	type sc struct {
		cb  dbCombo
		avg float64
	}
	var l []sc
	for _, cb := range c.Combos {
		if len(cb.Augs) < 2 {
			continue
		}
		var s float64
		for _, a := range cb.Augs {
			if e, ok := c.AEst[a]; ok {
				s += e[0]
			} else {
				s += c.ABase
			}
		}
		l = append(l, sc{cb, s / float64(len(cb.Augs))})
	}
	sort.Slice(l, func(i, j int) bool { return l[i].avg > l[j].avg })
	var out []dbCombo
	used := 0
	for _, x := range l {
		w := len(x.cb.Augs)*(as+as/8) + as/2
		if len(out) >= 3 {
			break
		}
		if used+w > width {
			continue // 这条太宽, 看后面短的放不放得下
		}
		out = append(out, x.cb)
		used += w
	}
	return out
}
