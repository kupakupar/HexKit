// augthink_view.go — 推理结果的显示: 推荐卡横幅的结论 + 卡片右侧的「三张对比」面板 + 合规隐胜率文案适配
package main

import (
	"fmt"
	"math"
	"regexp"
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

var (
	cAmber           = hexc(0xE8B060, 1)
	reHideWRTrio     = regexp.MustCompile(`历史高胜率三件套\s*\d+(?:\.\d+)?%`)
	reHideWRPts      = regexp.MustCompile(`的胜率高\s*\d+(?:\.\d+)?\s*个点`)
	reHideWRStatPlus = regexp.MustCompile(`\+\d+(?:\.\d+)?%\s*`)
	reHideWRPct      = regexp.MustCompile(`\s*[+-]?\d+(?:\.\d+)?%`)
	reHideWRDeltaPP  = regexp.MustCompile(`\s*\([+-]?\d+(?:\.\d+)?pp\)`)
	reHideWRApPct    = regexp.MustCompile(`法伤占\s*\d+(?:\.\d+)?%`)
	reHideWRAdPct    = regexp.MustCompile(`物伤占\s*\d+(?:\.\d+)?%`)
)

// sanitizeHideWRText 合规隐胜率模式下清理推理文案里的胜率数字、百分比与指令性措辞, 确保零 % 胜率残留。
func sanitizeHideWRText(s string) string {
	if s == "" {
		return ""
	}
	s = reHideWRTrio.ReplaceAllString(s, "历史热门三件套")
	s = reHideWRPts.ReplaceAllString(s, "综合评级更高")
	s = reHideWRApPct.ReplaceAllString(s, "法伤为主")
	s = reHideWRAdPct.ReplaceAllString(s, "物伤为主")
	s = reHideWRStatPlus.ReplaceAllString(s, "额外")
	s = reHideWRPct.ReplaceAllString(s, "")
	s = reHideWRDeltaPP.ReplaceAllString(s, "")
	s = strings.ReplaceAll(s, "()", "")
	s = strings.ReplaceAll(s, "胜率差不多", "综合评级接近")
	s = strings.ReplaceAll(s, "胜率最高", "综合表现靠前")
	s = strings.ReplaceAll(s, "胜率更高", "综合评级更高")
	s = strings.ReplaceAll(s, "胜率", "评级")
	s = strings.ReplaceAll(s, "推荐", "值得考虑")
	return strings.TrimSpace(s)
}

func overlayPanelAlpha(mode int) float32 {
	switch mode {
	case 1:
		return 0.72
	case 2:
		return 0.96
	default:
		return 0.92
	}
}

// thinkBanner 推荐卡横幅(数据为主): 结论行 = 为什么推荐它(本英雄胜率最高 / 胜率差不多但本局情况更合适),
// 接着是机制上支持它的一条理由(有就放)、统计部分(和第二名比、装备前提、三件套), 最后是机制分歧提示
func thinkBanner(tv *thinkView, best int, stats []augLine) []augLine {
	r := tv.res
	if best < 0 || best >= len(r.Excluded) {
		return stats
	}
	hideWR := tv.hideWR
	clean := func(s string) string {
		if hideWR {
			return sanitizeHideWRText(s)
		}
		return s
	}
	var L []augLine
	switch {
	case r.Switch != "" && r.SwitchOf >= 0 && r.SwitchBy == "situ":
		if hideWR {
			L = append(L, augLine{"评级接近, " + clean(r.Switch), 0, 0})
		} else {
			L = append(L, augLine{"胜率差不多, " + r.Switch, 0, 0})
		}
	case r.Switch != "" && r.SwitchOf >= 0 && r.SwitchBy == "trap":
		L = append(L, augLine{"避开: " + clean(r.Switch), 0, 0})
	case r.Switch != "" && r.SwitchOf >= 0:
		L = append(L, augLine{clean(r.Switch), 0, 0})
	case r.AllBad:
		if hideWR {
			L = append(L, augLine{"三张都不太吃得到收益, 优先看评级最高的", 0, 0})
		} else {
			L = append(L, augLine{"三张都不太吃得到收益, 选胜率最高的", 0, 0})
		}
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
			L = append(L, augLine{clean(r.Steps[bestStep].Whys[best]), 1, 2})
		}
	}
	if len(stats) > 1 {
		L = append(L, stats[1:]...)
	}
	if r.Conflict != "" {
		L = append(L, augLine{clean(r.Conflict), 3, 3})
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

func thinkCardMetric(tv *thinkView, i int) string {
	if tv.hideWR {
		if i < len(tv.grades) && tv.grades[i] != "" {
			return tv.grades[i] + " 档"
		}
		return "—"
	}
	if i < len(tv.ests) && tv.ests[i] > 0 {
		return fmt.Sprintf("%.1f%%", tv.ests[i]*100)
	}
	return "—"
}

func thinkPanelNotes(tv *thinkView) []string {
	var notes []string
	if tv.hideWR {
		notes = append(notes, "档位 = 综合数据评级(仅显示档位); 差距较小时结合本局情况")
	} else {
		first := "胜率 = aramgg + 台服合并估计; 差不到 1 个点时看本局情况"
		if db := curDB(); db != nil && db.AugTWPatch == "" {
			first = "胜率 = aramgg 玩家上传数据; 差不到 1 个点时看本局情况"
		}
		notes = append(notes, first)
	}
	for _, st := range tv.res.Steps {
		if st.Label == "社区组合" && stepShown(st) {
			notes = append(notes, "组合: arammayhem.com 社区整理(CC BY 4.0)")
			break
		}
	}
	for _, st := range tv.res.Steps {
		if strings.Contains(st.Why, "未知") {
			notes = append(notes, strings.SplitN(st.Why, "(", 2)[0])
		}
	}
	return notes
}

func thinkBandFooterNote(tv *thinkView) string {
	bn := bandThinkNote(tv.band)
	if bn == "" {
		return ""
	}
	if tv.hideWR {
		if tv.band == "Heartsteel" {
			return "心之钢贴纸(认出的已计入评估): 伊泽瑞尔 攻强成长 · 瑟提 生命成长 · 永恩 攻速急速 · 奎桑提 +1级 · 厄斐琉斯 2个属性锻造器 · 凯隐 全能吸血"
		}
		return sanitizeHideWRText(bn)
	}
	return bn
}

// thinkPanelTexts 汇总右侧对比面板的全部可见文本(供单测严格校验 HideWinRate 零 % 残留与卡底徽章展示)。
func thinkPanelTexts(tv *thinkView) []string {
	if tv == nil {
		return nil
	}
	var out []string
	title := "三张对比"
	if len(tv.names) == 2 {
		title = "两张对比"
	}
	out = append(out, title)
	for i := range tv.names {
		out = append(out, tv.names[i], thinkCardMetric(tv, i))
		if i < len(tv.badges) && len(tv.badges[i]) > 0 {
			out = append(out, "信号: "+strings.Join(tv.badges[i], " · "))
		}
		whys := cardReasons(tv.res, i, i == tv.res.Best)
		if len(whys) == 0 {
			out = append(out, "没有特别的加分或扣分")
		} else {
			for _, cw := range whys {
				t := cw.text
				if tv.hideWR {
					t = sanitizeHideWRText(t)
				}
				out = append(out, t)
			}
		}
	}
	if bn := thinkBandFooterNote(tv); bn != "" {
		out = append(out, bn)
	}
	out = append(out, thinkPanelNotes(tv)...)
	return out
}

// renderThinkPanel 卡片右边的「三张对比」: 每张卡一块(推荐卡在最上面), 名字靠左、胜率/档位靠右,
// 下面缩进写它和另两张不一样的地方(✓ 加分 / ✗ 扣分)及卡底官方信号; 标题和注脚居中。左右边线都对齐, 不挤窄列
func renderThinkPanel(tv *thinkView, H float64) *canvas {
	r := tv.res
	w := tv.w
	us := overlayUserScale(tv.scaleMode)
	fs := int(math.Max(12, 0.0140*H*us))  // 卡名、胜率/档位
	sfs := int(math.Max(11, 0.0116*H*us)) // 理由
	tfs := int(math.Max(10, 0.0094*H*us)) // 注脚
	pad := fs
	starW := fs + fs/3
	gold := func(a float32) rgba4 { return rgba4{0.78, 0.67, 0.43, a} }
	ct := newCanvas(w, int(0.85*H)) // 先画内容, 量出高度后再配背景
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
		pct := thinkCardMetric(tv, i)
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
		if i < len(tv.badges) && len(tv.badges[i]) > 0 {
			bt := "信号: " + strings.Join(tv.badges[i], " · ")
			for _, l := range wrapText(bt, tfs, w-pad*2-starW) {
				ct.text(pad+starW, y, l, tfs, true, cAmber)
				y += tfs + 4
			}
		}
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
			txt := cw.text
			if tv.hideWR {
				txt = sanitizeHideWRText(txt)
			}
			x := pad + starW + gw + sfs/3
			for _, l := range wrapText(txt, sfs, w-pad-x) {
				ct.text(x, y, l, sfs, false, tc)
				y += sfs + 4
			}
		}
		y += fs / 3
	}
	// 注脚(居中): 乐队提醒(琥珀色) + 胜率/档位口径 + 没参与判断的信息
	y += fs / 4
	divider()
	if bn := thinkBandFooterNote(tv); bn != "" {
		for _, l := range wrapText(bn, tfs, w-pad*2) {
			lw, _ := textSize(l, tfs, false)
			ct.text((w-lw)/2, y, l, tfs, false, cAmber)
			y += tfs + 4
		}
		y += tfs / 2
	}
	for _, n := range thinkPanelNotes(tv) {
		for _, l := range wrapText(n, tfs, w-pad*2) {
			lw, _ := textSize(l, tfs, false)
			ct.text((w-lw)/2, y, l, tfs, false, cGrey15)
			y += tfs + 4
		}
	}
	y += pad * 2 / 3
	h := min(y, ct.h)
	cv := newCanvas(w, h)
	cv.fillRound(0, 0, float64(w), float64(h), 10, rgba4{0.015, 0.045, 0.07, overlayPanelAlpha(tv.alphaMode)})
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
