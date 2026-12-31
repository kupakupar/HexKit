// gui_panel_review.go — 原生面板「复盘诊断」页(消费 review_stats.go 产出个人战绩/海克斯决策复盘与本机观测健康诊断)
package main

import (
	"fmt"
	"math"
	"sync"
	"time"
)

var panelReviewCache struct {
	sync.Mutex
	sum reviewSummary
	at  time.Time
	gen int
}

func reviewSummaryCached() reviewSummary {
	panelReviewCache.Lock()
	if !panelReviewCache.at.IsZero() && time.Since(panelReviewCache.at) < 2*time.Second {
		s := panelReviewCache.sum
		panelReviewCache.Unlock()
		return s
	}
	panelReviewCache.Unlock()
	s := currentReviewSummary()
	panelReviewCache.Lock()
	panelReviewCache.sum, panelReviewCache.at = s, time.Now()
	panelReviewCache.Unlock()
	return s
}

func reviewInvalidateCache() {
	panelReviewCache.Lock()
	panelReviewCache.at = time.Time{}
	panelReviewCache.gen++
	panelReviewCache.Unlock()
}

func reviewCacheGen() int {
	panelReviewCache.Lock()
	defer panelReviewCache.Unlock()
	return panelReviewCache.gen
}

func recByCN(k string, hideWR bool) string {
	switch k {
	case "data":
		if hideWR {
			return "数据档位"
		}
		return "数据胜率"
	case "combo":
		return "社区组合"
	case "situ":
		return "局势改推"
	case "needs":
		return "避开吃不到"
	case "trap":
		return "避开陷阱"
	case "think":
		return "机制推理"
	}
	return k
}

// drawReviewViewport 绘制「复盘诊断」页(使用当前缓存快照)。
func drawReviewViewport(W, pad, viewH, scrollY, bodyTop int, sc float64, hideWR bool) (*canvas, []panelHit, int) {
	return drawReviewWithSummary(reviewSummaryCached(), W, pad, viewH, scrollY, bodyTop, sc, hideWR)
}

type reviewKPIView struct {
	title, val, sub string
	valCol          rgba4
}

type reviewTextModel struct {
	kpis       [3]reviewKPIView
	styleLine  string
	emptyLine1 string
	emptyLine2 string
	followLine string
	followLbl  string
	followVal  string
	overLbl    string
	overVal    string
	extraLine  string
	recKindRow []string
	champStats []string
	augStats   []string
	tabDiag    string
}

func (m reviewTextModel) allTexts() []string {
	var out []string
	for _, k := range m.kpis {
		out = append(out, k.title, k.val, k.sub)
	}
	for _, s := range []string{m.styleLine, m.emptyLine1, m.emptyLine2, m.followLine, m.followLbl, m.followVal, m.overLbl, m.overVal, m.extraLine, m.tabDiag} {
		if s != "" {
			out = append(out, s)
		}
	}
	out = append(out, m.recKindRow...)
	out = append(out, m.champStats...)
	out = append(out, m.augStats...)
	return out
}

