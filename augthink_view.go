// augthink_view.go — 推理结果的显示: 推荐卡横幅的结论 + 卡片右侧的「三张对比」面板
package main

import (
	"fmt"
	"math"
	"strings"
)

// markText 一格判定 → 显示字符和颜色
func markText(m int) (string, rgba4) {
	switch {
	case m == 9:
		return "?", cGrey15
	case m >= 2:
		return "✓✓", cBlue2
	case m == 1:
		return "✓", cBlue2
	case m == 0:
		return "·", cGrey15
	case m == -1:
		return "✗", cAmber
	}
	return "✗✗", cRed
}

var cAmber = hexc(0xE8B060, 1)

// thinkBanner 推荐卡横幅(数据为主): 结论行 = 为什么推荐它(本英雄胜率最高 / 胜率差不多但本局情况更合适),
// 接着是机制上支持它的一条理由(有就放)、统计部分(和第二名比、装备前提、三件套), 最后是机制分歧提示
func thinkBanner(tv *thinkView, best int, stats []augLine) []augLine {
	r := tv.res
	if best < 0 || best >= len(r.Excluded) {
		return stats
	}
	var L []augLine
	switch {
	case r.Switch != "" && r.SwitchOf >= 0 && r.SwitchBy == "situ":
		L = append(L, augLine{"胜率差不多, " + r.Switch, 0, 0})
	case r.Switch != "" && r.SwitchOf >= 0 && r.SwitchBy == "trap":
		L = append(L, augLine{"避开: " + r.Switch, 0, 0})
	case r.Switch != "" && r.SwitchOf >= 0:
		L = append(L, augLine{r.Switch, 0, 0})
	case r.AllBad:
		L = append(L, augLine{"三张都不太吃得到收益, 选胜率最高的", 0, 0})
	case allExcludedButBest(r, best):
		L = append(L, augLine{"另两张你吃不到收益", 0, 0})
	case len(stats) > 0:
		L = append(L, stats[0])
	}
	if r.Switch == "" {
		// 推荐卡打了 ✓、而别的卡在这一步没打 ✓ 的那条理由(区分度最高的)
		bestStep, bestOthers := -1, 0
		for k, st := range r.Steps {
			if best >= len(st.Marks) || st.Marks[best] < 1 || st.Marks[best] == 9 || st.Whys[best] == "" {
				continue
			}
			others := 0
			for i, m := range st.Marks {
				if i != best && (m <= 0 || m == 9) {
					others++
				}
			}
			if others > bestOthers {
				bestStep, bestOthers = k, others
			}
		}
		if bestStep >= 0 {
			L = append(L, augLine{r.Steps[bestStep].Whys[best], 1, 2})
		}
	}
	if len(stats) > 1 {
		L = append(L, stats[1:]...)
	}
	if r.Conflict != "" {
		L = append(L, augLine{r.Conflict, 3, 3})
	}
	return L
}

func allExcludedButBest(r thinkResult, best int) bool {
	n := 0
	for i, ex := range r.Excluded {
		if i != best && ex {
			n++
		}
	}
	return n > 0 && n == len(r.Excluded)-1
}

// stepShown 面板只列三张有差别的步骤(都一样的不列, 省得满屏「·」); 三张都被扣分的也列(说明为什么都不好)
func stepShown(st thinkStep) bool {
	norm := func(m int) int {
		if m == 9 {
			return 0
		}
		return m
	}
	if len(st.Marks) == 0 {
		return false
	}
	first := norm(st.Marks[0])
	for _, m := range st.Marks[1:] {
		if norm(m) != first {
			return true
		}
	}
	return first < 0
}

type cardWhy struct {
	mark int
	text string
}

// cardReasons 一张卡在「三张有差别的步骤」里的理由: 推荐卡先说加分的, 其它卡先说扣分的; 最多两条
func cardReasons(r thinkResult, i int, best bool) []cardWhy {
	var pos, neg []cardWhy
	for _, st := range r.Steps {
		if !stepShown(st) || i >= len(st.Marks) {
			continue
		}
		m, w := st.Marks[i], st.Whys[i]
		if m == 0 || m == 9 || w == "" {
			continue
		}
		if m > 0 {
			pos = append(pos, cardWhy{m, w})
		} else {
			neg = append(neg, cardWhy{m, w})
		}
	}
	out := append(neg, pos...)
	if best {
		out = append(pos, neg...)
	}
	if len(out) > 2 {
		out = out[:2]
	}
	return out
}

