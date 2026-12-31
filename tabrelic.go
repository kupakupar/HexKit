// tabrelic.go — 按 Tab 时屏幕顶部游戏自带的 4 个血包计时 → 校准小地图上的血包倒计时
//
// 按着 Tab 时屏幕顶部正中有一条: 4 格, 每格一个绿十字。大十字 = 血包在; 小十字上面写着 m:ss = 还有多久重生。
// 4 格从左到右 = 左下(蓝色方/ORDER)远的、左下近中间的、右上近中间的、右上远的(10-18 两张实战截图和同一帧小地图对过:
// 1:58 时只有第 2 格是大十字, 小地图上只有左下近中间那个在; 2:42 时第 1、4 格是大十字, 小地图上是远的那一对)。
// 位置不靠预设: 在顶部正中一条里找绿色十字块(大的约 0.014H 见方, 小的约 0.007H), 正好 4 个且间距均匀才用; 数字用 Windows OCR 读。
// 按到小地图上学到的血包(relic.go): 远/近按首次刷新时间分, 左下/右上按在小地图中心的哪一边分;
// 同一帧小地图上看得清的血包要和计时一致(大十字的那个在、计时中的不在), 有矛盾就不用(位置可能学错了)。
package main

import (
	"image"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

type relicCell struct {
	x     float64 // 格子中心(截图像素)
	avail bool    // 大十字: 在
	secs  int     // 还有多久重生(秒); -1 = 读不出
}

var tabRelicBusy atomic.Bool
var tabRelicLast atomic.Int64  // 上次读的时刻(unix 毫秒)
var tabRelicCalib atomic.Int64 // 本局按顶部计时校准过几次(局末汇总用)

// tabRelicPanel 找顶部的 4 个血包格; 不是 4 个/间距不对返回 nil
func tabRelicPanel(img *image.RGBA) []relicCell {
	W, H := img.Rect.Dx(), img.Rect.Dy()
	fh := float64(H)
	x0, x1 := int(float64(W)/2-0.16*fh), int(float64(W)/2+0.18*fh)
	y1 := int(0.05 * fh)
	if x0 < 0 || x1 > W || y1 < 10 {
		return nil
	}
	w, h := x1-x0, y1
	mask := make([]bool, w*h)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			o := img.PixOffset(img.Rect.Min.X+x0+x, img.Rect.Min.Y+y)
			r, g, b := int(img.Pix[o]), int(img.Pix[o+1]), int(img.Pix[o+2])
			mask[y*w+x] = g > 110 && g-(r+b)/2 > 60
		}
	}
	type blob struct {
		area           int
		cx, cy         float64
		minY, maxY, bw int
	}
	var blobs []blob
	seen := make([]bool, len(mask))
	for i, m := range mask {
		if !m || seen[i] {
			continue
		}
		stack := []int{i}
		seen[i] = true
		var bl blob
		minX, maxX := w, 0
		bl.minY = h
		var sx, sy float64
		for len(stack) > 0 {
			k := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			x, y := k%w, k/w
			bl.area++
			sx, sy = sx+float64(x), sy+float64(y)
			minX, maxX, bl.minY, bl.maxY = min(minX, x), max(maxX, x), min(bl.minY, y), max(bl.maxY, y)
			for _, d := range [4][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
				nx, ny := x+d[0], y+d[1]
				if nx >= 0 && ny >= 0 && nx < w && ny < h {
					if j := ny*w + nx; mask[j] && !seen[j] {
						seen[j] = true
						stack = append(stack, j)
					}
				}
			}
		}
		bl.cx, bl.cy, bl.bw = float64(x0)+sx/float64(bl.area), sy/float64(bl.area), maxX-minX+1
		a := float64(bl.area) / (fh * fh)
		if a >= 1.5e-5 && a <= 1.6e-4 && bl.cy < 0.035*fh {
			blobs = append(blobs, bl)
		}
	}
	if len(blobs) != 4 {
		return nil
	}
	sort.Slice(blobs, func(a, b int) bool { return blobs[a].cx < blobs[b].cx })
	gap := (blobs[3].cx - blobs[0].cx) / 3
	if gap < 0.03*fh || gap > 0.06*fh {
		return nil
	}
	cells := make([]relicCell, 4)
	for i, bl := range blobs {
		if math.Abs(bl.cx-(blobs[0].cx+gap*float64(i))) > 0.25*gap {
			return nil
		}
		cells[i] = relicCell{x: bl.cx, avail: float64(bl.area)/(fh*fh) >= 5.5e-5, secs: -1}
	}
	return cells
}

var relicTimeRe = regexp.MustCompile(`(\d{1,2})[:：.;](\d{2})`)

