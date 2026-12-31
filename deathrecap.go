// deathrecap.go — 阵亡时动态检测左上角死亡回顾面板底边(纯像素逻辑, 零 net/http、syscall、unsafe)
//
// 阵亡时左侧出装默认从 0.47H 起步以避开最坏情况(6 个伤害来源的死亡回顾 + 商店按钮到 ~0.45H)。
// 本模块复用 augrec.go 已有截图(零额外抓屏), 在阵亡状态下扫描左上角暗色面板与彩色伤害条/边框的底边,
// 结合安全区间 [0.26H, 0.47H] 与非对称滞回防抖(向下避让立即生效、向上收回空间需连续两帧一致),
// 认不出或画面不明确时稳妥回退 0.47H, 绝不盖住死亡回顾。
package main

import (
	"image"
	"math"
	"sync"
	"time"
)

const (
	deathRecapMinTopY = 0.26
	deathRecapMaxTopY = 0.47
	deathRecapPad     = 0.020
	deathRecapMaxAge  = 8 * time.Second
)

var deathRecap struct {
	sync.Mutex
	game    int64
	topY    float64
	at      time.Time
	pendY   float64
	pendN   int
	samples int
	hits    int
}

// detectDeathRecapBottom 从阵亡截图量出左上角死亡回顾面板底边对应的左侧出装起始 y(相对画面高 H)。
// 返回 (topY, true) 仅当检测到明确且有底边终止的面板; 否则返回 (deathRecapMaxTopY, false)。
func detectDeathRecapBottom(img *image.RGBA) (float64, bool) {
	if img == nil {
		return deathRecapMaxTopY, false
	}
	b := img.Bounds()
	W, H := b.Dx(), b.Dy()
	if W < 640 || H < 360 {
		return deathRecapMaxTopY, false
	}
	fh := float64(H)
	x0 := b.Min.X + max(2, int(0.012*fh))
	x1 := b.Min.X + min(W-1, int(0.22*fh))
	yStart := b.Min.Y + int(0.08*fh)
	yEnd := b.Min.Y + int(0.465*fh)
	if x1-x0 < 24 || yEnd-yStart < 40 {
		return deathRecapMaxTopY, false
	}

	stepX := max(1, (x1-x0)/80)
	rows := yEnd - yStart
	isPanel := make([]bool, rows)
	hasUIContrast := 0
	anchorRows, anchorHit := 0, 0
	anchorEnd := int(0.22*fh) - int(0.08*fh)

	for ry := 0; ry < rows; ry++ {
		y := yStart + ry
		dark, sat, bright, n := 0, 0, 0, 0
		lumSum := 0.0
		for x := x0; x < x1; x += stepX {
			o := img.PixOffset(x, y)
			r, g, bl := int(img.Pix[o]), int(img.Pix[o+1]), int(img.Pix[o+2])
			lv := 0.299*float64(r) + 0.587*float64(g) + 0.114*float64(bl)
			lumSum += lv
			if lv < 58 {
				dark++
			}
			if lv > 165 {
				bright++
			}
			mx := max(r, max(g, bl))
			mn := min(r, min(g, bl))
			if mx-mn >= 22 {
				sat++
			}
			n++
		}
		if n == 0 {
			continue
		}
		darkFrac := float64(dark) / float64(n)
		satFrac := float64(sat) / float64(n)
		brightFrac := float64(bright) / float64(n)
		meanLum := lumSum / float64(n)

		panel := darkFrac >= 0.50 || (satFrac >= 0.08 && meanLum < 120)
		isPanel[ry] = panel
		if panel && (satFrac >= 0.02 || brightFrac >= 0.01) {
			hasUIContrast++
		}
		if ry < anchorEnd {
			anchorRows++
			if panel {
				anchorHit++
			}
		}
	}

	// 顶部锚区(0.08H~0.22H)必须确实有暗底面板且含文字/彩色 UI 对比(纯黑屏/无面板直接放弃)
	if anchorRows == 0 || float64(anchorHit)/float64(anchorRows) < 0.60 || hasUIContrast < max(4, int(0.008*fh)) {
		return deathRecapMaxTopY, false
	}

	// 从 0.18H 向下追踪连续面板(允许行间距/按钮间隙 <= 0.016H)
	maxGap := max(3, int(0.016*fh))
	scanFrom := max(0, int(0.18*fh)-int(0.08*fh))
	lastPanel := scanFrom
	gap := 0
	for ry := scanFrom; ry < rows; ry++ {
		if isPanel[ry] {
			lastPanel = ry
			gap = 0
		} else {
			gap++
			if gap > maxGap {
				break
			}
		}
	}

	// 若底边在 0.45H 以上结束, 要求下方紧邻至少 0.035H 清晰非面板区域才允许把出装往上移(宁保守不遮挡)
	clearNeed := max(6, int(0.035*fh))
	botY := float64(yStart-b.Min.Y+lastPanel) / fh
	if botY < deathRecapMaxTopY-deathRecapPad {
		clearEnd := min(rows, lastPanel+1+clearNeed)
		clearN := 0
		for ry := lastPanel + 1; ry < clearEnd; ry++ {
			if !isPanel[ry] {
				clearN++
			}
		}
		if clearEnd-(lastPanel+1) < clearNeed || float64(clearN)/float64(clearNeed) < 0.85 {
			return deathRecapMaxTopY, true
		}
	}

	topY := math.Max(deathRecapMinTopY, math.Min(deathRecapMaxTopY, botY+deathRecapPad))
	return topY, true
}

