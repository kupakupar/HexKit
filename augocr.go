// augocr.go — 海克斯三选一「OCR 优先」识别 + 实战截图留证
//
// 不依赖预设卡片位置: 对游戏画面中央大块区域做一次系统 OCR, 把每行文字按字间距切段,
// 段落与 239 个强化名做模糊匹配; 同一水平线上出现 >=2 个不同强化名 = 三选一界面,
// 顺便拿到每张卡名字的真实屏幕位置(给游戏内覆盖层用)。图标模板匹配只作 OCR 不可用时的退路。
package main

import (
	"fmt"
	"image"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// cropScale 截取 rc 区域并按整数倍放大(最近邻)
func cropScale(img *image.RGBA, rc image.Rectangle, scale int) *image.RGBA {
	out := image.NewRGBA(image.Rect(0, 0, rc.Dx()*scale, rc.Dy()*scale))
	for y := 0; y < out.Bounds().Dy(); y++ {
		so := img.PixOffset(rc.Min.X, rc.Min.Y+y/scale)
		do := out.PixOffset(0, y)
		if scale == 1 {
			copy(out.Pix[do:do+rc.Dx()*4], img.Pix[so:so+rc.Dx()*4])
			continue
		}
		for x := 0; x < out.Bounds().Dx(); x++ {
			s := so + (x/scale)*4
			copy(out.Pix[do+x*4:do+x*4+4], img.Pix[s:s+4])
		}
	}
	return out
}

type ocrSeg struct {
	text           string
	x0, y0, x1, y1 float64 // 原图坐标
}

// ocrSegments 逐字结果 → 按行、按字间距切成文字段
func ocrSegments(words []ocrLine, rc image.Rectangle, scale int) []ocrSeg {
	byLine := map[int][]ocrLine{}
	for _, w := range words {
		byLine[w.L] = append(byLine[w.L], w)
	}
	var segs []ocrSeg
	k := float64(scale)
	for _, ws := range byLine {
		sort.Slice(ws, func(a, b int) bool { return ws[a].X < ws[b].X })
		hs := make([]int, 0, len(ws))
		for _, w := range ws {
			hs = append(hs, w.H)
		}
		sort.Ints(hs)
		gapMax := 1.6 * float64(hs[len(hs)/2])
		var cur *ocrSeg
		prevRight := 0
		flush := func() {
			if cur != nil {
				segs = append(segs, *cur)
			}
			cur = nil
		}
		for _, w := range ws {
			if cur != nil && float64(w.X-prevRight) > gapMax {
				flush()
			}
			x0, y0 := float64(rc.Min.X)+float64(w.X)/k, float64(rc.Min.Y)+float64(w.Y)/k
			x1, y1 := x0+float64(w.W)/k, y0+float64(w.H)/k
			if cur == nil {
				cur = &ocrSeg{text: w.T, x0: x0, y0: y0, x1: x1, y1: y1}
			} else {
				cur.text += w.T
				cur.x0, cur.y0 = math.Min(cur.x0, x0), math.Min(cur.y0, y0)
				cur.x1, cur.y1 = math.Max(cur.x1, x1), math.Max(cur.y1, y1)
			}
			prevRight = w.X + w.W
		}
		flush()
	}
	return segs
}

// ---------- OCR 预处理 ----------
// Windows OCR 的文字检测在复杂背景(英雄原画/特效)上很不稳定, 像素差一点就整块读不出字。
// 合成测试(30 图 90 个名字): 原图 66%, 亮度拉伸反色 86%, 二值化 87%, 放大两倍 90%, 合并 92%。

func lum(p []uint8) float64 { return 0.299*float64(p[0]) + 0.587*float64(p[1]) + 0.114*float64(p[2]) }

// prepLevels 灰度化后把 90..220 拉满并反色: 亮字变深字浅底, 暗背景被压成白
func prepLevels(src *image.RGBA) *image.RGBA {
	out := image.NewRGBA(src.Bounds())
	for i := 0; i < len(src.Pix); i += 4 {
		v := (lum(src.Pix[i:i+3]) - 90) / 130
		g := uint8(255 - math.Max(0, math.Min(1, v))*255)
		out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = g, g, g, 255
	}
	return out
}

// prepBinary 亮度 > 150 的当文字(黑), 其余白
func prepBinary(src *image.RGBA) *image.RGBA {
	out := image.NewRGBA(src.Bounds())
	for i := 0; i < len(src.Pix); i += 4 {
		g := uint8(255)
		if lum(src.Pix[i:i+3]) > 150 {
			g = 0
		}
		out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = g, g, g, 255
	}
	return out
}

// upscale2 双线性放大两倍
func upscale2(src *image.RGBA) *image.RGBA {
	w, h := src.Bounds().Dx(), src.Bounds().Dy()
	out := image.NewRGBA(image.Rect(0, 0, w*2, h*2))
	for y := 0; y < h*2; y++ {
		fy := math.Max(0, (float64(y)-0.5)/2)
		y0 := int(fy)
		y1 := min(y0+1, h-1)
		ty := fy - float64(y0)
		for x := 0; x < w*2; x++ {
			fx := math.Max(0, (float64(x)-0.5)/2)
			x0 := int(fx)
			x1 := min(x0+1, w-1)
			tx := fx - float64(x0)
			o := out.PixOffset(x, y)
			for c := 0; c < 3; c++ {
				a := float64(src.Pix[src.PixOffset(x0, y0)+c])*(1-tx) + float64(src.Pix[src.PixOffset(x1, y0)+c])*tx
				b := float64(src.Pix[src.PixOffset(x0, y1)+c])*(1-tx) + float64(src.Pix[src.PixOffset(x1, y1)+c])*tx
				out.Pix[o+c] = uint8(a*(1-ty) + b*ty)
			}
			out.Pix[o+3] = 255
		}
	}
	return out
}

type ocrHit struct {
	id  string
	sim float64
	s   ocrSeg
}

// scanByOCR 中央区域多轮 OCR 找同一行上的强化名
func scanByOCR(img *image.RGBA) scanResult {
	var res scanResult
	b := img.Bounds()
	W, H := float64(b.Dx()), float64(b.Dy())
	res.w, res.h = b.Dx(), b.Dy()
	rc := image.Rect(b.Min.X+int(0.12*W), b.Min.Y+int(0.10*H), b.Min.X+int(0.88*W), b.Min.Y+int(0.90*H)).Intersect(b)
	base := 1
	if H <= 900 { // 900p 及以下字太小, 先放大一倍
		base = 2
	}
	if rc.Dx()*base*2 > 9000 || rc.Dy()*base*2 > 9000 {
		res.reason = "画面过大"
		return res
	}
	crop := cropScale(img, rc, base)
	passes := []struct {
		name  string
		prep  func() *image.RGBA
		scale int
	}{
		{"levels", func() *image.RGBA { return prepLevels(crop) }, base},
		{"x2", func() *image.RGBA { return upscale2(crop) }, base * 2},
		{"binary", func() *image.RGBA { return prepBinary(crop) }, base},
	}
	best := map[string]ocrHit{}
	var allSegs []ocrSeg
	for pi, ps := range passes {
		words, err := ocrImage(ps.prep())
		if err != nil {
			if pi == 0 {
				res.reason = err.Error()
				res.ocrFail = true
				return res
			}
			continue
		}
		segs := ocrSegments(words, rc, ps.scale)
		allSegs = append(allSegs, segs...)
		for _, sg := range segs {
			if sg.y1-sg.y0 > 0.1*H || sg.x1-sg.x0 > 0.4*W { // 异常大的文字框不当卡名
				continue
			}
			if id, sim := matchAugName(sg.text, nil); id != "" && sim >= 0.8 && sim > best[id].sim {
				best[id] = ocrHit{id, sim, sg}
			}
		}
		if len(best) >= 3 { // 三个都有了就不再加跑(注意: 真实画面上第一轮读不到很常见, 不能提前放弃)
			break
		}
	}
	var hits []ocrHit
	for _, h := range best {
		hits = append(hits, h)
	}
	sort.Slice(hits, func(a, c int) bool { return hits[a].id < hits[c].id })
	for _, h := range hits {
		res.ocrText = append(res.ocrText, fmt.Sprintf("%s(%.2f)", h.s.text, h.sim))
	}
	if *flagDev && len(hits) < 2 { // 开发模式: 把文字段带回去便于排查
		for _, sg := range allSegs {
			if len([]rune(sg.text)) <= 16 {
				res.ocrText = append(res.ocrText, fmt.Sprintf("[%s @%.0f,%.0f]", sg.text, (sg.x0+sg.x1)/2, (sg.y0+sg.y1)/2))
			}
		}
	}
	if len(hits) == 0 {
		res.reason = "画面里没有海克斯名字"
		return res
	}
	// 按行聚类: 名字中心 y 相差 3.5% 画面高度以内算同一行, 取强化名最多的一行
	tol := 0.035 * H
	var row []ocrHit
	for _, h := range hits {
		cy := (h.s.y0 + h.s.y1) / 2
		var cl []ocrHit
		for _, o := range hits {
			if math.Abs((o.s.y0+o.s.y1)/2-cy) <= tol {
				cl = append(cl, o)
			}
		}
		if len(cl) > len(row) {
			row = cl
		}
	}
	// 同一个强化/同一位置只留相似度最高的
	sort.Slice(row, func(a, c int) bool { return row[a].sim > row[c].sim })
	var picked []ocrHit
	for _, h := range row {
		dup := false
		for _, p := range picked {
			pc, hc := (p.s.x0+p.s.x1)/2, (h.s.x0+h.s.x1)/2
			if p.id == h.id || math.Abs(pc-hc) < 0.06*W {
				dup = true
			}
		}
		if !dup && len(picked) < 3 {
			picked = append(picked, h)
		}
	}
	if len(picked) < 2 {
		res.near = true
		res.reason = "只读到 1 个海克斯名字: " + curDB().Augments[picked[0].id].Name
		return res
	}
	sort.Slice(picked, func(a, c int) bool { return picked[a].s.x0 < picked[c].s.x0 })
	me := session.MyChamp()
	res.champ = me
	for _, h := range picked {
		ch := augChoiceOf(h.id, me)
		ch.By, ch.Slot, ch.Score = "ocr", slotOfX((h.s.x0+h.s.x1)/2-float64(b.Min.X), W, H), round3(h.sim)
		ch.PX, ch.PY = int((h.s.x0+h.s.x1)/2), int((h.s.y0+h.s.y1)/2)
		ch.PH, ch.PW = int(h.s.y1-h.s.y0), int(h.s.x1-h.s.x0)
		// 由名字位置推卡片矩形(布局比例见 scanBands)
		ch.CardL, ch.CardR = ch.PX-int(cardHalfW*H), ch.PX+int(cardHalfW*H)
		ch.CardT, ch.CardB = ch.PY-int((nameMidY-cardTopY)*H), ch.PY+int((cardBotY-nameMidY)*H)
		res.choices = append(res.choices, ch)
	}
	markBest(res.choices)
	res.ok = true
	return res
}

// ---------- 按卡位逐条识别(主路线) ----------
// 国服海克斯大乱斗三选一的实测布局(2560x1440 全屏与 2544x1353 窗口化一致, 相对画面高度 H):
// 三张竖卡中心 x = W/2 + {-1,0,1}×0.34H; 卡顶 0.18H, 卡底 0.66H, 半宽 0.148H; 名字(大号白字)在 0.41H。
// 真实截图测试: 每条名字带依次试 原图 → 放大两倍 → 二值化, 33/33 全对, 每次扫描约 50ms。
const (
	cardDX    = 0.34
	cardTopY  = 0.18
	cardBotY  = 0.66
	cardHalfW = 0.148
	nameMidY  = 0.41
	nameY0    = 0.365
	nameY1    = 0.455
	nameHalfW = 0.15
)

// slotOfX 截图里的横坐标属于第几张卡(卡中心 x = W/2 + {-1,0,1}×0.34H)
func slotOfX(x, W, H float64) int {
	k := int(math.Round((x-W/2)/(cardDX*H))) + 1
	return max(0, min(2, k))
}

// bandHasText 名字带里有没有像白字的亮像素(没有就不必 OCR, 平时省 CPU)
func bandHasText(img *image.RGBA, rc image.Rectangle) bool {
	bright, n := 0, 0
	for y := rc.Min.Y; y < rc.Max.Y; y += 2 {
		for x := rc.Min.X; x < rc.Max.X; x += 2 {
			o := img.PixOffset(x, y)
			if lum(img.Pix[o:o+3]) > 190 {
				bright++
			}
			n++
		}
	}
	if n == 0 {
		return false
	}
	r := float64(bright) / float64(n)
	return r > 0.003 && r < 0.35
}

// scanBands 按已知卡位裁出三条名字带分别 OCR; 返回每个卡位读到的强化(没读到为空)
func scanBands(img *image.RGBA) (res scanResult, fresh [3]bool) {
	b := img.Bounds()
	W, H := float64(b.Dx()), float64(b.Dy())
	res.w, res.h = b.Dx(), b.Dy()
	me := session.MyChamp()
	res.champ = me
	anyText := false
	nAnvil := 0
	var penta [3]int // 五杀乐队技能卡: 1~4 = Q/W/E/R
	for k := 0; k < 3; k++ {
		cx := float64(b.Min.X) + W/2 + float64(k-1)*cardDX*H
		rc := image.Rect(int(cx-nameHalfW*H), b.Min.Y+int(nameY0*H), int(cx+nameHalfW*H), b.Min.Y+int(nameY1*H)).Intersect(b)
		if rc.Dx() < 40 || rc.Dy() < 10 || !bandHasText(img, rc) {
			continue
		}
		anyText = true
		crop := cropScale(img, rc, 1)
		passes := []struct {
			prep  func() *image.RGBA
			scale int
		}{
			{func() *image.RGBA { return crop }, 1},
			{func() *image.RGBA { return upscale2(crop) }, 2},
			{func() *image.RGBA { return prepBinary(crop) }, 1},
		}
		for _, ps := range passes {
			words, err := ocrImage(ps.prep())
			if err != nil {
				res.ocrFail = true
				res.reason = err.Error()
				return
			}
			bestID, bestSim := "", 0.0
			var bestSeg ocrSeg
			segs := ocrSegments(words, rc, ps.scale)
			if special := specialCard(segs); special != 0 { // 不是海克斯: 选属性(属性锻造器) / 五杀乐队的技能卡
				if special < 0 {
					nAnvil++
				} else {
					penta[k] = special
				}
				break
			}
			for _, sg := range segs {
				if id, sim := matchAugName(sg.text, nil); id != "" && sim >= 0.75 && sim > bestSim {
					bestID, bestSim, bestSeg = id, sim, sg
				}
			}
			if bestID == "" {
				continue
			}
			ch := augChoiceOf(bestID, me)
			ch.By, ch.Slot, ch.Score = "ocr", k, round3(bestSim)
			ch.Sticker = detectSticker(img, k, bestID)   // 心之钢贴纸(只在心之钢局/乐队未知时读)
			ch.Badges = detectCardBadges(img, k, bestID) // 卡底官方信号(潜力组合/额外强化/近期上新), 只读事实不改估值
			ch.PX, ch.PY = int((bestSeg.x0+bestSeg.x1)/2), int((bestSeg.y0+bestSeg.y1)/2)
			ch.PW, ch.PH = int(bestSeg.x1-bestSeg.x0), int(bestSeg.y1-bestSeg.y0)
			ch.CardL, ch.CardR = int(cx-cardHalfW*H)-b.Min.X, int(cx+cardHalfW*H)-b.Min.X
			ch.CardT, ch.CardB = int(cardTopY*H), int(cardBotY*H)
			ch.PX -= b.Min.X
			ch.PY -= b.Min.Y
			res.choices = append(res.choices, ch)
			res.ocrText = append(res.ocrText, fmt.Sprintf("卡%d:%s(%.2f)", k+1, bestSeg.text, bestSim))
			fresh[k] = true
			break
		}
	}
	markBest(res.choices)
	nPenta := 0
	for _, p := range penta {
		if p > 0 {
			nPenta++
		}
	}
	// 先定整屏是什么界面: 海克斯名字里没有「碎片/锻造器」, 读到一张选属性的卡就是选属性界面(别的卡位凑出的海克斯名是误读);
	// 两张五杀技能卡(或一张而没有别的海克斯)就是五杀乐队界面
	switch {
	case nAnvil >= 1: // 选属性的三张卡(4.0: 真实伤害乐队掉的锻造器、厄斐琉斯贴纸…): 不当三选一
		res.choices, fresh = nil, [3]bool{}
		res.special, res.reason = "anvil", "选属性(属性锻造器), 不是海克斯三选一"
	case nPenta >= 2 || (nPenta == 1 && len(res.choices) <= 1):
		res.choices, fresh = nil, [3]bool{}
		res.penta = penta
		res.special, res.reason = "penta", "五杀乐队: 强化哪个技能"
	case len(res.choices) >= 2:
		res.ok = true
	case len(res.choices) == 1:
		res.near = true
		res.reason = "只读到 1 张卡: " + res.choices[0].Name
	case anyText:
		res.reason = "卡位上有文字但不是海克斯名字"
	default:
		res.reason = "未检测到三选一"
	}
	return
}

// pentaCardNames 五杀乐队技能卡的卡名(游戏文字 GoH_PentakillAug_1~4_Name): 重型 = Q、力量 = W、鞭挞 = E、厄运 = R
var pentaCardNames = map[string]int{"重型": 1, "力量": 2, "鞭挞": 3, "厄运": 4}

// specialCard 一张卡名字带里读到的文字是不是「不是海克斯」的卡: -1 = 选属性(卡名「XX碎片」, 下面标「属性锻造器」),
// 1~4 = 五杀乐队技能卡(Q/W/E/R), 0 = 都不是
func specialCard(segs []ocrSeg) int {
	for _, sg := range segs {
		t := normName(sg.text)
		if strings.Contains(t, "锻造器") || (strings.HasSuffix(t, "碎片") && len([]rune(t)) <= 8) {
			return -1
		}
	}
	for _, sg := range segs {
		if k := pentaCardNames[normName(sg.text)]; k > 0 {
			return k
		}
	}
	return 0
}

// ---------- 卡底官方信号识别(潜力组合 / 额外强化 / 近期上新) ----------
// 仅作为只读事实信号透出并写入 decisions.jsonl 积累校准数据, 校准前绝不改动推荐估值 V。

var cardBadgeKeywords = []string{"潜力组合", "额外强化", "近期上新"}

type cardBadgeKey struct {
	slot int
	id   string
}

var cardBadgeSeen struct {
	sync.Mutex
	game  int64
	epoch int
	found map[cardBadgeKey][]string
	tries map[cardBadgeKey]int
	seen  map[cardBadgeKey]time.Time
}

func badgeScreenGone() {
	cardBadgeSeen.Lock()
	had := cardBadgeSeen.found != nil
	cardBadgeSeen.Unlock()
	if had {
		badgeOfferClosed()
	}
}

func badgeOfferClosed() {
	cardBadgeSeen.Lock()
	cardBadgeSeen.epoch++
	cardBadgeSeen.found, cardBadgeSeen.tries, cardBadgeSeen.seen = nil, nil, nil
	cardBadgeSeen.Unlock()
}

// matchCardBadges 从卡底 OCR 文本提取官方信号关键词(保持稳定顺序, 去重)。
func matchCardBadges(text string) []string {
	norm := normName(text)
	if norm == "" {
		return nil
	}
	var out []string
	for _, kw := range cardBadgeKeywords {
		if strings.Contains(norm, kw) {
			out = append(out, kw)
		}
	}
	return out
}

// detectCardBadges 轻量化读取第 k 卡位卡底(0.60H~0.665H)的官方徽章信号, 每屏每卡最多试 2 次并缓存。
func detectCardBadges(img *image.RGBA, k int, id string) []string {
	if img == nil || k < 0 || k > 2 || id == "" {
		return nil
	}
	game := session.GameID()
	bk := cardBadgeKey{k, id}
	cardBadgeSeen.Lock()
	if cardBadgeSeen.game != game || cardBadgeSeen.found == nil {
		cardBadgeSeen.game = game
		cardBadgeSeen.found = map[cardBadgeKey][]string{}
		cardBadgeSeen.tries = map[cardBadgeKey]int{}
		cardBadgeSeen.seen = map[cardBadgeKey]time.Time{}
	}
	if at, ok := cardBadgeSeen.seen[bk]; ok && time.Since(at) > 15*time.Second {
		delete(cardBadgeSeen.found, bk)
		delete(cardBadgeSeen.tries, bk)
	}
	cardBadgeSeen.seen[bk] = time.Now()
	if got, ok := cardBadgeSeen.found[bk]; ok || cardBadgeSeen.tries[bk] >= 2 {
		cp := append([]string(nil), got...)
		cardBadgeSeen.Unlock()
		return cp
	}
	cardBadgeSeen.tries[bk]++
	epoch := cardBadgeSeen.epoch
	cardBadgeSeen.Unlock()

	b := img.Bounds()
	W, H := float64(b.Dx()), float64(b.Dy())
	cx := float64(b.Min.X) + W/2 + float64(k-1)*cardDX*H
	rc := image.Rect(int(cx-0.135*H), b.Min.Y+int(0.60*H), int(cx+0.135*H), b.Min.Y+int(0.665*H)).Intersect(b)
	if rc.Dx() < 40 || rc.Dy() < 12 || !bandHasText(img, rc) {
		return nil
	}
	words, err := ocrImage(cropScale(img, rc, 1))
	if err != nil {
		return nil
	}
	var sb strings.Builder
	for _, w := range words {
		sb.WriteString(w.T)
	}
	badges := matchCardBadges(sb.String())

	cardBadgeSeen.Lock()
	if cardBadgeSeen.epoch == epoch && cardBadgeSeen.game == game && cardBadgeSeen.found != nil {
		if len(badges) > 0 {
			cardBadgeSeen.found[bk] = append([]string(nil), badges...)
		} else if cardBadgeSeen.tries[bk] >= 2 {
			cardBadgeSeen.found[bk] = nil
		}
	}
	cardBadgeSeen.Unlock()
	if len(badges) > 0 {
		logf("aug: 卡底信号 卡%d %s → %s", k+1, augName(id), strings.Join(badges, "/"))
	}
	return badges
}

// ---------- 实战截图留证(定位国服真实界面用) ----------

var captureMu sync.Mutex
var lastNearCapture time.Time

type captureJob struct {
	img *image.RGBA
	tag string
}

var captureQ = make(chan captureJob, 2)

func init() {
	go func() {
		for j := range captureQ {
			saveCapture(j.img, j.tag)
		}
	}()
}

// queueCapture 交给后台保存; 队列满(磁盘慢)就丢掉这张, 不积压内存、不阻塞扫描
func queueCapture(img *image.RGBA, tag string) {
	select {
	case captureQ <- captureJob{img, tag}:
	default:
	}
}

func capturesDir() string { return filepath.Join(dataDir(), "captures") }

// saveCapture 存一张截图到 captures/, 只保留最近 15 张
func saveCapture(img *image.RGBA, tag string) {
	if img == nil {
		return
	}
	captureMu.Lock()
	defer captureMu.Unlock()
	if tag == "near" {
		if time.Since(lastNearCapture) < 20*time.Second {
			return
		}
		lastNearCapture = time.Now()
	}
	dir := capturesDir()
	_ = os.MkdirAll(dir, 0o755)
	fn := filepath.Join(dir, time.Now().Format("20060102_150405")+"_"+tag+".jpg")
	if f, err := os.Create(fn); err == nil {
		_ = jpeg.Encode(f, img, &jpeg.Options{Quality: 82})
		f.Close()
	}
	ents, _ := os.ReadDir(dir)
	var jpgs []string
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".jpg") {
			jpgs = append(jpgs, e.Name())
		}
	}
	sort.Strings(jpgs)
	for len(jpgs) > 15 {
		_ = os.Remove(filepath.Join(dir, jpgs[0]))
		jpgs = jpgs[1:]
	}
}
