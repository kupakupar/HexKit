// gui_ingame.go — 局内覆盖层: 左侧透明的实时出装列表 + 三选一卡片上的推荐标注
//
// 两个都是分层、鼠标穿透、不抢焦点、不进截图的置顶小窗口; 只在游戏窗口处于前台时显示,
// 切出游戏/最小化/拖动窗口立即收起, 不遮挡别的程序, 也不放大框框挡视野。
package main

import (
	"fmt"
	"image"
	"image/draw"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unsafe"
)

// ---------- 游戏窗口(带短缓存) ----------

var gameWinCache struct {
	sync.Mutex
	hwnd       uintptr
	x, y, w, h int
	at         time.Time
}

// gameWinNow 游戏窗口及客户区(屏幕物理坐标); ok=false 表示没有游戏窗口或已最小化
func gameWinNow() (hwnd uintptr, x, y, w, h int, ok bool) {
	if devFakeGame { // 开发模式: 用主屏模拟游戏窗口(没开游戏也能看覆盖层)
		return 1, 0, 0, GetSystemMetrics(0), GetSystemMetrics(1), true
	}
	gameWinCache.Lock()
	defer gameWinCache.Unlock()
	if gameWinCache.hwnd == 0 || time.Since(gameWinCache.at) > 3*time.Second {
		gameWinCache.hwnd = gameWindow()
		gameWinCache.at = time.Now()
	}
	hwnd = gameWinCache.hwnd
	if hwnd == 0 {
		return
	}
	x, y, w, h, ok = clientRect(hwnd)
	if !ok {
		gameWinCache.hwnd = 0
	}
	return
}

var devFakeGame bool

func gameIsForeground(hwnd uintptr) bool {
	if devFakeGame {
		return true
	}
	fg, _, _ := procGetForegroundWindow.Call()
	return fg == hwnd && hwnd != 0
}

// ---------- 左侧出装 ----------

var itemsOv struct {
	sig     string
	visible bool
	plan    *itemPlan
	planAt  time.Time
}

func hideWin(hwnd uintptr, visible *bool) {
	if *visible {
		procShowWindow.Call(hwnd, swHide)
		*visible = false
	}
}

// 左侧出装的竖直范围(相对游戏画面高度)。阵亡时左上角有死亡回顾 + 商店按钮(4.0 实战 1080p 默认界面缩放到 0.45H),
// 出装挪到它下面, 往下可以用到 0.95H(4.0 默认界面左下角是空的; 聊天框在 0.47~0.72H, 底下垫了暗底, 压在上面也看得清)。
// 活着时左上角是空的(只有最上面的目标信息框到 0.14H), 从 0.15H 开始, 先争取在 0.46H 以内放下(再往下是聊天框), 放不下再往下延。
// 装备一件都不省略: 放不下时依次省说明、改成一行一件、缩小字号(itemsLooks*)
const itemsTopY, itemsDeadTopY, itemsAliveBotY, itemsBotY = 0.15, 0.47, 0.46, 0.95

func itemsOverlayTick() {
	reco.Lock()
	inGame := reco.inGame
	reco.Unlock()
	if !inGame || lcuAutoGet().NoItems {
		hideWin(gui.itemsWin, &itemsOv.visible)
		itemsOv.sig = ""
		return
	}
	hwnd, gx, gy, gw, gh, ok := gameWinNow()
	if !ok || !gameIsForeground(hwnd) {
		hideWin(gui.itemsWin, &itemsOv.visible)
		itemsOv.sig = ""
		return
	}
	if time.Since(itemsOv.planAt) > 500*time.Millisecond {
		itemsOv.plan = computeItemPlan()
		itemsOv.planAt = time.Now()
	}
	p := itemsOv.plan
	if p == nil {
		hideWin(gui.itemsWin, &itemsOv.visible)
		return
	}
	dead := myDeadNow()
	// 签名里要有金币: 「还差 X」随金币变化, 不能等到状态翻转才重画
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d,%d,%d,%d,%d,%v,%v,%d,%s,%s,%v,%v,%s,%v,", gx, gy, gw, gh, imgGen(), p.Live, p.Picked, p.Gold, p.Note, p.Src, p.Adjust, p.Start, p.Dir+p.Style+p.StyleNote+p.Band+p.BandTip+p.Warn, dead)
	for _, r := range p.Rows {
		fmt.Fprintf(&sb, "%s:%s:%d:%v:%d:%v:%s;", r.ID, r.State, r.Cost, r.Afford, r.Short, r.Full, r.Why)
	}
	sig := sb.String()
	if sig == itemsOv.sig && itemsOv.visible {
		if gui.ticks%8 == 0 {
			procSetWindowPos.Call(gui.itemsWin, hwndTopmost, 0, 0, 0, 0, swpNoSize|swpNoMove|swpNoActivate)
		}
		return
	}
	cv := renderItems(p, gh, dead)
	if cv == nil {
		return
	}
	cv, x, y := itemsPlace(cv, gx, gy, gw, gh, dead)
	if layeredShow(gui.itemsWin, cv, x, y, true) {
		itemsOv.sig, itemsOv.visible = sig, true
	}
}

