// gui_items_overlay.go — 局内左侧透明实时出装覆盖层
package main

import (
	"fmt"
	"image"
	"image/draw"
	"math"
	"strings"
	"sync"
	"time"
)

// ---------- 左侧出装 ----------

var itemsOv struct {
	sig     string
	visible bool
	plan    *itemPlan
	planAt  time.Time
}

// 左侧出装的竖直范围(相对游戏画面高度)。阵亡时左上角有死亡回顾 + 商店按钮(4.0 实战 1080p 默认界面缩放到 0.45H),
// 出装挪到它下面, 往下可以用到 0.95H(4.0 默认界面左下角是空的; 聊天框在 0.47~0.72H, 底下垫了暗底, 压在上面也看得清)。
// 活着时左上角是空的(只有最上面的目标信息框到 0.14H), 从 0.15H 开始, 先争取在 0.46H 以内放下(再往下是聊天框), 放不下再往下延。
// 装备一件都不省略: 放不下时依次省说明、改成一行一件、缩小字号(itemsLooks*)
const itemsTopY, itemsDeadTopY, itemsAliveBotY, itemsBotY = 0.15, 0.47, 0.46, 0.95

func itemsOverlayTick() {
	inGame := session.InGame()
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
	fresh, dead, game := session.DeadStatus()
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
		orgX, orgY := augOrigin()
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