// buildReviewTextModel 构建复盘页全部展示文本(严格遵守 hideWR: 开启时全页零 %、零「胜率」残留)。
func buildReviewTextModel(sum reviewSummary, hideWR bool) reviewTextModel {
	var m reviewTextModel
	losses := max(0, sum.TotalGames-sum.Wins)
	styleSub := fmt.Sprintf("近 %d 场画像", sum.StyleGames)
	if sum.StyleGames < 6 {
		styleSub = "样本不足 6 场"
	}
	if hideWR {
		recTxt, recCol := "—", cGrey1
		if sum.TotalGames > 0 {
			recTxt = fmt.Sprintf("%d胜 %d负", sum.Wins, losses)
			recCol = cBlue2
			if sum.Wins*2 < sum.TotalGames {
				recCol = cAmber
			}
		}
		m.kpis = [3]reviewKPIView{
			{"记录对局", itoa(sum.TotalGames) + " 场", "本机结算统计", cGold1},
			{"胜负记录", recTxt, "仅显场次", recCol},
			{"自动风格", sum.StyleLabel, styleSub, cGold2},
		}
	} else {
		wrTxt, wrCol := "—", cGrey1
		if sum.TotalGames > 0 {
			wrTxt = fmt.Sprintf("%.1f%%", sum.WinRate*100)
			wrCol = cBlue2
			if sum.WinRate < 0.5 {
				wrCol = cAmber
			}
		}
		m.kpis = [3]reviewKPIView{
			{"记录对局", itoa(sum.TotalGames) + " 场", fmt.Sprintf("%d胜 %d负", sum.Wins, losses), cGold1},
			{"海克斯胜率", wrTxt, "本机结算统计", wrCol},
			{"自动风格", sum.StyleLabel, styleSub, cGold2},
		}
	}
	if sum.StyleWhy != "" {
		m.styleLine = "风格依据: " + sum.StyleWhy
	}
	if sum.TotalOffers == 0 {
		m.emptyLine1 = "完成海克斯大乱斗对局后自动在本机统计，"
		if hideWR {
			m.emptyLine2 = "可对比「听从推荐」与「改选他卡」的实战战绩。"
		} else {
			m.emptyLine2 = "可对比「听从推荐」与「改选他卡」的实战胜率。"
		}
	} else {
		if hideWR {
			followTxt := "—"
			if sum.ResolvedOffers > 0 {
				followTxt = fmt.Sprintf("%d/%d 屏", sum.FollowedOffers, sum.ResolvedOffers)
			}
			m.followLine = "推荐采纳: " + followTxt
			m.followLbl, m.followVal = "听从推荐战绩: ", "样本不足"
			if sum.FollowTotal > 0 {
				m.followVal = fmt.Sprintf("%d胜 %d负 (%d屏)", sum.FollowWins, max(0, sum.FollowTotal-sum.FollowWins), sum.FollowTotal)
			}
			m.overLbl, m.overVal = "改选他卡战绩: ", "样本不足"
			if sum.OverrideTotal > 0 {
				m.overVal = fmt.Sprintf("%d胜 %d负 (%d屏)", sum.OverrideWins, max(0, sum.OverrideTotal-sum.OverrideWins), sum.OverrideTotal)
			}
		} else {
			followTxt := "—"
			if sum.ResolvedOffers > 0 {
				followTxt = fmt.Sprintf("%.0f%% (%d/%d)", sum.FollowRate*100, sum.FollowedOffers, sum.ResolvedOffers)
			}
			m.followLine = "推荐采纳率: " + followTxt
			m.followLbl, m.followVal = "听从推荐胜率: ", "样本不足"
			if sum.FollowTotal > 0 {
				m.followVal = fmt.Sprintf("%.1f%% (%d/%d)", sum.FollowWinRate*100, sum.FollowWins, sum.FollowTotal)
			}
			m.overLbl, m.overVal = "改选他卡胜率: ", "样本不足"
			if sum.OverrideTotal > 0 {
				m.overVal = fmt.Sprintf("%.1f%% (%d/%d)", sum.OverrideWinRate*100, sum.OverrideWins, sum.OverrideTotal)
			}
		}
		m.extraLine = fmt.Sprintf("社区组合触发 %d 次 · 记录刷新 %d 次(采纳建议 %d 次)", sum.ComboHits, sum.RerollCount, sum.RerollFollowed)
		for i, rk := range sum.ByRecKind {
			if i >= 4 {
				break
			}
			rowTxt := fmt.Sprintf("· %s: %d 屏 / 采纳 %d 次", recByCN(rk.RecBy, hideWR), rk.Offers, rk.Follows)
			if rk.FollowGames > 0 {
				if hideWR {
					rowTxt += fmt.Sprintf(" · %d胜 %d负", rk.FollowWins, max(0, rk.FollowGames-rk.FollowWins))
				} else {
					rowTxt += fmt.Sprintf(" · 胜率 %.0f%%", rk.FollowWinRate*100)
				}
			}
			m.recKindRow = append(m.recKindRow, rowTxt)
		}
	}
	for i, ch := range sum.TopChamps {
		if i >= 5 {
			break
		}
		if hideWR {
			m.champStats = append(m.champStats, fmt.Sprintf("%d 场 · %d胜 %d负", ch.Games, ch.Wins, max(0, ch.Games-ch.Wins)))
		} else {
			m.champStats = append(m.champStats, fmt.Sprintf("%d 场 · %.0f%% 胜率", ch.Games, ch.WinRate*100))
		}
	}
	for i, ag := range sum.TopAugs {
		if i >= 5 {
			break
		}
		st := fmt.Sprintf("选 %d 次", ag.Picks)
		if !hideWR && ag.Picks > 0 {
			st += fmt.Sprintf(" · 胜率 %.0f%%", ag.WinRate*100)
		}
		m.augStats = append(m.augStats, st)
	}
	m.tabDiag = fmt.Sprintf("本局读 %d 次 / 已选 %d 张", sum.Health.TabReads, sum.Health.TabSelfPicks)
	if sum.SelfTabFound > 0 {
		if hideWR {
			m.tabDiag = fmt.Sprintf("自准 %d/%d", sum.SelfTabRight, sum.SelfTabFound)
			if sum.OtherTabFound > 0 {
				m.tabDiag += fmt.Sprintf(" · 他 %d/%d", sum.OtherTabRight, sum.OtherTabFound)
			}
		} else {
			m.tabDiag = fmt.Sprintf("自准 %.0f%%(%d/%d)", sum.SelfTabPrec*100, sum.SelfTabRight, sum.SelfTabFound)
			if sum.OtherTabFound > 0 {
				m.tabDiag += fmt.Sprintf(" · 他 %.0f%%", sum.OtherTabPrec*100)
			}
		}
	}
	return m
}