// deathRecapObserve 在自动扫描拿到游戏截图时调用(零额外截图), 仅阵亡时检测。
func deathRecapObserve(img *image.RGBA) {
	fresh, dead, game := session.DeadStatus()
	deathRecapUpdate(game, fresh && dead, img, time.Now())
}

func deathRecapUpdate(game int64, dead bool, img *image.RGBA, now time.Time) {
	if game == 0 {
		return
	}
	if !dead || img == nil {
		deathRecap.Lock()
		if deathRecap.game != game {
			deathRecap.game, deathRecap.samples, deathRecap.hits = game, 0, 0
		}
		deathRecap.topY, deathRecap.pendN, deathRecap.at = deathRecapMaxTopY, 0, time.Time{}
		deathRecap.Unlock()
		return
	}

	cand, ok := detectDeathRecapBottom(img)
	deathRecap.Lock()
	defer deathRecap.Unlock()
	if deathRecap.game != game {
		deathRecap.game, deathRecap.topY, deathRecap.pendN, deathRecap.at = game, deathRecapMaxTopY, 0, time.Time{}
		deathRecap.samples, deathRecap.hits = 0, 0
	}
	deathRecap.samples++
	if !ok {
		deathRecap.pendN = 0
		if deathRecap.at.IsZero() || now.Sub(deathRecap.at) > deathRecapMaxAge {
			deathRecap.topY = deathRecapMaxTopY
		}
		return
	}
	deathRecap.hits++
	cur := deathRecap.topY
	if cur < deathRecapMinTopY || cur > deathRecapMaxTopY || deathRecap.at.IsZero() {
		cur = deathRecapMaxTopY
	}
	switch {
	case cand > cur+0.015:
		// 面板变高: 立即下移避让, 绝不遮挡死亡回顾
		deathRecap.topY, deathRecap.at, deathRecap.pendN = cand, now, 0
	case cand < cur-0.015:
		// 面板变矮: 连续两帧读数一致(差 <= 0.02H)再上移, 防抖动
		if deathRecap.pendN > 0 && math.Abs(cand-deathRecap.pendY) <= 0.02 {
			deathRecap.pendN++
		} else {
			deathRecap.pendY, deathRecap.pendN = cand, 1
		}
		if deathRecap.pendN >= 2 {
			deathRecap.topY, deathRecap.at, deathRecap.pendN = cand, now, 0
		} else {
			deathRecap.at = now
		}
	default:
		deathRecap.pendN = 0
		deathRecap.at = now
	}
}

// deathRecapTopY 返回当前对局阵亡态左侧出装起始高度(相对画面高 H); 不可用或换局时安全回退 0.47。
func deathRecapTopY(game int64) float64 {
	deathRecap.Lock()
	defer deathRecap.Unlock()
	if game == 0 || deathRecap.game != game || deathRecap.at.IsZero() || time.Since(deathRecap.at) > deathRecapMaxAge {
		return deathRecapMaxTopY
	}
	if deathRecap.topY < deathRecapMinTopY || deathRecap.topY > deathRecapMaxTopY {
		return deathRecapMaxTopY
	}
	return deathRecap.topY
}

// deathRecapHealth 返回本局动态死亡回顾检测统计(供 review_stats.go 诊断)。
func deathRecapHealth() (samples, hits int) {
	deathRecap.Lock()
	defer deathRecap.Unlock()
	return deathRecap.samples, deathRecap.hits
}