// tabRelicTimes 用 OCR 读小十字上面的 m:ss
func tabRelicTimes(img *image.RGBA, cells []relicCell) error {
	H := float64(img.Rect.Dy())
	var need bool
	for _, c := range cells {
		need = need || !c.avail
	}
	if !need {
		return nil
	}
	half := 0.022 * H
	rc := image.Rect(int(cells[0].x-half), 0, int(cells[3].x+half), int(0.024*H)).Add(img.Rect.Min).Intersect(img.Rect)
	// 直接识别会漏掉细的「1」(1:24 读成 :24); 白字转成白底黑字、四周留白后就稳了(两张实战截图 4/4)
	const scale, pad = 2, 20
	words, err := ocrImage(padImage(prepWhite(cropScale(img, rc, scale)), pad))
	if err != nil {
		return err
	}
	// 同一格的字可能被拆成几个词: 按格子把词拼起来再找 m:ss
	texts := make([]string, len(cells))
	sort.Slice(words, func(a, b int) bool { return words[a].X < words[b].X })
	for _, wd := range words {
		cx := float64(rc.Min.X-img.Rect.Min.X) + (float64(wd.X-pad)+float64(wd.W)/2)/scale
		bi, bd := -1, half
		for i, c := range cells {
			if d := math.Abs(cx - c.x); d < bd {
				bi, bd = i, d
			}
		}
		if bi >= 0 {
			texts[bi] += strings.ReplaceAll(wd.T, " ", "")
		}
	}
	for i := range cells {
		if cells[i].avail {
			continue
		}
		if m := relicTimeRe.FindStringSubmatch(texts[i]); m != nil {
			mm, _ := strconv.Atoi(m[1])
			ss, _ := strconv.Atoi(m[2])
			if ss < 60 && mm*60+ss <= 160 {
				cells[i].secs = mm*60 + ss
			}
		}
	}
	return nil
}

// prepWhite 白字(三个通道都亮; 绿十字不算)变黑, 其余白
func prepWhite(src *image.RGBA) *image.RGBA {
	out := image.NewRGBA(src.Bounds())
	for i := 0; i < len(src.Pix); i += 4 {
		v := uint8(255)
		if min(src.Pix[i], src.Pix[i+1], src.Pix[i+2]) > 140 {
			v = 0
		}
		out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = v, v, v, 255
	}
	return out
}

// padImage 四周留 p 像素白边
func padImage(src *image.RGBA, p int) *image.RGBA {
	b := src.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx()+2*p, b.Dy()+2*p))
	for i := range out.Pix {
		out.Pix[i] = 255
	}
	for y := 0; y < b.Dy(); y++ {
		so := src.PixOffset(b.Min.X, b.Min.Y+y)
		copy(out.Pix[out.PixOffset(p, p+y):], src.Pix[so:so+b.Dx()*4])
	}
	return out
}

// tabRelicCellsClear 判断 4 格顶部血包计时是否全部清晰可读(每格均为「在」或读出合法倒计时秒数)。
func tabRelicCellsClear(cells []relicCell) bool {
	if len(cells) != 4 {
		return false
	}
	for _, c := range cells {
		if !c.avail && (c.secs < 0 || c.secs > 160) {
			return false
		}
	}
	return true
}

// tabRelicGuessMinimapLeft 仅当屏幕左下标准血包位比右下有明显绿色血包信号时才判定左手小地图, 否则默认右下。
func tabRelicGuessMinimapLeft(img *image.RGBA, cells []relicCell) bool {
	if img == nil || len(cells) != 4 {
		return false
	}
	W, H := img.Rect.Dx(), img.Rect.Dy()
	get := func(x, y int) int {
		if x < 0 || y < 0 || x >= W || y >= H {
			return 0
		}
		return greenAt(img, img.Rect.Min.X+x, img.Rect.Min.Y+y)
	}
	sideScore := func(onLeft bool) float64 {
		spots := relicFallbackSpots(W, H, onLeft)
		sum, n := 0.0, 0
		for i, sp := range spots {
			if cells[i].avail {
				sum += relicFeature(get, sp.X, sp.Y, sp.R)
				n++
			}
		}
		if n == 0 {
			return 0
		}
		return sum / float64(n)
	}
	leftS, rightS := sideScore(true), sideScore(false)
	return leftS >= 15 && leftS > rightS+12
}

// tabRelicObserve 计分板开着时(tabObserve 认出后)读顶部血包计时, 后台做(OCR 要几十毫秒), 最多 1.2 秒一次
// (按一次 Tab 两三秒能读到两次, 改已有计时要两次读数一致)
func tabRelicObserve(img *image.RGBA, game int64) {
	if lcuAutoGet().NoRelic || time.Now().UnixMilli()-tabRelicLast.Load() < 1200 {
		return
	}
	t := relicGameTime()
	if t < 0 {
		return
	}
	cells := tabRelicPanel(img)
	if cells == nil {
		return
	}
	if !tabRelicBusy.CompareAndSwap(false, true) {
		return
	}
	tabRelicLast.Store(time.Now().UnixMilli())
	go func() {
		defer tabRelicBusy.Store(false)
		if err := tabRelicTimes(img, cells); err != nil {
			return
		}
		relicFromTab(game, img, cells, t)
	}()
}