// myDeadNow 自己是不是阵亡中(左侧出装让开死亡回顾): 局内数据新鲜且认出了自己时按它, 数据断了沿用上一次的判断
// (不知道就当活着, 面板会往上跳到死亡回顾上)
func myDeadNow() bool {
	reco.Lock()
	fresh := reco.liveOK && reco.myItemsOK && time.Since(reco.liveAt) < 6*time.Second
	dead, game := reco.myDead, reco.gameID
	reco.Unlock()
	lastDead.Lock()
	defer lastDead.Unlock()
	if fresh {
		lastDead.dead, lastDead.game = dead, game
		return dead
	}
	return lastDead.dead && lastDead.game == game // 换了一局还没有可靠数据: 当活着
}

var lastDead struct {
	sync.Mutex
	dead bool
	game int64
}

// itemsPlace 左侧出装的位置(贴游戏画面左边); 超出竖直范围的部分截掉(renderItems 已按范围选好排法, 这里只是兜底)
func itemsPlace(cv *canvas, gx, gy, gw, gh int, dead bool) (*canvas, int, int) {
	top := itemsTopY
	if dead {
		top = itemsDeadTopY
	}
	if avail := int((itemsBotY - top) * float64(gh)); cv.h > avail {
		cv = cv.cropH(avail)
	}
	return cv, gx + max(4, gw/320), gy + int(top*float64(gh))
}

// devPreview 开发模式: 把左侧出装和三选一标注按游戏里的位置合成到一张截图上(不开游戏也能核对遮挡)
func devPreview(img image.Image) *image.RGBA {
	b := img.Bounds()
	W, H := b.Dx(), b.Dy()
	out := image.NewRGBA(image.Rect(0, 0, W, H))
	draw.Draw(out, out.Bounds(), img, b.Min, draw.Src)
	blend := func(cv *canvas, ox, oy int) {
		for y := 0; y < cv.h; y++ {
			for x := 0; x < cv.w; x++ {
				i := (y*cv.w + x) * 4
				a := cv.px[i+3]
				px, py := ox+x, oy+y
				if a <= 0 || px < 0 || py < 0 || px >= W || py >= H {
					continue
				}
				o := out.PixOffset(px, py)
				for k := 0; k < 3; k++ { // 画布是预乘 alpha
					out.Pix[o+k] = uint8(min(255, max(0, cv.px[i+k]*255+float32(out.Pix[o+k])*(1-a))))
				}
			}
		}
	}
	if p := computeItemPlan(); p != nil {
		dead := myDeadNow()
		if cv := renderItems(p, H, dead); cv != nil {
			cv, x, y := itemsPlace(cv, 0, 0, W, H, dead)
			blend(cv, x, y)
		}
	}
	if cards, tv, _, gh, _ := augOverlayCards(); len(cards) > 0 {
		augState.Lock()
		orgX, orgY := augState.orgX, augState.orgY
		augState.Unlock()
		if cv, ox, oy := renderAugLabels(cards, tv, 0, gh); cv != nil {
			blend(cv, ox-orgX, oy-orgY)
		}
	}
	return out
}

// itemsLook 左侧出装的一种排法
type itemsLook struct {
	oneLine  bool    // 装备一行一件: 小图标 + 名字 + 状态(放不下才把状态挪到第二行); 下一件的「可先买」另起一行, 不写理由
	scale    float64 // 字号和图标缩放
	bot      float64 // 装备最多往下到画面高度的多少
	notesBot float64 // 说明最多往下到哪(活着时说明不往聊天框上压, 往下延只给装备用)
}

// 阵亡时能买东西, 先试详细排法; 活着时(含开局在泉水)只需要看一眼顺序和差多少钱: 一行一件, 先争取不压到聊天框。
// 说明(按已选海克斯调整、换核心、乐队、已选海克斯图标、出装风格)不参与选排法: 装备排下以后剩多少地方放多少(drawItems)
var (
	itemsLooksShop = []itemsLook{
		{false, 1, itemsBotY, itemsBotY}, {true, 1, itemsBotY, itemsBotY},
		{true, 0.85, itemsBotY, itemsBotY}, {true, 0.72, itemsBotY, itemsBotY},
	}
	itemsLooksGlance = []itemsLook{
		{true, 1, itemsAliveBotY, itemsAliveBotY}, {true, 1, itemsBotY, itemsAliveBotY},
		{true, 0.85, itemsBotY, itemsAliveBotY}, {true, 0.72, itemsBotY, itemsAliveBotY},
	}
	itemsLookMemo struct { // 局内覆盖层线程和调试接口(devPreview)都会用
		sync.Mutex
		key string
		idx int
	}
)

// renderItems 左侧出装: 从详细到紧凑依次试排法, 用第一个能把装备整张放下的; 装备一件都不省略, 也不切半行。
// 金币一变,「可先买」那行时有时无: 换回更详细的排法时要多留两行余量, 免得在两种排法之间来回跳
func renderItems(p *itemPlan, gh int, dead bool) *canvas {
	H := float64(gh)
	looks, top := itemsLooksGlance, itemsTopY
	if dead {
		looks, top = itemsLooksShop, itemsDeadTopY
	}
	key := fmt.Sprint(gh, dead)
	slack := 2 * int(math.Max(14, math.Min(28, 0.016*H)))
	itemsLookMemo.Lock()
	defer itemsLookMemo.Unlock()
	idx, total := len(looks)-1, 0
	for i, lk := range looks {
		avail := int((lk.bot - top) * H)
		_, must, all := drawItems(p, gh, lk, int((lk.notesBot-top)*H), 0)
		total = all
		if itemsLookMemo.key == key && i < itemsLookMemo.idx {
			must += slack
		}
		if must <= avail {
			idx = i
			break
		}
	}
	itemsLookMemo.key, itemsLookMemo.idx = key, idx
	lk := looks[idx]
	cv, _, _ := drawItems(p, gh, lk, int((lk.notesBot-top)*H), total+4)
	return withBackdrop(cv)
}

