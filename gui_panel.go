// gui_panel.go — 原生控制面板(LoL 客户端风格, 自绘分层窗口)
//
// 选人阶段自动出现在客户端旁边: 英雄强度、板凳席(点击直接换)、摇骰子、流派、核心出装、召唤师技能、
// 普通大乱斗的符文 / 海克斯大乱斗的海克斯推荐。进游戏自动收起(局内只用贴边的透明覆盖层)。
// 标题栏可拖动; 托盘图标左键显示/隐藏。
package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"
)

type panelHit struct {
	x0, y0, x1, y1 int
	tip            string
	act            func()
	drag           bool
}

var panel struct {
	pressed    int // 鼠标按下时所在的按钮(松开时同一个按钮才执行)
	visible    bool
	userHidden bool
	placed     bool
	lastPhase  string
	scale      float64
	hits       []panelHit
	hover      int
	sig        string
	tracking   bool
	titleH     int
	w, h       int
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

func panelVisible() bool { return panel.visible }

// panelShowManual 托盘/第二实例触发的显示隐藏
func panelShowManual(show bool) {
	panel.userHidden = !show
	if show {
		panel.visible = true
		panel.sig = ""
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
	reco.Lock()
	defer reco.Unlock()
	s := panelSnap{phase: reco.phase, inGame: reco.inGame, lcuErr: reco.lcuErr, connected: reco.lcuErr == "",
		ally:  append([]int(nil), reco.ally...),
		bench: append([]benchChamp(nil), reco.bench...), benchOn: reco.benchOn, rerolls: reco.rerolls,
		rerollOK: reco.rerollOK, queue: reco.queueID,
		mayhem: recoMayhemLocked()}
	s.me = champByID(reco.myChamp)
	if s.me != nil {
		s.variant = reco.variant[variantKey(s.me.ID, s.mayhem)]
	}
	return s
}

func panelTick() {
	s := takePanelSnap()
	if s.phase != panel.lastPhase {
		if s.phase == "ChampSelect" && !panel.userHidden { // 进选人自动出现
			panel.visible = true
			panel.placed = false
			panel.sig = ""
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

// panelPlace 放到客户端窗口旁边(放不下就贴屏幕右侧)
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
	sig := fmt.Sprintf("%v|%s|%v|%d|%v|%v|%v|%d|%v|%s|%s|%d|%.2f|%s|%v", s.phase, s.variant, s.me != nil, s.queue, s.ally, s.bench, s.benchOn, s.rerolls,
		s.rerollOK, msg, tip, imgGen(), sc, s.lcuErr, s.mayhem)
	if db := curDB(); db != nil {
		sig += "|" + db.Generated // 推荐库自更新切换后要重画
	}
	if gp, _ := gamePatch.Load().(string); gp != "" {
		sig += "|" + gp // 取到游戏版本后(推荐库落后时的提醒)要重画
	}
	if s.me != nil {
		sig += s.me.Key
	}
	if sig == panel.sig {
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

// ---------- 绘制 ----------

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

func drawPanel(s panelSnap, sc float64, msg string, msgErr bool, tip string) (*canvas, []panelHit) {
	px := func(v float64) int { return int(math.Round(v * sc)) }
	W := px(340)
	cv := newCanvas(W, px(980))
	var hits []panelHit
	pad := px(14)
	db := curDB()
	hover := func(x0, y0, x1, y1 int) bool {
		if panel.hover < 0 || panel.hover >= len(panel.hits) {
			return false
		}
		h := panel.hits[panel.hover]
		return h.x0 == x0 && h.y0 == y0 && h.x1 == x1 && h.y1 == y1
	}
	button := func(x, y, w, h int, label string, act func(), tip string) {
		hv := hover(x, y, x+w, y+h)
		top, bot := hexc(0x1E2328, 1), hexc(0x1E2328, 1)
		border, fg := cGold4, hexc(0xCDBE91, 1)
		if hv {
			top, bot, border, fg = hexc(0x1E2328, 1), hexc(0x3A3424, 1), cGold2, cGold1
		}
		cv.vgrad(float64(x), float64(y), float64(x+w), float64(y+h), 2, top, bot)
		cv.strokeRound(float64(x)+0.5, float64(y)+0.5, float64(x+w)-0.5, float64(y+h)-0.5, 2, 1.5, border)
		tw, th := textSize(label, px(12), true)
		cv.text(x+(w-tw)/2, y+(h-th)/2, label, px(12), true, fg)
		hits = append(hits, panelHit{x, y, x + w, y + h, tip, act, false})
	}
	icon := func(x, y, size int, src string, tip string, act func(), hl rgba4) {
		cv.fillRect(float64(x), float64(y), float64(x+size), float64(y+size), hexc(0x010A13, 1))
		cv.image(x, y, getIcon(src, size), 1, false)
		b := cGold5
		if hl.a > 0 {
			b = hl
		}
		if act != nil && hover(x, y, x+size, y+size) {
			b = cGold2
		}
		cv.strokeRound(float64(x)-0.5, float64(y)-0.5, float64(x+size)+0.5, float64(y+size)+0.5, 1, 1.5, b)
		hits = append(hits, panelHit{x, y, x + size, y + size, tip, act, false})
	}
	section := func(y int, title, sub string) int {
		cv.diamond(float64(pad+px(3)), float64(y+px(8)), float64(px(3.5)), cGold2)
		tw, _ := cv.text(pad+px(12), y, title, px(13), true, cGold1)
		x := pad + px(12) + tw + px(8)
		if sub != "" {
			sw, _ := cv.text(x, y+px(2), sub, px(10.5), false, cGrey15)
			x += sw + px(8)
		}
		cv.fillRect(float64(x), float64(y)+float64(px(9)), float64(W-pad), float64(y)+float64(px(9))+1, rgba4{cGold5.r, cGold5.g, cGold5.b, 0.8})
		return y + px(24)
	}

	// 背景与边框
	cv.vgrad(0, 0, float64(W), float64(cv.h), float64(px(4)), hexc(0x0B1A2B, 1), hexc(0x010A13, 1))
	// 标题栏
	titleH := px(40)
	panel.titleH = titleH
	cv.vgrad(0, 0, float64(W), float64(titleH), float64(px(4)), hexc(0x0E1F33, 1), hexc(0x06101C, 1))
	cv.fillRect(0, float64(titleH-1), float64(W), float64(titleH), cGold4)
	lx := float64(pad) + float64(px(10))
	cv.diamond(lx, float64(titleH)/2, float64(px(10)), cGold2)
	cv.diamond(lx, float64(titleH)/2, float64(px(8)), cBlack)
	cv.diamond(lx, float64(titleH)/2, float64(px(5)), cBlue2)
	tw, _ := cv.text(pad+px(26), px(7), "HEXKIT", px(15), true, cGold2)
	cv.text(pad+px(26)+tw+px(8), px(11), "海克斯助手", px(11), false, cGrey1)
	hits = append(hits, panelHit{0, 0, W - px(40), titleH, "", nil, true})
	// 隐藏按钮
	bx := W - px(34)
	hvClose := hover(bx, px(8), bx+px(24), px(32))
	col := cGrey1
	if hvClose {
		col = cGold1
	}
	cv.fillRect(float64(bx)+float64(px(6)), float64(px(20)), float64(bx)+float64(px(18)), float64(px(21.5)), col)
	hits = append(hits, panelHit{bx, px(8), bx + px(24), px(32), "隐藏到托盘(托盘图标左键再打开)", func() { panelShowManual(false) }, false})

	y := titleH + px(10)
	// 状态行
	status := "客户端未连接"
	if s.connected {
		status = map[string]string{"ChampSelect": "选人中", "Lobby": "房间中", "Matchmaking": "匹配中", "ReadyCheck": "确认对局",
			"EndOfGame": "结算中", "PreEndOfGame": "结算中", "WaitingForStats": "结算中", "None": "大厅"}[s.phase]
		if status == "" {
			status = s.phase
		}
		if s.mayhem {
			status += " · 海克斯大乱斗"
		}
	} else if strings.Contains(s.lcuErr, "not logged") {
		status = "客户端还没登录"
	}
	dot := cRed
	if s.connected {
		dot = cBlue2
	}
	cv.diamond(float64(pad)+float64(px(4)), float64(y)+float64(px(8)), float64(px(4)), dot)
	cv.text(pad+px(14), y, status, px(12), true, cGold1)
	y += px(26)
	if warn := dbStaleNote(false); warn != "" { // 推荐库落后游戏版本(服务器还没发新库)
		for _, line := range wrapText(warn, px(11), W-pad*2) {
			cv.text(pad, y, line, px(11), false, cAmber)
			y += px(17)
		}
		y += px(6)
	}

	if s.me == nil {
		y = section(y, "等待进入选人", "")
		for _, line := range []string{
			"进入海克斯大乱斗选人后，这里会显示英雄强度、",
			"板凳推荐(点头像直接换)、核心出装和召唤师技能。",
			"进游戏后面板自动收起：",
			"· 左侧透明显示实时出装(识别已有装备、还差多少钱)",
			"· 三选一时直接在卡片上标出推荐",
			"托盘图标右键：开关各功能 / 强制无边框 / 退出",
		} {
			cv.text(pad, y, line, px(11.5), false, cGrey1)
			y += px(19)
		}
		y += px(8)
	} else {
		c := s.me
		v := c.pickVariant(s.variant, s.mayhem)
		// 英雄头
		ps := px(58)
		cv.fillRound(float64(pad)-2, float64(y)-2, float64(pad+ps)+2, float64(y+ps)+2, float64(ps)/2+2, cGold3)
		cv.imageRound(pad, y, getIcon(champSrc(c), ps))
		nx := pad + ps + px(12)
		nw, _ := cv.text(nx, y+px(2), c.Title, px(20), true, cGold1)
		cv.text(nx+nw+px(8), y+px(10), c.Name, px(11), false, cGold2)
		bx := nx
		if c.Tier > 0 {
			bx += drawTierBadge(cv, bx, y+px(34), c.Tier, px(11), "海克斯 ") + px(6)
		}
		if c.CNWR > 0 { // 档位就是由这个胜率按固定切点推出的, 两者一致
			cv.text(bx, y+px(34), fmt.Sprintf("国服海克斯胜率 %.1f%%", c.CNWR*100), px(11), false, cGrey1)
		}
		y += ps + px(14)

		// 板凳席
		if s.phase == "ChampSelect" && (s.benchOn || s.rerollOK) {
			y = section(y, "板凳席", "点击头像直接换")
			is := px(42)
			x := pad
			gapTag, gapText := benchCompGap(c, s.ally)
			var better, compFits []string
			for _, b := range s.bench {
				bc := champByID(b.ID)
				if bc == nil {
					continue
				}
				hl := rgba4{}
				fill := champFillsGap(bc, gapTag)
				isBetter := bc.Tier > 0 && (c.Tier == 0 || bc.Tier < c.Tier)
				isCompFit := !isBetter && benchCompFit(c, bc, gapTag, s.ally)
				if isBetter {
					hl = cBlue2
					if fill != "" {
						better = append(better, fmt.Sprintf("%s(T%d·%s)", bc.Title, bc.Tier, fill))
					} else {
						better = append(better, fmt.Sprintf("%s(T%d)", bc.Title, bc.Tier))
					}
				} else if isCompFit {
					hl = cGold2
					if bc.Tier > 0 {
						compFits = append(compFits, fmt.Sprintf("%s(T%d)", bc.Title, bc.Tier))
					} else {
						compFits = append(compFits, bc.Title)
					}
				}
				id := b.ID
				tip := fmt.Sprintf("%s · 海克斯 T%d · 点击换成它", bc.Title, bc.Tier)
				if bc.CNWR > 0 {
					tip = fmt.Sprintf("%s · 海克斯 T%d · 国服胜率 %.1f%% · 点击换成它", bc.Title, bc.Tier, bc.CNWR*100)
				}
				if isBetter && fill != "" {
					tip += " · 可" + fill
				} else if isCompFit {
					tip += " · 强度相近可" + fill
				}
				icon(x, y, is, champSrc(bc), tip, func() {
					go func() {
						m, err := actionBenchSwap(id)
						setPanelMsg(firstNonEmpty(m, errText(err)), err != nil)
					}()
				}, hl)
				if bc.Tier > 0 {
					drawTierBadge(cv, x+px(2), y+is-px(13), bc.Tier, px(9), "")
				}
				x += is + px(6)
				if x+is > W-pad {
					x = pad
					y += is + px(6)
				}
			}
			if len(s.bench) == 0 {
				cv.text(pad, y+px(12), "板凳上还没有英雄", px(11), false, cGrey15)
			}
			y += is + px(8)
			if s.rerollOK {
				button(pad, y, px(120), px(26), "摇骰子 ×"+strconv.Itoa(s.rerolls), func() {
					go func() {
						m, err := actionReroll()
						setPanelMsg(firstNonEmpty(m, errText(err)), err != nil)
					}()
				}, "消耗一个骰子随机换英雄")
				y += px(32)
			}
			advice := ""
			adviceBar, adviceCol := cBlue2, cBlue1
			switch {
			case len(better) > 0:
				advice = "板凳上 " + strings.Join(better, "、") + " 比 " + c.Title + " 强"
			case len(compFits) > 0:
				show := compFits
				if len(show) > 2 {
					show = show[:2]
				}
				fillLbl := map[string]string{"tank": "补前排", "ad": "补物理", "ap": "补法伤"}[gapTag]
				advice = gapText + "，板凳 " + strings.Join(show, "、") + " 可" + fillLbl
				adviceBar, adviceCol = cGold2, cGold1
			case c.Tier >= 4 && s.rerolls > 0:
				advice = c.Title + " 在海克斯大乱斗偏弱(T" + strconv.Itoa(c.Tier) + ")，可以摇骰子"
			case c.Tier > 0 && c.Tier <= 2:
				advice = c.Title + " 是 T" + strconv.Itoa(c.Tier) + " 强势英雄"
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
				cv.fillRect(float64(pad), float64(y), float64(pad+2), float64(y+px(20)), adviceBar)
				cv.text(pad+px(8), y+px(2), advice, px(11.5), false, adviceCol)
				y += px(28)
			}
		}

		if v != nil {
			// 流派
			if vs := c.variantsFor(s.mayhem); len(vs) > 1 {
				x := pad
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
						y += h + px(6)
					}
					bg, bd, fg := hexc(0x1E2328, 0.6), cGrey2, cGrey1
					if on {
						bg, bd, fg = hexc(0x2A2618, 1), cGold2, cGold1
					} else if hover(x, y, x+w, y+h) {
						bd, fg = cGold4, cGold1
					}
					cv.fillRect(float64(x), float64(y), float64(x+w), float64(y+h), bg)
					cv.strokeRound(float64(x)+0.5, float64(y)+0.5, float64(x+w)-0.5, float64(y+h)-0.5, 0, 1, bd)
					cv.text(x+px(7), y+px(4), label, px(11), true, fg)
					vid := vv.ID
					key := variantKey(c.ID, s.mayhem)
					tip := fmt.Sprintf("极地大乱斗统计 · 选取 %.0f%% · 胜率 %.1f%%", vv.PR*100, vv.WR*100)
					if vv.Mode == "mayhem" {
						tip = fmt.Sprintf("海克斯大乱斗实战统计(OP.GG%s) · 约 %d 局", carriedPatch(vv), vv.Games)
					}
					hits = append(hits, panelHit{x, y, x + w, y + h, tip, func() {
						reco.Lock()
						reco.variant[key] = vid
						recoSaveVariants()
						reco.Unlock()
						panel.sig = ""
					}, false})
					x += w + px(6)
				}
				y += px(32)
			}
			// 核心出装
			if len(v.Core) > 0 {
				src := "极地大乱斗统计 · 最常见组合"
				if v.Mode == "mayhem" {
					src = "海克斯实战" + carriedPatch(v) + " · 最常见组合"
				}
				y = section(y, "核心出装", fmt.Sprintf("%s · 胜率 %.1f%% · %d 场", src, v.Core[0].WR*100, v.Core[0].Games))
				is := px(42)
				x := pad
				for i, id := range v.Core[0].IDs {
					if i > 0 {
						cv.text(x-px(2), y+is/2-px(8), "›", px(14), true, cGold4)
						x += px(10)
					}
					it := db.Items[id]
					name := id
					if it != nil {
						name = it.Name + " · " + itoa(it.Gold) + " 金币"
					}
					icon(x, y, is, itemSrc(id), name, nil, rgba4{})
					x += is + px(6)
				}
				y += is + px(10)
				if combo, cost := startCombo(v); len(combo) > 0 {
					cv.text(pad, y+px(7), "出门装", px(11), false, cGrey15)
					x := pad + px(52)
					ss := px(30)
					for _, st := range combo {
						tip := itemName(st[0]) + " · " + itoa(itemGold(st[0])) + " 金币"
						icon(x, y, ss, itemSrc(st[0]), tip, nil, rgba4{})
						if st[1] != "1" {
							cv.text(x+ss-px(12), y+ss-px(12), "×"+st[1], px(10), true, cGold1)
						}
						x += ss + px(5)
					}
					cv.text(x+px(4), y+px(7), fmt.Sprintf("共 %d 金币 · 选取 %.0f%%", cost, v.Start[0].PR*100), px(10), false, cGrey15)
					y += ss + px(8)
				}
				row := func(label string, rows []statRow) {
					if len(rows) == 0 {
						return
					}
					cv.text(pad, y+px(7), label, px(11), false, cGrey15)
					x := pad + px(52)
					ss := px(30)
					for i, r := range rows {
						if i >= 4 {
							break
						}
						if len(r.IDs) == 0 {
							continue
						}
						it := db.Items[r.IDs[0]]
						name := r.IDs[0]
						if it != nil {
							name = fmt.Sprintf("%s · 选取 %.0f%%", it.Name, r.PR*100)
						}
						icon(x, y, ss, itemSrc(r.IDs[0]), name, nil, rgba4{})
						x += ss + px(5)
					}
					y += ss + px(8)
				}
				var boots []statRow // 核心组合里已经有的鞋不再重复列
				for _, r := range v.Boots {
					dup := false
					for _, x := range v.Core[0].IDs {
						dup = dup || (len(r.IDs) > 0 && r.IDs[0] == x)
					}
					if !dup {
						boots = append(boots, r)
					}
				}
				row("鞋子", boots)
				if v.Mode == "mayhem" {
					row("备选", v.Next) // 同流派组合里第三件的其它选择
				} else {
					row("第四件", v.Next)
				}
				y += px(4)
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
				y = section(y, "召唤师技能", sub)
				x := pad
				ss := px(32)
				for _, sid := range v.Spells[0].IDs {
					if sp := db.Spells[sid]; sp != nil {
						icon(x, y, ss, spellSrc(sp.Image), sp.Name, nil, rgba4{})
						x += ss + px(6)
					}
				}
				champID, vid := c.ID, v.ID
				button(x+px(8), y+px(3), px(96), px(26), "一键设置", func() {
					go func() {
						m, err := actionSpells(champID, vid, 0)
						setPanelMsg(firstNonEmpty(m, errText(err)), err != nil)
					}()
				}, "设为推荐的召唤师技能(保留你的闪现 D/F 习惯)")
				y += ss + px(12)
			}
			// 普通大乱斗: 符文; 海克斯大乱斗: 海克斯推荐(没有赛前符文页)
			if !s.mayhem && v.Runes != nil {
				rn := v.Runes
				y = section(y, "符文", fmt.Sprintf("选取 %.0f%%", rn.PR*100))
				x := pad
				if r := db.Runes[strconv.Itoa(rn.Keystone)]; r != nil {
					icon(x, y, px(36), runeSrc(r), r.Name+" · "+r.Desc, nil, cGold3)
					x += px(42)
				}
				for _, id := range append(append([]int{}, rn.Perks...), rn.SPerks...) {
					if r := db.Runes[strconv.Itoa(id)]; r != nil {
						icon(x, y+px(6), px(26), runeSrc(r), r.Name+" · "+r.Desc, nil, rgba4{})
						x += px(30)
					}
				}
				y += px(44)
				champID, vid := c.ID, v.ID
				button(pad, y, px(120), px(26), "一键配置符文", func() {
					go func() {
						m, err := actionRunes(champID, vid)
						setPanelMsg(firstNonEmpty(m, errText(err)), err != nil)
					}()
				}, "写入名字以 HexKit 开头的符文页(原地更新, 不删页)")
				y += px(34)
			}
			if s.mayhem || v.Runes == nil {
				byWR := c.ABase > 0 // 有本英雄估计胜率: 和局内三选一一样按估计胜率排
				if byWR {
					y = section(y, "海克斯推荐", "按本英雄估计胜率 · 局内三选一会自动标注")
				} else {
					y = section(y, "海克斯推荐", "本英雄 tier · 局内三选一会自动标注")
				}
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
							ti = 9 // 没档位排后面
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
					name := map[string]string{"prismatic": "棱彩", "gold": "黄金", "silver": "白银"}[rar]
					ncol := map[string]rgba4{"prismatic": hexc(0xD7B4FF, 1), "gold": hexc(0xE3C47A, 1), "silver": hexc(0xB5C3CF, 1)}[rar]
					cv.text(pad, y+px(8), name, px(11), true, ncol)
					x := pad + px(40)
					as := px(30)
					for i, a := range l {
						if i >= 7 {
							break
						}
						ag := db.Augments[a.id]
						tip := ag.Name + " · " + ag.Desc
						if a.t > 0 {
							tip = fmt.Sprintf("%s · 本英雄 T%d · %s", ag.Name, a.t, ag.Desc)
						}
						if byWR && a.est > 0 {
							tip = fmt.Sprintf("%s · 估计胜率 %.1f%%(%s) · %s", ag.Name, a.est*100, augSampleText(c, a.id), ag.Desc)
						}
						icon(x, y, as, augSrc(a.id), tip, nil, rgba4{})
						if byWR && a.est > 0 { // 角标和局内卡片上一样: 估计胜率
							drawPctBadge(cv, x+as-px(16), y+as-px(11), a.est, c.ABase, px(8))
						} else {
							drawTierBadge(cv, x+as-px(14), y+as-px(11), a.t, px(8), "")
						}
						x += as + px(5)
					}
					y += as + px(8)
				}
				// 社区组合(多卡): 提前知道要凑什么; 局内凑上时三选一会提示/改推
				if cbs := panelCombos(c, W-pad*2, px(26)); len(cbs) > 0 {
					y = section(y, "社区组合", "arammayhem.com 整理 · 凑上时局内提示")
					x, as := pad, px(26)
					for _, cb := range cbs {
						var names []string
						for _, id := range cb.Augs {
							names = append(names, db.Augments[id].Name)
						}
						for _, id := range cb.Augs {
							icon(x, y, as, augSrc(id), "社区组合: "+strings.Join(names, " + ")+" · "+db.Augments[id].Name+" · "+db.Augments[id].Desc, nil, rgba4{})
							x += as + px(3)
						}
						x += px(14)
					}
					y += as + px(8)
				}
			}
		}
	}

	// 底部: 操作结果 / 悬停说明
	y += px(4)
	cv.fillRect(float64(pad), float64(y), float64(W-pad), float64(y)+1, rgba4{cGold5.r, cGold5.g, cGold5.b, 0.8})
	y += px(8)
	foot, fcol := tip, cGrey1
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
	for _, line := range wrapText(foot, px(11), W-pad*2) {
		cv.text(pad, y, line, px(11), false, fcol)
		y += px(17)
	}
	y += px(8)
	out := cv.cropH(y)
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

// ---------- 鼠标 ----------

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
				panel.sig = ""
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

// dataFootnote 面板底部: 各来源的版本(同一屏上的数字出自哪里)
func dataFootnote(c *dbChamp) string {
	db := curDB()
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
		parts = append(parts, "海克斯胜率 aramgg "+wr+" + 台服 "+db.AugTWPatch)
	case wr != "":
		parts = append(parts, "海克斯胜率 aramgg "+wr)
	case db.AugTWPatch != "":
		parts = append(parts, "海克斯胜率 台服 "+db.AugTWPatch)
	}
	if m := db.Meta["champwr"]; m != nil && m.Patch != "" {
		parts = append(parts, "英雄胜率 "+m.Patch)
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