// renderThinkPanel 卡片右边的「三张对比」: 每张卡一块(推荐卡在最上面), 名字靠左、胜率靠右,
// 下面缩进写它和另两张不一样的地方(✓ 加分 / ✗ 扣分); 标题和注脚居中。左右边线都对齐, 不挤窄列
func renderThinkPanel(tv *thinkView, H float64) *canvas {
	r := tv.res
	w := tv.w
	fs := int(math.Max(13, 0.0140*H))  // 卡名、胜率
	sfs := int(math.Max(12, 0.0116*H)) // 理由
	tfs := int(math.Max(10, 0.0094*H)) // 注脚
	pad := fs
	starW := fs + fs/3
	gold := func(a float32) rgba4 { return rgba4{0.78, 0.67, 0.43, a} }
	ct := newCanvas(w, int(0.8*H)) // 先画内容, 量出高度后再配背景
	y := pad * 3 / 4
	title := "三张对比"
	if len(tv.names) == 2 {
		title = "两张对比"
	}
	tw, _ := textSize(title, fs+1, true)
	ct.text((w-tw)/2, y, title, fs+1, true, cGold2)
	y += fs + 1 + fs/2
	divider := func() { // 细线 + 中间小菱形(和推荐卡横幅同一个样式)
		mid := float64(w) / 2
		ct.fillRect(float64(pad), float64(y), mid-6, float64(y)+1, gold(0.35))
		ct.fillRect(mid+6, float64(y), float64(w-pad), float64(y)+1, gold(0.35))
		ct.diamond(mid, float64(y)+0.5, 3.5, gold(0.7))
		y += fs * 3 / 4
	}
	order := []int{}
	if r.Best >= 0 && r.Best < len(tv.names) {
		order = append(order, r.Best)
	}
	for i := range tv.names {
		if i != r.Best {
			order = append(order, i)
		}
	}
	for k, i := range order {
		if k == 0 {
			divider()
		} else {
			ct.fillRect(float64(pad), float64(y), float64(w-pad), float64(y)+1, gold(0.16))
			y += fs * 2 / 3
		}
		isBest := i == r.Best
		nameCol, pctCol := cGold1, cGrey1
		if i < len(tv.also) && tv.also[i] { // 和推荐卡差不多(卡上有细青边)
			nameCol, pctCol = cBlue1, cBlue1
		}
		if isBest {
			nameCol, pctCol = cBlue2, cBlue2
			ct.text(pad, y, "★", fs, true, cBlue2)
		}
		pct := "—"
		if i < len(tv.ests) && tv.ests[i] > 0 {
			pct = fmt.Sprintf("%.1f%%", tv.ests[i]*100)
		}
		pw, _ := textSize(pct, fs, true)
		ct.text(w-pad-pw, y, pct, fs, true, pctCol)
		nameW := w - pad*2 - starW - pw - fs/2
		for j, l := range wrapText(tv.names[i], fs, nameW) {
			if j >= 2 {
				break
			}
			if j > 0 {
				y += fs + 3
			}
			ct.text(pad+starW, y, l, fs, true, nameCol)
		}
		y += fs + fs/3
		whys := cardReasons(r, i, isBest)
		if len(whys) == 0 {
			whys = []cardWhy{{0, "没有特别的加分或扣分"}}
		}
		for _, cw := range whys {
			g, gc := markText(cw.mark)
			gw, _ := textSize(g, sfs, true)
			ct.text(pad+starW, y, g, sfs, true, gc)
			tc := rgba4{0.80, 0.88, 0.88, 1}
			if cw.mark == 0 {
				tc = cGrey1
			}
			x := pad + starW + gw + sfs/3
			for _, l := range wrapText(cw.text, sfs, w-pad-x) {
				ct.text(x, y, l, sfs, false, tc)
				y += sfs + 4
			}
		}
		y += fs / 3
	}
	// 注脚(居中): 乐队提醒(琥珀色) + 胜率口径 + 没参与判断的信息
	y += fs / 4
	divider()
	if bn := bandThinkNote(tv.band); bn != "" {
		for _, l := range wrapText(bn, tfs, w-pad*2) {
			lw, _ := textSize(l, tfs, false)
			ct.text((w-lw)/2, y, l, tfs, false, cAmber)
			y += tfs + 4
		}
		y += tfs / 2
	}
	notes := []string{"胜率 = aramgg + 台服合并估计; 差不到 1 个点时看本局情况"}
	if db := curDB(); db != nil && db.AugTWPatch == "" {
		notes[0] = "胜率 = aramgg 玩家上传数据; 差不到 1 个点时看本局情况"
	}
	for _, st := range r.Steps {
		if st.Label == "社区组合" && stepShown(st) {
			notes = append(notes, "组合: arammayhem.com 社区整理(CC BY 4.0)")
			break
		}
	}
	for _, st := range r.Steps {
		if strings.Contains(st.Why, "未知") {
			notes = append(notes, strings.SplitN(st.Why, "(", 2)[0])
		}
	}
	for _, n := range notes {
		for _, l := range wrapText(n, tfs, w-pad*2) {
			lw, _ := textSize(l, tfs, false)
			ct.text((w-lw)/2, y, l, tfs, false, cGrey15)
			y += tfs + 4
		}
	}
	y += pad * 2 / 3
	h := min(y, ct.h)
	cv := newCanvas(w, h)
	cv.fillRound(0, 0, float64(w), float64(h), 10, rgba4{0.015, 0.045, 0.07, 0.92})
	cv.strokeRound(0.75, 0.75, float64(w)-0.75, float64(h)-0.75, 10, 1.5, gold(0.55))
	cv.blit(ct.cropH(h), 0, 0)
	return cv
}

// blit 把另一块画布(预乘 alpha)叠到 (x,y)
func (c *canvas) blit(src *canvas, x, y int) {
	for j := 0; j < src.h; j++ {
		for i := 0; i < src.w; i++ {
			k := (j*src.w + i) * 4
			a := src.px[k+3]
			px, py := x+i, y+j
			if a <= 0 || px < 0 || py < 0 || px >= c.w || py >= c.h {
				continue
			}
			o := (py*c.w + px) * 4
			for q := 0; q < 3; q++ {
				c.px[o+q] = src.px[k+q] + c.px[o+q]*(1-a)
			}
			c.px[o+3] = a + c.px[o+3]*(1-a)
		}
	}
}