// drawItems 按一种排法画左侧出装: 标题/数据来源 → 出门装 → 已有成装(一行小图标) → 金币够买几件 → 待买(一件都不省略)
// → 说明(按优先级, 在 notesH 高度以内剩多少地方放多少, 放不下的整块省掉)。文字一律按画布宽度折行、不限行数(宁可多占一行也不切字)。
// 返回画布、到待买为止的高度、总高度; ch=0 只量高度(画布高 0, 什么都不画)
func drawItems(p *itemPlan, gh int, lk itemsLook, notesH, ch int) (*canvas, int, int) {
	H := float64(gh) * lk.scale
	s := max(int(28*lk.scale), int(math.Min(64, 0.032*H)))       // 图标边长
	fs := max(10, int(11*lk.scale), int(math.Min(22, 0.0125*H))) // 字号
	sfs := max(9, fs-2)                                          // 小字
	gap := int(float64(s) * 0.22)
	s1 := int(math.Max(28, math.Min(64, 0.032*float64(gh)))) // 宽度按不缩放算: 缩小只为省高度, 字小了横向反而宽裕
	w := s1 + int(float64(s1)*0.22) + int(0.17*float64(gh)) + 8
	ln := sfs + fs/4 // 一行小字的行高
	cv := newCanvas(w, ch)
	icon := func(src string, size int) *scaledImg { // 只量高度时不取图标(不触发下载和缩放)
		if ch <= 0 {
			return nil
		}
		return getIcon(src, size)
	}
	// text 从 (x,y) 起按画布剩余宽度折行逐行画, 行距 step, 返回画完后的 y
	text := func(x, y int, s string, px int, bold bool, col rgba4, step int) int {
		for _, l := range wrapLines(s, px, w-x-4, bold) {
			cv.textOutlined(x, y, l, px, bold, col)
			y += step
		}
		return y
	}
	db := curDB()
	cyan := func(a float32) rgba4 { return rgba4{cBlue2.r, cBlue2.g, cBlue2.b, a} }
	y := 2
	title := "推荐出装"
	if p.Champ != nil {
		title = p.Champ.Title + " · 推荐出装"
	}
	y = text(2, y, title, fs, true, cGold2, fs+fs/3)
	y = text(2, y, p.Src, sfs, false, cGrey1, sfs+fs/3)
	y = text(2, y, p.Warn, sfs, false, cAmber, ln) // 推荐库落后游戏版本(dbfresh.go)
	y = text(2, y, p.Note, sfs, false, cGrey1, sfs+fs/3)
	if len(p.Start) > 0 {
		y += gap / 2
		y = text(2, y, "出门装", fs, true, cGold2, fs+fs/3)
		ss := s * 8 / 10
		x := 2
		for _, st := range p.Start {
			if x+ss > w {
				x = 2
				y += ss + 4
			}
			cv.image(x, y, icon(itemSrc(st[0]), ss), 1, false)
			cv.strokeRound(float64(x)-0.5, float64(y)-0.5, float64(x+ss)+0.5, float64(y+ss)+0.5, 3, 1.2, rgba4{0, 0, 0, 0.75})
			if st[1] != "1" {
				cv.textOutlined(x+ss-sfs, y+ss-sfs, "×"+st[1], sfs, true, cGold1)
			}
			x += ss + 4
		}
		y += ss + fs/3
		var names []string
		for _, st := range p.Start {
			n := itemName(st[0])
			if st[1] != "1" {
				n += "×" + st[1]
			}
			names = append(names, n)
		}
		y = text(2, y, strings.Join(names, " + "), sfs, false, cGold1, ln)
		line, col := fmt.Sprintf("共 %d 金币", p.StartCost), cGrey1
		if p.Live && p.Gold >= p.StartCost {
			line, col = fmt.Sprintf("可以买 · 共 %d 金币", p.StartCost), cBlue2
		}
		y = text(2, y, line, sfs, true, col, ln) - ln + sfs + gap
	}
	y += gap // 下面图标的发光边框往外伸 3~5 像素, 不能压到上面的字
	var owned, todo []planRow
	nAff := 0
	for i := range p.Rows {
		switch r := p.Rows[i]; r.State {
		case "owned":
			owned = append(owned, r)
		default:
			todo = append(todo, r)
			if r.Afford {
				nAff++
			}
		}
	}
	// 已有成装: 一行灰色小图标 + 对勾
	if len(owned) > 0 {
		y += 2
		os := s * 7 / 10
		x := 2
		for _, r := range owned {
			if x+os > w {
				x = 2
				y += os + 4
			}
			cv.image(x, y, icon(itemSrc(r.ID), os), 0.55, true)
			cv.strokeRound(float64(x)-0.5, float64(y)-0.5, float64(x+os)+0.5, float64(y+os)+0.5, 3, 1.2, rgba4{0, 0, 0, 0.75})
			cx, cy, cr := float64(x+os)-float64(os)*0.16, float64(y+os)-float64(os)*0.16, float64(os)*0.2
			cv.fillRound(cx-cr, cy-cr, cx+cr, cy+cr, cr, cBlue2)
			cv.text(int(cx-float64(sfs)*0.42), int(cy-float64(sfs)*0.62), "✓", sfs, true, cBlack)
			x += os + 4
		}
		y += os + gap
	}
	if p.Live && len(todo) > 0 {
		line, col := fmt.Sprintf("金币 %d", p.Gold), cGold1
		if nAff > 0 {
			line, col = fmt.Sprintf("金币 %d · 够买 %d 件", p.Gold, nAff), cBlue2
		}
		y = text(2, y, line, sfs, true, col, sfs+fs/2)
	}
	// 待买: 每件都写名字和状态; 钱够的连着标「可以买」, 第一件买不起的写还差多少
	for _, r := range todo {
		it := db.Items[r.ID]
		if it == nil {
			continue
		}
		next := r.State == "next"
		is := s // 图标边长
		if lk.oneLine {
			is = s * 3 / 4
		}
		ix := 2
		ic := icon(itemSrc(r.ID), is)
		fx0, fy0, fx1, fy1 := float64(ix), float64(y), float64(ix+is), float64(y+is)
		switch {
		case r.Afford:
			cv.strokeRound(fx0-3, fy0-3, fx1+3, fy1+3, 4, 5, cyan(0.35))
			cv.image(ix, y, ic, 1, false)
			cv.strokeRound(fx0-1, fy0-1, fx1+1, fy1+1, 3, 2, cBlue2)
		case next:
			cv.strokeRound(fx0-3, fy0-3, fx1+3, fy1+3, 4, 5, rgba4{cGold3.r, cGold3.g, cGold3.b, 0.35})
			cv.image(ix, y, ic, 1, false)
			cv.strokeRound(fx0-1, fy0-1, fx1+1, fy1+1, 3, 2, cGold2)
		default:
			cv.image(ix, y, ic, 0.9, false)
			cv.strokeRound(fx0-0.5, fy0-0.5, fx1+0.5, fy1+0.5, 3, 1.5, rgba4{0, 0, 0, 0.75})
		}
		tx := ix + is + gap
		nameCol, nameBold := cGold1, r.Afford || next
		if !nameBold {
			nameCol = rgba4{cGold1.r, cGold1.g, cGold1.b, 0.85}
		}
		sub, col, bold := itemStatus(p, r, nAff, lk.oneLine)
		buy := ""
		if p.Live && r.Buy != "" { // 钱不够: 先买能买的配件
			buy = "可先买 " + itemName(r.Buy) + " · " + itoa(r.BuyAt)
		}
		if lk.oneLine {
			nw, nh := textSize(it.Name, fs, nameBold)
			sw, sh := textSize(sub, sfs, bold)
			ty := y + max(0, (is-nh)/2)
			var bottom int
			if tx+nw+gap+sw <= w-4 { // 状态靠右, 和名字同一行
				cv.textOutlined(tx, ty, it.Name, fs, nameBold, nameCol)
				cv.textOutlined(w-4-sw, ty+nh-sh, sub, sfs, bold, col)
				bottom = max(y+is, ty+nh)
			} else { // 名字长/状态长: 状态挪到下一行
				bottom = max(y+is, text(tx, ty, it.Name, fs, nameBold, nameCol, fs+fs/4))
				bottom = text(tx, bottom, sub, sfs, bold, col, ln)
			}
			bottom = text(tx, bottom, buy, sfs, true, cBlue2, ln)
			y = bottom + gap*3/4
			continue
		}
		sy := text(tx, y, it.Name, fs, nameBold, nameCol, fs+fs/4)
		sy = text(tx, sy, sub, sfs, bold, col, ln)
		sy = text(tx, sy, buy, sfs, true, cBlue2, ln)
		sy = text(tx, sy, r.Why, sfs, false, cBlue1, ln)
		y += max(is, sy-ln+sfs-y) + gap // sy-ln+sfs: 最后一行字的底
	}
	must := y
	// 说明: 按优先级(调整理由 > 换核心 > 乐队 > 已选海克斯图标 > 出装风格)放, 放不下的整块省掉, 不切半截
	y += gap / 2
	fits := func(h int) bool { return y+h+4 <= notesH }
	nLines := func(s string, bold bool) int { return len(wrapLines(s, sfs, w-6, bold)) }
	if len(p.Adjust) > 0 {
		n := 1
		for _, a := range p.Adjust {
			n += nLines(a, false)
		}
		if fits(ln * n) {
			y = text(2, y, "按已选海克斯调整:", sfs, true, cGold2, ln)
			for _, a := range p.Adjust {
				y = text(2, y, a, sfs, false, cAmber, ln)
			}
		}
	}
	if p.Dir != "" && fits(ln*nLines(p.Dir, false)+fs/4) { // 跟着身上的装备换了核心
		y = text(2, y, p.Dir, sfs, false, cyan(1), ln) + fs/4
	}
	if p.Band != "" && fits(ln*(nLines(p.Band, true)+nLines(p.BandTip, false))) { // 本局乐队(海克斯大乱斗 4.0) + 具体怎么做(bandadvice.go)
		y = text(2, y, p.Band, sfs, true, cGold2, ln)
		y = text(2, y, p.BandTip, sfs, false, cBlue2, ln)
	}
	if p.Mayhem && len(p.Picked) > 0 {
		as := s * 7 / 10
		perRow := max(1, (w+2)/(as+4))
		if rows := (len(p.Picked) + perRow - 1) / perRow; fits(gap + sfs + 4 + rows*(as+4)) {
			y += gap
			cv.textOutlined(2, y, "已选海克斯", sfs, true, cGold2)
			y += sfs + 4
			x := 2
			for _, id := range p.Picked {
				if x+as > w {
					x = 2
					y += as + 4
				}
				cv.image(x, y, icon(augSrc(id), as), 1, false)
				x += as + 4
			}
			y += as + 4
		}
	}
	if p.Style != "" { // 出装风格和依据(托盘里可以改)
		st := "出装风格: " + p.Style
		if p.StyleNote != "" {
			st += "; " + p.StyleNote
		}
		if fits(ln * nLines(st, false)) {
			y = text(2, y, st, sfs, false, cGrey1, ln)
		}
	}
	if y == must+gap/2 { // 一条说明都没放: 不留装备下面那点空
		y = must
	}
	return cv, must, y
}