// drawReviewWithSummary 纯绘制入口(接收显式 reviewSummary, 便于 panel_ui_test.go 与 panelperf_test.go 离线回归)。
func drawReviewWithSummary(sum reviewSummary, W, pad, viewH, scrollY, bodyTop int, sc float64, hideWR bool) (*canvas, []panelHit, int) {
	px := func(v float64) int { return int(math.Round(v * sc)) }
	full := newCanvas(W, px(1400))
	p := &panelPainter{cv: full, W: W, pad: pad, sc: sc, yOff: bodyTop - scrollY}
	m := buildReviewTextModel(sum, hideWR)
	y := px(6)

	// 顶部操作栏: 隐私说明 + 手动刷新
	full.text(pad, y+px(4), "仅读取本机记录，绝不上传", px(10.5), false, cGrey15)
	rw, rh := p.chip(W-pad-px(54), y, "刷新统计", false, func() {
		reviewInvalidateCache()
		panelInvalidate()
	}, "立刻重读本机 decisions.jsonl 与运行健康指标")
	_ = rw
	y += rh + px(8)

	// 1. 个人海克斯战绩概览
	y = p.section(y, "本机战绩概览", "")
	cardGap := px(6)
	cardW := (W - pad*2 - cardGap*2) / 3
	cardH := px(50)
	for idx, kpi := range m.kpis {
		cx := pad + idx*(cardW+cardGap)
		full.fillRound(float64(cx), float64(y), float64(cx+cardW), float64(y+cardH), 4, hexc(0x0D1B2A, 0.92))
		full.strokeRound(float64(cx)+0.5, float64(y)+0.5, float64(cx+cardW)-0.5, float64(y+cardH)-0.5, 4, 1, cGold5)
		full.text(cx+px(8), y+px(5), kpi.title, px(9.5), false, cGrey1)
		full.text(cx+px(8), y+px(19), kpi.val, px(14), true, kpi.valCol)
		if kpi.sub != "" {
			full.text(cx+px(8), y+px(36), kpi.sub, px(9), false, cGrey15)
		}
	}
	y += cardH + px(8)

	if m.styleLine != "" {
		for _, line := range wrapLines(m.styleLine, px(10.5), W-pad*2, false) {
			full.text(pad, y, line, px(10.5), false, cGrey1)
			y += px(16)
		}
		y += px(4)
	}

	// 2. 海克斯三选一决策复盘
	y = p.section(y, "三选一决策复盘", fmt.Sprintf("共 %d 屏 · 对账 %d 屏", sum.TotalOffers, sum.ResolvedOffers))
	if sum.TotalOffers == 0 {
		full.text(pad, y, m.emptyLine1, px(11), false, cGrey1)
		y += px(17)
		full.text(pad, y, m.emptyLine2, px(11), false, cGrey1)
		y += px(22)
	} else {
		full.text(pad, y, m.followLine, px(11.5), true, cGold1)
		y += px(18)

		full.text(pad, y, m.followLbl, px(11), false, cGrey1)
		full.text(pad+px(84), y, m.followVal, px(11), true, cBlue2)
		y += px(17)
		full.text(pad, y, m.overLbl, px(11), false, cGrey1)
		full.text(pad+px(84), y, m.overVal, px(11), true, cAmber)
		y += px(17)

		for _, line := range wrapLines(m.extraLine, px(10.5), W-pad*2, false) {
			full.text(pad, y, line, px(10.5), false, cGrey1)
			y += px(16)
		}
		if len(m.recKindRow) > 0 {
			y += px(4)
			for _, rowTxt := range m.recKindRow {
				full.text(pad+px(4), y, rowTxt, px(10.5), false, cGrey1)
				y += px(16)
			}
		}
		y += px(6)
	}

	// 3. 常用英雄 & 高频海克斯
	if len(m.champStats) > 0 {
		y = p.section(y, "常用英雄", "按本机记录场次")
		is := px(26)
		for i, st := range m.champStats {
			ch := sum.TopChamps[i]
			if c := champByID(ch.ChampID); c != nil {
				full.imageRound(pad, y, getIcon(champSrc(c), is))
			}
			full.text(pad+is+px(8), y+px(4), ch.Name, px(11.5), true, cGold1)
			sw, _ := textSize(st, px(10.5), false)
			full.text(W-pad-sw, y+px(5), st, px(10.5), false, cBlue1)
			y += is + px(5)
		}
		y += px(4)
	}
	if len(m.augStats) > 0 {
		y = p.section(y, "高频已选海克斯", "含赛后战绩自动对账")
		is := px(24)
		for i, st := range m.augStats {
			ag := sum.TopAugs[i]
			full.image(pad, y, getIcon(augSrc(ag.AugID), is), 1, false)
			full.text(pad+is+px(8), y+px(3), trimRunes(ag.Name, 12), px(11), true, cGold1)
			sw, _ := textSize(st, px(10.5), false)
			full.text(W-pad-sw, y+px(4), st, px(10.5), false, cGrey1)
			y += is + px(5)
		}
		y += px(4)
	}

	// 4. 本机识别与观测健康诊断
	y = p.section(y, "本机识别与健康诊断", "局内实时观测")
	h := sum.Health
	diagLine := func(dotCol rgba4, label, val string) {
		full.diamond(float64(pad+px(4)), float64(y+px(7)), float64(px(3.5)), dotCol)
		full.text(pad+px(13), y, label, px(10.5), true, cGold1)
		vw, _ := textSize(val, px(10.5), false)
		vx := max(pad+px(96), W-pad-vw)
		full.text(vx, y, val, px(10.5), false, cGrey1)
		y += px(18)
	}
	ocrCol := cBlue2
	if !h.OCRReady {
		ocrCol = cRed
	}
	ocrVal := h.OCRNote
	if ocrVal == "" {
		ocrVal = "未启动"
	}
	diagLine(ocrCol, "Windows OCR", ocrVal)

	scanVal := fmt.Sprintf("%dms · 扫 %d 次 / 中 %d 屏", h.LastScanMs, h.TotalScans, h.OfferHits)
	diagLine(cBlue2, "三选一扫描", scanVal)

	blkCol, blkVal := cBlue2, "正常 (0 次)"
	if h.BlackFrames > 0 {
		blkCol = cAmber
		blkVal = fmt.Sprintf("黑屏 %d 次(请改无边框)", h.BlackFrames)
	}
	diagLine(blkCol, "画面截屏", blkVal)

	diagLine(cBlue2, "Tab 计分板", m.tabDiag)

	sideStr := "右下"
	if h.RelicOnLeft {
		sideStr = "左下"
	}
	relicVal := fmt.Sprintf("%d 点(%s小地图) · 校准 %d 次", h.RelicSpots, sideStr, h.RelicTabCalibs)
	diagLine(cBlue2, "血包计时", relicVal)

	drVal := fmt.Sprintf("命中 %d/%d", h.DeathRecapHits, h.DeathRecapTotal)
	if h.Headliner != "" {
		drVal += " · 乐队 " + h.Headliner
	}
	diagLine(cBlue2, "死亡回顾/乐队", drVal)

	if sum.BadLines > 0 {
		diagLine(cAmber, "记录文件容错", fmt.Sprintf("跳过 %d 行异常 JSONL", sum.BadLines))
	}

	y += px(10)
	return sliceBodyCanvas(full.cropH(y), p.hits, viewH, scrollY)
}