// wrapLines 按像素宽折行, 不限行数(左侧出装用: 宁可多占一行也不丢字; 面板用的 wrapText 最多 3 行多就截断);
// 量宽和画的粗细一致。不在数字/英文单词中间断行(同 wrapText)
func wrapLines(s string, px, maxW int, bold bool) []string {
	var out []string
	cur := ""
	alnum := func(r rune) bool {
		return r < 128 && (r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z')
	}
	for _, r := range s {
		next := cur + string(r)
		if w, _ := textSize(next, px, bold); w > maxW && cur != "" {
			rs := []rune(cur)
			k := len(rs)
			for alnum(r) && k > 0 && alnum(rs[k-1]) {
				k--
			}
			if k > 0 && k < len(rs) {
				out = append(out, string(rs[:k]))
				cur = string(rs[k:]) + string(r)
			} else {
				out = append(out, cur)
				cur = string(r)
			}
			continue
		}
		cur = next
	}
	if cur != "" {
		out = append(out, cur)
	}
	return out
}

// itemStatus 待买那件的状态文字和颜色; short = 一行一件的排法(写短一点, 好和名字放在同一行)
func itemStatus(p *itemPlan, r planRow, nAff int, short bool) (string, rgba4, bool) {
	price := itoa(r.Cost) + " 金币"
	if short {
		price = itoa(r.Cost)
	}
	switch {
	case !p.Live:
	case r.Afford:
		return "可以买 · " + itoa(r.Cost), cBlue2, true
	case r.Short > 0 && nAff > 0: // 前面有能买的: 这个差额是「买完前面那几件之后」的
		return "买完上面的还差 " + itoa(r.Short), cGold2, true
	case r.Short > 0 && short:
		return "还差 " + itoa(r.Short), cGold2, true
	case r.Short > 0:
		return "还差 " + itoa(r.Short) + " 金币", cGold2, true
	case r.Full && short:
		return "背包满了", cGold2, true
	case r.Full:
		return "钱够, 但背包满了", cGold2, true
	}
	return price, cGrey1, false
}

// withBackdrop 左侧出装底下垫一层从左往右渐隐的暗色(不画框): 阵亡时它压在聊天框上, 只靠描边字会和聊天文字搅在一起
func withBackdrop(cv *canvas) *canvas {
	ext := cv.w / 4 // 右边多出一截用来渐隐, 不留硬边
	out := newCanvas(cv.w+ext, cv.h)
	fade := float64(max(6, cv.h/40)) // 上下边也渐隐
	solid := 0.72 * float64(cv.w)
	for x := 0; x < out.w; x++ {
		a := 0.66
		if fx := float64(x); fx > solid {
			a *= 1 - (fx-solid)/(float64(out.w)-solid)
		}
		for y := 0; y < cv.h; y++ {
			v := a
			if d := math.Min(float64(y), float64(cv.h-1-y)); d < fade {
				v *= d / fade
			}
			if v > 0.01 {
				out.put(x, y, rgba4{0.01, 0.03, 0.05, 1}, float32(v))
			}
		}
	}
	out.blit(cv, 0, 0)
	return out
}

// cropH 裁掉画布下方空白
func (c *canvas) cropH(h int) *canvas {
	if h >= c.h || h <= 0 {
		return c
	}
	return &canvas{w: c.w, h: h, px: c.px[:c.w*h*4]}
}

// ---------- 三选一标注 ----------

var augOv struct {
	sig     string
	visible bool
}

// augHideWhy 这一次没标注的原因(三选一还开着却收起时记日志, 查「闪一下没了又出来」)
var augHideWhy string

func augOverlayTick() {
	flushNotes()
	cards, tv, gw, gh, sig := augOverlayCards()
	if len(cards) == 0 {
		if augOv.visible && augHideWhy != "" {
			logf("aug: 三选一还开着, 标注先收起: %s", augHideWhy)
		}
		hideWin(gui.augWin, &augOv.visible)
		augOv.sig = ""
		return
	}
	if sig == augOv.sig && augOv.visible {
		return
	}
	cv, ox, oy := renderAugLabels(cards, tv, gw, gh)
	if cv == nil {
		return
	}
	if layeredShow(gui.augWin, cv, ox, oy, true) {
		augOv.sig, augOv.visible = sig, true
	}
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
	res   thinkResult
	names []string
	ests  []float64
	also  []bool // 和推荐卡差不多的(面板里名字用青色)
	band  string // 本局乐队 id(面板底部的乐队提醒, bandadvice.go)
	x, y  int    // 左上角(屏幕坐标)
	w     int
}

func augOverlayCards() ([]augCard, *thinkView, int, int, string) {
	if lcuAutoGet().NoOverlay {
		return nil, nil, 0, 0, ""
	}
	augState.Lock()
	ok := augState.Active && (augState.Source == "auto" || augState.Source == "f8" || (*flagDev && augState.Source == "test"))
	augHideWhy = ""
	if ok && augState.Source != "test" && time.Since(augState.At) > 6*time.Second {
		ok, augHideWhy = false, "超过 6 秒没扫到卡"
	}
	h, orgX, orgY, orgW, orgH, champ := augState.hwnd, augState.orgX, augState.orgY, augState.orgW, augState.orgH, augState.champ
	// 推荐卡在这里按 markBest 重新评一次(卡位记忆合并后旧的 Best 标记可能对不上), 理由按同一结果写
	var cs []augChoice
	if ok {
		for _, c := range augState.Choices {
			if c.CardR > c.CardL && c.CardB > c.CardT {
				c.Best = false
				cs = append(cs, c)
			}
		}
	}
	augState.Unlock()
	if len(cs) == 0 {
		if ok {
			augHideWhy = "卡没有位置"
		}
		if pc, gw, gh, sig := pentaOverlayCards(); len(pc) > 0 { // 五杀乐队技能卡(pentaui.go)
			return pc, nil, gw, gh, sig
		}
		return nil, nil, 0, 0, ""
	}
	if h != 0 {
		x, y, w, hh, okr := clientRect(h)
		if !okr || x != orgX || y != orgY || w != orgW || hh != orgH || !gameIsForeground(h) {
			augHideWhy = "游戏窗口变了或不在前台"
			return nil, nil, 0, 0, ""
		}
	}
	// 第几屏(每次都记, 用来数屏和扣掉刷新池里见过的卡)
	var ids []string
	for _, c := range cs {
		ids = append(ids, c.ID)
	}
	round := noteScreen(ids)
	// 推荐和文字只按「这几张卡 + 刷新按钮状态 + 已选 + 第几屏」算一次, 之后每次只更新位置:
	// 三选一开着时对手在买装备、自己在涨钱, 出装计划/局势每秒都在变, 跟着重算会让推荐文字一直变(用户 10-16、10-18 反馈)
	key := augContentKey(cs, round, champ)
	augFrozen.Lock()
	ct := augFrozen.c
	if augFrozen.key != key || ct == nil {
		prev := augFrozen.key
		ct = buildAugContent(cs, round, champ)
		augFrozen.key, augFrozen.c = key, ct
		augFrozen.Unlock()
		augContentChanged(prev, key, ct)
	} else {
		augFrozen.Unlock()
	}
	tv := ct.placeThink(cs, orgX, orgY, orgW, orgH)
	var cards []augCard
	var sig strings.Builder
	for i, c := range cs {
		cd := ct.cards[i]
		cd.l, cd.t, cd.r, cd.b = orgX+c.CardL, orgY+c.CardT, orgX+c.CardR, orgY+c.CardB
		cd.textB = 0
		if c.TextB > c.CardT {
			cd.textB = orgY + c.TextB
		}
		cards = append(cards, cd)
		fmt.Fprintf(&sig, "%d,%d,%d,%d,%s,%v,%v;", cd.l, cd.t, cd.r, cd.b, cd.label, cd.reason, cd.reroll)
	}
	if tv != nil {
		fmt.Fprintf(&sig, "think:%d,%d,%d,%v,%s", tv.x, tv.y, tv.w, tv.res.Steps, tv.res.Conflict)
	}
	noteAugShown(ct.cs, tv, round)
	return cards, tv, orgW, orgH, sig.String()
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
	reco.Lock()
	game := reco.gameID
	reco.Unlock()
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
	names := []string{"对局", "英雄", "库", "第几屏", "已选", "装备/阵容/流派", "卡"}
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

// augContentKey 决定推荐内容的输入: 对局/英雄/库/第几屏/已选 + 每张卡(卡位、哪张、刷新按钮状态、认没认准)
func augContentKey(cs []augChoice, round, champ int) string {
	reco.Lock()
	game := reco.gameID
	picked := strings.Join(reco.augPicked, ",")
	items := append([]int(nil), reco.myItems...)
	itemsOK, nAlly, nEnemy := reco.myItemsOK, len(reco.ally), len(reco.enemy)
	vid := reco.variant[variantKey(champ, recoMayhemLocked())]
	reco.Unlock()
	gen := ""
	db := curDB()
	if db != nil {
		gen = db.Generated
	}
	// 自己的成装(买了/卖了成装, 装备前提会变)、手选流派、装备/阵容从不知道变知道: 这些要重算;
	// 金币、对手的装备每秒在变, 不进键(推荐卡的统计部分不依赖它们, 机制理由按刚打开时的局势写)
	var finals []string
	for _, it := range items {
		id := strconv.Itoa(it)
		if db != nil && db.Items[id] != nil && db.Items[id].Final {
			finals = append(finals, id)
		}
	}
	sort.Strings(finals)
	ctxKey := fmt.Sprintf("%v/%v/%v/%s/%s", itemsOK, nAlly > 0, nEnemy > 0, vid, strings.Join(finals, ","))
	var b strings.Builder
	fmt.Fprintf(&b, "%d|%d|%s|%d|%s|%s|", game, champ, gen, round, picked, ctxKey+"/"+headlinerNow())
	for _, c := range cs {
		fmt.Fprintf(&b, "%d:%s:%d:%v:%s;", c.Slot, c.ID, c.Reroll, c.Ambig, c.Sticker)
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

// buildAugContent 算推荐、标签、理由横幅、刷新建议(cs 会被复制, 不改调用方的)
func buildAugContent(in []augChoice, round, champ int) *augContent {
	cs := append([]augChoice(nil), in...)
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
		tv = &thinkView{res: th, band: headlinerNow()}
		for _, c := range cs {
			tv.names = append(tv.names, c.Name)
			tv.ests = append(tv.ests, c.Est)
		}
	}
	also := alsoOK(cs, tv)
	if tv != nil {
		tv.also = also
	}
	reroll, rerollBest := rerollAdviceEV(cs, tv, ctx.champ, round, ctx)
	ct := &augContent{cs: cs, tv: tv}
	for i, c := range cs {
		cd := augCard{best: c.Best, reroll: reroll[i], also: also[i]}
		cd.label, cd.weak = augPill(c)
		if also[i] && c.Est > 0 {
			cd.label = fmt.Sprintf("也可以 · %.1f%%", c.Est*100)
		}
		if tv != nil && i < len(tv.res.Combo) && tv.res.Combo[i] != "" && c.Est > 0 { // 和已选凑成社区组合/陷阱
			cd.label = fmt.Sprintf("%s · %.1f%%", tv.res.Combo[i], c.Est*100)
			cd.weak = tv.res.Combo[i] == "陷阱"
		}

		if c.Best {
			cd.label = "★ 推荐"
			if c.Est > 0 {
				cd.label = fmt.Sprintf("★ 推荐 · %.1f%%", c.Est*100) // 和另外两张卡顶上是同一个数
			}
			var others []augChoice
			for j, o := range cs {
				if j != i {
					others = append(others, o)
				}
			}
			cd.reason = augReason(c, others, max(0, 3-len(cs)), ctx)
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
		if st := stickerOf(c.Sticker); st != nil { // 心之钢贴纸(heartsteel.go): 已算进推荐
			cd.label += " · 贴纸" + st.name
			if c.Best {
				cd.reason = append(cd.reason, augLine{"带贴纸「" + st.name + "」: " + st.desc + "(已算进推荐)", 1, 1})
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

// augPill 卡片顶边的小标签: 估计胜率(排序、显示、理由用同一个数); 英雄没有胜率数据时退回 iesdev 档位
func augPill(c augChoice) (string, bool) {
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
	reco.Lock()
	if champID == 0 {
		champID = reco.myChamp
	}
	picked := append([]string(nil), reco.augPicked...)
	ally, enemy := append([]int(nil), reco.ally...), append([]int(nil), reco.enemy...)
	reco.Unlock()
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

// augReason 推荐卡横幅的统计部分(短, 最多三四行): 结论 → 胜率和第二名比 → 装备前提 → 三件套。
// 机制推理覆盖时 thinkBanner 把结论行换成推理理由, 其余行照用。
// kind: 0 结论(大字) 1 普通 2 次要(灰) 3 提醒(琥珀色); prio 越小越先保留(放不下从大的丢)
func augReason(b augChoice, others []augChoice, missing int, ctx augCtx) []augLine {
	db := curDB()
	nm := func(c augChoice) string { return "「" + c.Name + "」" }
	var L []augLine
	add := func(kind, prio int, f string, a ...any) { L = append(L, augLine{fmt.Sprintf(f, a...), kind, prio}) }
	if b.Est <= 0 { // 英雄没有胜率数据: markBest 按档位选的
		if b.Tier > 0 {
			add(0, 0, "本英雄档位最高(T%d)", b.Tier)
		} else {
			add(0, 0, "全局档位最高(T%d)", b.GTier)
		}
		add(2, 5, "这个英雄没有海克斯胜率数据")
	} else {
		add(0, 0, "本英雄胜率最高")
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
	switch augPatchFlag(b.ID) {
	case "新卡":
		add(3, 2, "新卡, 还没有这个版本的胜率数据")
	case "本版改动":
		add(3, 2, "这个版本改过, 胜率还是旧版本的")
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
			add(1, 2, "【%s】在推荐出装里", plan)
		default:
			add(3, 2, "需要【%s】, 出装里没有", db.Items[a.Items[0]].Name)
		}
	}
	// 和(推测)已选的历史高胜率三件套(只是筛选后的历史样本, 不参与排序)
	if t, _, lack := augTrioFor(ctx, b.ID); t != nil {
		if len(lack) == 0 {
			add(1, 3, "和已选的凑成三件套(历史 %.0f%%)", t.WR*100)
		} else {
			add(1, 3, "差%s凑成三件套(历史 %.0f%%)", strings.Join(lack, ""), t.WR*100)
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
	H := float64(gh)
	fs := int(math.Max(13, math.Min(30, 0.017*H)))
	tagFS := int(math.Max(11, math.Min(24, 0.0118*H)))
	const margin = 24 // 外发光留边
	minX, minY, maxX, maxY := math.MaxInt32, math.MaxInt32, math.MinInt32, math.MinInt32
	hasBest := false
	for _, c := range cards {
		minX, minY = min(minX, c.l-margin), min(minY, c.t-fs*2)
		maxX, maxY = max(maxX, c.r+margin), max(maxY, c.b+margin)
		if c.reroll { // 刷新按钮旁的标签
			maxY = max(maxY, c.b+int(0.075*H))
		}
		hasBest = hasBest || c.best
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
	pill := func(cx, top float64, text string, f int, bg, border, fg rgba4) {
		tw, th := textSize(text, f, true)
		pw, ph := float64(tw)+float64(f)*1.3, float64(th)+float64(f)*0.4
		px, py := cx-pw/2, top-ph*0.55 // 骑在卡片顶边上
		cv.fillRound(px, py, px+pw, py+ph, ph/2, bg)
		if border.a > 0 {
			cv.strokeRound(px, py, px+pw, py+ph, ph/2, 1.5, border)
		}
		cv.text(int(px+(pw-float64(tw))/2), int(py+(ph-float64(th))/2), text, f, true, fg)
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
				pill((l+r)/2, t, c.label, fs, rgba4{cBlack.r, cBlack.g, cBlack.b, 0.86}, cyan(0.9), cBlue2)
				continue
			}
			if hasBest { // 其它卡压暗一点, 推荐卡更跳出来(仍看得清字)
				cv.fillRound(l, t, r, b, 12, rgba4{0, 0, 0, 0.32})
			}
			col := cGold1
			if c.weak {
				col = cGrey1
			}
			pill((l+r)/2, t, c.label, fs, rgba4{cBlack.r, cBlack.g, cBlack.b, 0.86}, cGold4, col)
			continue
		}
		// 推荐卡: 外发光 + 边框贴着卡片外沿
		for i, a := range []float32{0.10, 0.18, 0.30} {
			d := float64(12 - i*4)
			cv.strokeRound(l-d, t-d, r+d, b+d, 14+d, 6, cyan(a))
		}
		cv.strokeRound(l-1, t-1, r+1, b+1, 14, 3.5, cyan(0.95))
		pill((l+r)/2, t, c.label, fs*6/5, cyan(0.97), rgba4{}, cBlack)
		if len(c.reason) > 0 {
			top := t + (b-t)*0.70 // 不知道描述到哪时, 最多用卡高下面 30%
			if c.textB > 0 {
				top = float64(c.textB-minY) + 0.010*H
			}
			drawAugBanner(cv, c.reason, l, t, r, b, top, H)
		}
	}
	if panel != nil {
		cv.blit(panel, tv.x-minX, tv.y-minY)
	}
	return cv, minX, minY
}

// drawAugBanner 推荐卡下部的理由: 不画框, 卡片内框底部往上渐隐的暗色衬底 + 一条带菱形的细分隔线,
// 下面是结论(大字, 最多两行)和一两行小字。顶不超过 top(卡面描述文字下方); 放不下的低优先级行丢掉,
// 连结论都放不下就骑在卡片底边上
func drawAugBanner(cv *canvas, lines []augLine, l, t, r, b, top, H float64) {
	fsz := [4]int{int(math.Max(14, 0.0150*H)), int(math.Max(12, 0.0112*H)), int(math.Max(11, 0.0100*H)), int(math.Max(12, 0.0112*H))}
	cols := [4]rgba4{cBlue2, {0.80, 0.88, 0.88, 1}, cGrey1, cAmber}
	kindOf := func(k int) int { return max(0, min(3, k)) }
	bx0, bx1 := l+(r-l)*0.07, r-(r-l)*0.07
	gap := float64(fsz[1]) * 0.45
	pad := float64(fsz[1]) * 0.9
	maxW := int(bx1 - bx0 - pad)
	by1 := b - (b-t)*0.06 // 卡片内框底边之上
	maxH := by1 - top
	shade := rgba4{0.01, 0.035, 0.055, 0.90}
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
		augState.Lock()
		active := augState.Active && (augState.Source == "auto" || augState.Source == "f8")
		var rects [][4]int
		var ids []string
		var slots []int
		for _, c := range augState.Choices {
			rects = append(rects, [4]int{augState.orgX + c.CardL, augState.orgY + c.CardT, augState.orgX + c.CardR, augState.orgY + c.CardB})
			ids = append(ids, c.ID)
			slots = append(slots, c.Slot)
		}
		augState.Unlock()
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
		reco.Lock()
		prior := append([]string(nil), reco.augPicked...)
		reco.Unlock()
		decisionOffer("", prior) // 没记到点了哪张: 照样记下这一屏(赛后用战绩补「选了哪张」)
		return
	}
	reco.Lock()
	n := len(reco.augPicked)
	prior := append([]string(nil), reco.augPicked...)
	added := n == 0 || reco.augPicked[n-1] != id
	if added {
		reco.augPicked = append(reco.augPicked, id)
	}
	reco.Unlock()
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
	cur := db.DDragon
	if p := strings.Split(cur, "."); len(p) >= 2 {
		cur = p[0] + "." + p[1]
	}
	switch {
	case a.Since != "" && a.Since == cur:
		return "新卡"
	case a.Changed != "" && a.Changed == cur:
		return "本版改动"
	}
	return ""
}
