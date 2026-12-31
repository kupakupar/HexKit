// gui_panel_browse.go — 原生面板「图鉴速查」页(英雄强度/出装/海克斯反查 + 1~4 屏曲线, 纯自绘零第三方依赖)
package main

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"
)

type panelBrowseState struct {
	mode          int    // 0 英雄图鉴 / 1 海克斯图鉴
	tierFilter    int    // 0 全部 / 1 T1 / 2 T2 / 3 T3 / 4 T4+
	roleFilter    string // "" 全部 / fighter / mage / marksman / assassin / tank / support
	initialFilter string // "" 全部 / "AG" / "HN" / "OT" / "UZ"
	query         string // 键盘首字母/前缀过滤(a-z)
	rarityFilter  string // "" 全部 / prismatic / gold / silver
	selectedChamp int    // >0 表示英雄详情页
	detailMayhem  bool   // 英雄详情查看海克斯还是极地大乱斗(默认海克斯)
	selectedAug   string // 非空表示海克斯详情页
}

var (
	panelBrowseMu sync.Mutex
	panelBrowse   = panelBrowseState{detailMayhem: true}
)

func browseSnap() panelBrowseState {
	panelBrowseMu.Lock()
	defer panelBrowseMu.Unlock()
	return panelBrowse
}

func browseUpdate(fn func(*panelBrowseState)) {
	panelBrowseMu.Lock()
	fn(&panelBrowse)
	panelBrowseMu.Unlock()
	panelInvalidate()
}

func browseSig() string {
	b := browseSnap()
	return fmt.Sprintf("b:%d|%d|%s|%s|%s|%s|%d|%v|%s",
		b.mode, b.tierFilter, b.roleFilter, b.initialFilter,
		b.query, b.rarityFilter, b.selectedChamp, b.detailMayhem, b.selectedAug)
}

func browseInitialMatches(key, grp string) bool {
	if grp == "" || key == "" {
		return true
	}
	ch := strings.ToUpper(key[:1])[0]
	switch grp {
	case "AG":
		return ch >= 'A' && ch <= 'G'
	case "HN":
		return ch >= 'H' && ch <= 'N'
	case "OT":
		return ch >= 'O' && ch <= 'T'
	case "UZ":
		return ch >= 'U' && ch <= 'Z'
	}
	return true
}

// browseFilterChamps 按档位/定位/首字母段/键盘前缀筛选并按海克斯强度排序。
func browseFilterChamps(db *recoDB, tier int, role, initial, query string) []*dbChamp {
	if db == nil {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var out []*dbChamp
	for _, c := range db.Champions {
		if c == nil {
			continue
		}
		switch {
		case tier >= 1 && tier <= 3 && c.Tier != tier:
			continue
		case tier == 4 && c.Tier > 0 && c.Tier < 4:
			continue
		}
		if role != "" && c.Class != role {
			continue
		}
		if !browseInitialMatches(c.Key, initial) {
			continue
		}
		if q != "" {
			if !strings.Contains(strings.ToLower(c.Key), q) &&
				!strings.Contains(strings.ToLower(c.Title), q) &&
				!strings.Contains(strings.ToLower(c.Name), q) {
				continue
			}
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.CNWR != b.CNWR {
			return a.CNWR > b.CNWR
		}
		ta, tb := a.Tier, b.Tier
		if ta == 0 {
			ta = 9
		}
		if tb == 0 {
			tb = 9
		}
		if ta != tb {
			return ta < tb
		}
		return a.ID < b.ID
	})
	return out
}

type browseAugItem struct {
	id  string
	aug *dbAug
}

func browseRarityOrder(r string) int {
	switch r {
	case "prismatic":
		return 0
	case "gold":
		return 1
	case "silver":
		return 2
	}
	return 3
}

// browseFilterAugs 按稀有度/关键词筛选启用海克斯并按稀有度与全局档位排序。
func browseFilterAugs(db *recoDB, rarity, query string) []browseAugItem {
	if db == nil {
		return nil
	}
	q := strings.ToLower(strings.TrimSpace(query))
	var out []browseAugItem
	for id, a := range db.Augments {
		if a == nil || strings.HasPrefix(id, "7") {
			continue
		}
		if rarity != "" && a.Rarity != rarity {
			continue
		}
		if q != "" {
			if !strings.Contains(strings.ToLower(a.Name), q) && !strings.Contains(strings.ToLower(a.Desc), q) && !strings.Contains(id, q) {
				continue
			}
		}
		out = append(out, browseAugItem{id: id, aug: a})
	}
	sort.Slice(out, func(i, j int) bool {
		ai, aj := out[i].aug, out[j].aug
		ri, rj := browseRarityOrder(ai.Rarity), browseRarityOrder(aj.Rarity)
		if ri != rj {
			return ri < rj
		}
		ti, tj := ai.Tier, aj.Tier
		if ti == 0 {
			ti = 9
		}
		if tj == 0 {
			tj = 9
		}
		if ti != tj {
			return ti < tj
		}
		return out[i].id < out[j].id
	})
	return out
}

type augChampFit struct {
	champ *dbChamp
	est   float64
	delta float64
	tier  int
}

// browseTopChampsForAug 反查某张海克斯最适配的英雄(按相对英雄均值增益排, 无估计退回本英雄档位)。
func browseTopChampsForAug(db *recoDB, augID string, limit int) []augChampFit {
	if db == nil || augID == "" {
		return nil
	}
	var out []augChampFit
	for _, c := range db.Champions {
		if c == nil {
			continue
		}
		_, est, _ := augEstimate(c, db, augID)
		t := c.Aug[augID]
		if est <= 0 && t == 0 {
			continue
		}
		d := 0.0
		if est > 0 && c.ABase > 0 {
			d = est - c.ABase
		}
		out = append(out, augChampFit{champ: c, est: est, delta: d, tier: t})
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if (a.est > 0) != (b.est > 0) {
			return a.est > 0
		}
		if a.est > 0 && math.Abs(a.delta-b.delta) > 1e-6 {
			return a.delta > b.delta
		}
		ta, tb := a.tier, b.tier
		if ta == 0 {
			ta = 9
		}
		if tb == 0 {
			tb = 9
		}
		if ta != tb {
			return ta < tb
		}
		return a.champ.ID < b.champ.ID
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func roleCN(role string) string {
	return map[string]string{
		"": "全部", "fighter": "战士", "mage": "法师", "marksman": "射手",
		"assassin": "刺客", "tank": "坦克", "support": "辅助",
	}[role]
}

// drawBrowseViewport 绘制「图鉴速查」页的视口切片(长列表采用视口虚拟化裁剪, 滚轮 60fps 流畅)。
// 返回: 视口画布(高度 <= viewH)、相对 body 顶部坐标的热点列表、内容总高度。
func drawBrowseViewport(db *recoDB, W, pad, viewH, scrollY, bodyTop int, sc float64, hideWR bool) (*canvas, []panelHit, int) {
	px := func(v float64) int { return int(math.Round(v * sc)) }
	if db == nil {
		cv := newCanvas(W, px(80))
		cv.text(pad, px(20), "推荐库尚未加载", px(12), false, cGrey1)
		return cv, nil, px(80)
	}
	bs := browseSnap()
	if bs.mode == 0 && bs.selectedChamp > 0 {
		if c := champByID(bs.selectedChamp); c != nil {
			return drawBrowseChampDetail(db, c, bs, W, pad, viewH, scrollY, bodyTop, sc, hideWR)
		}
		browseUpdate(func(b *panelBrowseState) { b.selectedChamp = 0 })
		bs.selectedChamp = 0
	}
	if bs.mode == 1 && bs.selectedAug != "" {
		if a := db.Augments[bs.selectedAug]; a != nil {
			return drawBrowseAugDetail(db, bs.selectedAug, a, W, pad, viewH, scrollY, bodyTop, sc, hideWR)
		}
		browseUpdate(func(b *panelBrowseState) { b.selectedAug = "" })
		bs.selectedAug = ""
	}
	return drawBrowseList(db, bs, W, pad, viewH, scrollY, bodyTop, sc, hideWR)
}

func drawBrowseList(db *recoDB, bs panelBrowseState, W, pad, viewH, scrollY, bodyTop int, sc float64, hideWR bool) (*canvas, []panelHit, int) {
	px := func(v float64) int { return int(math.Round(v * sc)) }
	// 1) 先算筛选栏高度, 再虚拟化绘制列表
	champs := browseFilterChamps(db, bs.tierFilter, bs.roleFilter, bs.initialFilter, bs.query)
	augs := browseFilterAugs(db, bs.rarityFilter, bs.query)

	// 顶部子模式栏 + 筛选栏占用高度(按真实排布计算)
	filterH := px(108)
	if bs.mode == 1 {
		filterH = px(74)
	}
	if bs.query != "" {
		filterH += px(22)
	}
	rowH := px(44)
	if bs.mode == 1 {
		rowH = px(48)
	}
	count := len(champs)
	if bs.mode == 1 {
		count = len(augs)
	}
	totalH := filterH + max(1, count)*rowH + px(14)
	maxScroll := max(0, totalH-viewH)
	if scrollY > maxScroll {
		scrollY = maxScroll
	}
	if scrollY < 0 {
		scrollY = 0
	}
	outH := min(viewH, totalH)
	cv := newCanvas(W, outH)
	p := &panelPainter{cv: cv, W: W, pad: pad, sc: sc, yOff: bodyTop}

	// 虚拟化绘列表区(仅画落在 [scrollY, scrollY+outH] 内的行)
	if count == 0 {
		ey := filterH - scrollY + px(16)
		if ey >= -px(20) && ey < outH {
			cv.text(pad, ey, "没有匹配的条目(可清空筛选或按 Esc 重置)", px(11.5), false, cGrey1)
		}
	} else if bs.mode == 0 {
		first := max(0, (scrollY-filterH)/rowH)
		last := min(count-1, (scrollY+outH-filterH)/rowH+1)
		for i := first; i <= last; i++ {
			c := champs[i]
			ry := filterH + i*rowH - scrollY
			if ry+rowH <= 0 || ry >= outH {
				continue
			}
			bg := hexc(0x0D1B2A, 0.72)
			if i%2 == 1 {
				bg = hexc(0x091420, 0.72)
			}
			if p.hover(pad, ry, W-pad-px(6), ry+rowH-px(4)) {
				bg = hexc(0x1B2B3D, 0.92)
			}
			cv.fillRound(float64(pad), float64(ry), float64(W-pad-px(6)), float64(ry+rowH-px(4)), 3, bg)
			is := px(30)
			cv.imageRound(pad+px(5), ry+px(5), getIcon(champSrc(c), is))
			tx := pad + px(10) + is
			nw, _ := cv.text(tx, ry+px(4), c.Title, px(12.5), true, cGold1)
			cv.text(tx+nw+px(6), ry+px(6), c.Key, px(10), false, cGrey15)
			sub := roleCN(c.Class)
			if !hideWR {
				if c.CNWR > 0 {
					sub += fmt.Sprintf(" · 海克斯 %.1f%%", c.CNWR*100)
				} else if c.ARAMWR > 0 {
					sub += fmt.Sprintf(" · 极地 %.1f%%", c.ARAMWR*100)
				}
			}
			cv.text(tx, ry+px(22), sub, px(10), false, cGrey1)
			if c.Tier > 0 {
				drawTierBadge(cv, W-pad-px(38), ry+px(12), c.Tier, px(10), "")
			}
			cid := c.ID
			tip := fmt.Sprintf("查看 %s(%s) 的海克斯强度、出装与社区组合", c.Title, c.Key)
			p.hits = append(p.hits, panelHit{pad, ry, W - pad - px(6), ry + rowH - px(4), tip, func() {
				browseUpdate(func(b *panelBrowseState) {
					b.selectedChamp = cid
					b.selectedAug = ""
				})
				panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
			}, false})
		}
	} else {
		first := max(0, (scrollY-filterH)/rowH)
		last := min(count-1, (scrollY+outH-filterH)/rowH+1)
		for i := first; i <= last; i++ {
			it := augs[i]
			a := it.aug
			ry := filterH + i*rowH - scrollY
			if ry+rowH <= 0 || ry >= outH {
				continue
			}
			bg := hexc(0x0D1B2A, 0.72)
			if i%2 == 1 {
				bg = hexc(0x091420, 0.72)
			}
			if p.hover(pad, ry, W-pad-px(6), ry+rowH-px(4)) {
				bg = hexc(0x1B2B3D, 0.92)
			}
			cv.fillRound(float64(pad), float64(ry), float64(W-pad-px(6)), float64(ry+rowH-px(4)), 3, bg)
			is := px(32)
			cv.image(pad+px(5), ry+px(6), getIcon(augSrc(it.id), is), 1, false)
			tx := pad + px(11) + is
			rName, rCol := rarityCNColor(a.Rarity)
			nw, _ := cv.text(tx, ry+px(4), trimRunes(a.Name, 11), px(12), true, rCol)
			if a.Tier > 0 {
				drawTierBadge(cv, tx+nw+px(6), ry+px(5), a.Tier, px(9), "")
			}
			cv.text(W-pad-px(42), ry+px(6), rName, px(9.5), true, rCol)
			desc := trimRunes(strings.ReplaceAll(a.Desc, "\n", " "), 22)
			cv.text(tx, ry+px(23), desc, px(10), false, cGrey1)
			aid := it.id
			tip := fmt.Sprintf("查看「%s」详情、分轮曲线与最适配英雄", a.Name)
			p.hits = append(p.hits, panelHit{pad, ry, W - pad - px(6), ry + rowH - px(4), tip, func() {
				browseUpdate(func(b *panelBrowseState) {
					b.selectedAug = aid
					b.selectedChamp = 0
				})
				panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
			}, false})
		}
	}

	// 顶部筛选栏(随 scrollY 滚出时自然隐藏, 或仅在 y < outH 时绘制)
	fy := px(6) - scrollY
	if fy+filterH > 0 {
		// 遮盖可能被向上卷入的列表项
		cv.fillRect(0, 0, float64(W), float64(max(0, filterH-scrollY)), hexc(0x07121E, 0.96))
		y := fy
		// 子模式切换: 英雄图鉴 / 海克斯图鉴 + 数量统计
		x := pad
		w1, h1 := p.chip(x, y, fmt.Sprintf("英雄 (%d)", len(champs)), bs.mode == 0, func() {
			browseUpdate(func(b *panelBrowseState) { b.mode = 0 })
			panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
		}, "浏览全部英雄的海克斯强度、出装与推荐海克斯")
		x += w1 + px(6)
		p.chip(x, y, fmt.Sprintf("海克斯 (%d)", len(augs)), bs.mode == 1, func() {
			browseUpdate(func(b *panelBrowseState) { b.mode = 1 })
			panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
		}, "浏览全部海克斯描述、1~4 屏曲线与适配英雄")
		y += h1 + px(7)

		if bs.mode == 0 {
			// 档位 + 首字母段筛选行
			x = pad
			for _, tf := range []struct {
				v int
				l string
			}{{0, "全档"}, {1, "T1"}, {2, "T2"}, {3, "T3"}, {4, "T4+"}} {
				tv := tf.v
				cw, ch := p.chip(x, y, tf.l, bs.tierFilter == tv, func() {
					browseUpdate(func(b *panelBrowseState) { b.tierFilter = tv })
					panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
				}, "按海克斯强度档位筛选")
				x += cw + px(4)
				_ = ch
			}
			for _, ig := range []struct{ v, l string }{{"AG", "A-G"}, {"HN", "H-N"}, {"OT", "O-T"}, {"UZ", "U-Z"}} {
				iv := ig.v
				if x+px(38) > W-pad {
					break
				}
				cw, _ := p.chip(x, y, ig.l, bs.initialFilter == iv, func() {
					browseUpdate(func(b *panelBrowseState) {
						if b.initialFilter == iv {
							b.initialFilter = ""
						} else {
							b.initialFilter = iv
						}
					})
					panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
				}, "按英雄英文名首字母筛选(再点取消)")
				x += cw + px(3)
			}
			y += px(26)
			// 定位筛选行
			x = pad
			for _, rf := range []string{"", "fighter", "mage", "marksman", "assassin", "tank", "support"} {
				rv := rf
				cw, _ := p.chip(x, y, roleCN(rv), bs.roleFilter == rv, func() {
					browseUpdate(func(b *panelBrowseState) { b.roleFilter = rv })
					panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
				}, "按英雄定位筛选")
				x += cw + px(4)
			}
			y += px(26)
		} else {
			// 稀有度筛选行
			x = pad
			for _, rf := range []struct{ v, l string }{{"", "全部"}, {"prismatic", "棱彩"}, {"gold", "黄金"}, {"silver", "白银"}} {
				rv := rf.v
				cw, _ := p.chip(x, y, rf.l, bs.rarityFilter == rv, func() {
					browseUpdate(func(b *panelBrowseState) { b.rarityFilter = rv })
					panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
				}, "按海克斯稀有度筛选")
				x += cw + px(6)
			}
			y += px(26)
		}
		if bs.query != "" {
			cv.text(pad, y+px(2), "键盘过滤: "+bs.query, px(10.5), true, cBlue2)
			p.chip(W-pad-px(44), y, "清空", false, func() {
				browseUpdate(func(b *panelBrowseState) { b.query = "" })
				panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
			}, "清空键盘过滤(或按 Esc)")
		}
	}
	// 严格裁剪热点至视口 [0, outH], 杜绝滚出顶部的行/筛选按钮越界遮挡页签栏或底栏
	visHits := make([]panelHit, 0, len(p.hits))
	for _, h := range p.hits {
		if h.y1 <= 0 || h.y0 >= outH {
			continue
		}
		h.y0 = max(0, h.y0)
		h.y1 = min(outH, h.y1)
		visHits = append(visHits, h)
	}
	return cv, visHits, totalH
}

func rarityCNColor(rar string) (string, rgba4) {
	switch rar {
	case "prismatic":
		return "棱彩", hexc(0xD7B4FF, 1)
	case "gold":
		return "黄金", hexc(0xE3C47A, 1)
	case "silver":
		return "白银", hexc(0xB5C3CF, 1)
	}
	return "海克斯", cGold1
}

// drawBrowseChampDetail 图鉴-英雄详情页(展示强度、双模式切换、出装、技能加点、Top 海克斯与社区组合)。
func drawBrowseChampDetail(db *recoDB, c *dbChamp, bs panelBrowseState, W, pad, viewH, scrollY, bodyTop int, sc float64, hideWR bool) (*canvas, []panelHit, int) {
	px := func(v float64) int { return int(math.Round(v * sc)) }
	full := newCanvas(W, px(1350))
	p := &panelPainter{cv: full, W: W, pad: pad, sc: sc, yOff: bodyTop - scrollY}
	y := px(6)
	// 返回按钮 + 模式切换
	wBack, hBack := p.chip(pad, y, "← 返回列表", false, func() {
		browseUpdate(func(b *panelBrowseState) { b.selectedChamp = 0 })
		panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
	}, "返回英雄图鉴列表")
	x := pad + wBack + px(10)
	wM, _ := p.chip(x, y, "海克斯模式", bs.detailMayhem, func() {
		browseUpdate(func(b *panelBrowseState) { b.detailMayhem = true })
	}, "查看海克斯大乱斗出装与推荐强化")
	p.chip(x+wM+px(4), y, "极地大乱斗", !bs.detailMayhem, func() {
		browseUpdate(func(b *panelBrowseState) { b.detailMayhem = false })
	}, "查看普通极地大乱斗(450)出装与符文")
	y += hBack + px(10)

	// 英雄头
	ps := px(52)
	full.fillRound(float64(pad)-2, float64(y)-2, float64(pad+ps)+2, float64(y+ps)+2, float64(ps)/2+2, cGold3)
	full.imageRound(pad, y, getIcon(champSrc(c), ps))
	nx := pad + ps + px(12)
	nw, _ := full.text(nx, y+px(1), c.Title, px(18), true, cGold1)
	full.text(nx+nw+px(6), y+px(8), c.Name+" · "+roleCN(c.Class), px(10.5), false, cGold2)
	bx := nx
	if bs.detailMayhem {
		if c.Tier > 0 {
			bx += drawTierBadge(full, bx, y+px(30), c.Tier, px(10.5), "海克斯 ") + px(6)
		}
		if !hideWR && c.CNWR > 0 {
			full.text(bx, y+px(30), fmt.Sprintf("国服胜率 %.1f%%", c.CNWR*100), px(10.5), false, cGrey1)
		}
	} else {
		at := aramTierOf(c.ARAMWR)
		if at > 0 {
			bx += drawTierBadge(full, bx, y+px(30), at, px(10.5), "大乱斗 ") + px(6)
		}
		if !hideWR && c.ARAMWR > 0 {
			full.text(bx, y+px(30), fmt.Sprintf("极地胜率 %.1f%%", c.ARAMWR*100), px(10.5), false, cGrey1)
		}
	}
	y += ps + px(12)

	// 流派核心出装与技能加点
	v := c.pickVariant("", bs.detailMayhem)
	if v != nil && len(v.Core) > 0 {
		sub := fmt.Sprintf("胜率 %.1f%% · %d 场", v.Core[0].WR*100, v.Core[0].Games)
		if hideWR {
			sub = fmt.Sprintf("主流核心 · %d 场", v.Core[0].Games)
		}
		y = p.section(y, "主流核心出装", sub)
		is := px(38)
		ix := pad
		for i, id := range v.Core[0].IDs {
			if i > 0 {
				full.text(ix-px(2), y+is/2-px(7), "›", px(13), true, cGold4)
				ix += px(9)
			}
			p.icon(ix, y, is, itemSrc(id), itemName(id)+" · "+itoa(itemGold(id))+" 金币", nil, rgba4{})
			ix += is + px(5)
		}
		y += is + px(8)
		if v.Skills != nil && len(v.Skills.Order) >= 3 {
			prio, early, fullOrder := panelFormatSkills(v.Skills.Order)
			full.text(pad, y, "技能加点", px(11), false, cGrey15)
			pw, _ := full.text(pad+px(56), y, "主升 "+prio, px(11.5), true, cGold1)
			full.text(pad+px(64)+pw, y, "前3级 "+early, px(10.5), false, cBlue1)
			p.hits = append(p.hits, panelHit{pad, y, W - pad, y + px(18), "完整加点: " + fullOrder, nil, false})
			y += px(22)
		}
	}

	// 海克斯 Top 推荐(尊重 HideWinRate!)
	if bs.detailMayhem {
		y = drawChampAugSection(p, db, c, y, hideWR, func(aid string) {
			browseUpdate(func(b *panelBrowseState) {
				b.mode = 1
				b.selectedChamp = 0
				b.selectedAug = aid
			})
			panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
		})
	} else if v != nil && v.Runes != nil {
		rn := v.Runes
		y = p.section(y, "推荐符文", fmt.Sprintf("选取 %.0f%%", rn.PR*100))
		rx := pad
		if r := db.Runes[strconv.Itoa(rn.Keystone)]; r != nil {
			p.icon(rx, y, px(34), runeSrc(r), r.Name+" · "+r.Desc, nil, cGold3)
			rx += px(40)
		}
		for _, id := range append(append([]int{}, rn.Perks...), rn.SPerks...) {
			if r := db.Runes[strconv.Itoa(id)]; r != nil {
				p.icon(rx, y+px(4), px(25), runeSrc(r), r.Name+" · "+r.Desc, nil, rgba4{})
				rx += px(29)
			}
		}
		y += px(42)
	}

	y += px(10)
	return sliceBodyCanvas(full.cropH(y), p.hits, viewH, scrollY)
}

// drawBrowseAugDetail 图鉴-海克斯详情页(描述 + 1~4 屏分轮偏差曲线 + 最适配英雄)。
func drawBrowseAugDetail(db *recoDB, augID string, a *dbAug, W, pad, viewH, scrollY, bodyTop int, sc float64, hideWR bool) (*canvas, []panelHit, int) {
	px := func(v float64) int { return int(math.Round(v * sc)) }
	full := newCanvas(W, px(1200))
	p := &panelPainter{cv: full, W: W, pad: pad, sc: sc, yOff: bodyTop - scrollY}
	y := px(6)
	_, hBack := p.chip(pad, y, "← 返回海克斯列表", false, func() {
		browseUpdate(func(b *panelBrowseState) { b.selectedAug = "" })
		panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
	}, "返回海克斯图鉴列表")
	y += hBack + px(10)

	// 海克斯头
	as := px(48)
	rName, rCol := rarityCNColor(a.Rarity)
	full.fillRound(float64(pad)-1, float64(y)-1, float64(pad+as)+1, float64(y+as)+1, 4, hexc(0x010A13, 1))
	full.image(pad, y, getIcon(augSrc(augID), as), 1, false)
	full.strokeRound(float64(pad)-1, float64(y)-1, float64(pad+as)+1, float64(y+as)+1, 4, 1.5, rCol)
	nx := pad + as + px(12)
	full.text(nx, y+px(2), a.Name, px(16), true, rCol)
	bx := nx
	if a.Tier > 0 {
		bx += drawTierBadge(full, bx, y+px(27), a.Tier, px(10.5), "全局 ") + px(6)
	}
	full.text(bx, y+px(27), rName+"海克斯 · ID "+augID, px(10.5), false, cGrey1)
	y += as + px(12)

	// 效果描述
	y = p.section(y, "效果说明", "")
	for _, line := range wrapLines(a.Desc, px(11.5), W-pad*2, false) {
		full.text(pad, y, line, px(11.5), false, cGold1)
		y += px(18)
	}
	y += px(8)

	// 1~4 屏分轮偏差曲线
	if a.Stage != nil && a.StageW != nil {
		sub := "各轮相对平均偏差"
		if hideWR {
			sub = "各轮相对强势趋势"
		}
		y = p.section(y, "1~4 屏分轮表现", sub)
		barX := pad + px(54)
		barW := W - pad*2 - px(118)
		midX := barX + barW/2
		for r := 1; r <= 4; r++ {
			adj := stageAdj(a, r)
			full.text(pad, y+px(1), fmt.Sprintf("第 %d 屏", r), px(11), false, cGrey1)
			full.fillRound(float64(barX), float64(y+px(4)), float64(barX+barW), float64(y+px(12)), 3, hexc(0x162230, 1))
			full.fillRect(float64(midX), float64(y+px(2)), float64(midX+1), float64(y+px(14)), cGrey2)
			frac := math.Max(-1, math.Min(1, adj/0.03))
			col := cBlue2
			if adj < 0 {
				col = cAmber
			}
			bw := int(math.Abs(frac) * float64(barW/2))
			if bw > 0 {
				if adj >= 0 {
					full.fillRound(float64(midX), float64(y+px(4)), float64(midX+bw), float64(y+px(12)), 2, col)
				} else {
					full.fillRound(float64(midX-bw), float64(y+px(4)), float64(midX), float64(y+px(12)), 2, col)
				}
			}
			valTxt := fmt.Sprintf("%+.1fpp", adj*100)
			if hideWR {
				switch {
				case adj >= 0.008:
					valTxt = "明显偏强"
				case adj >= 0.002:
					valTxt = "略偏强"
				case adj <= -0.008:
					valTxt = "明显偏弱"
				case adj <= -0.002:
					valTxt = "略偏弱"
				default:
					valTxt = "均衡"
				}
			}
			full.text(barX+barW+px(8), y+px(1), valTxt, px(10.5), true, col)
			y += px(20)
		}
		y += px(6)
	}

	// 最适配英雄 Top 8(点击直接跳该英雄详情)
	fits := browseTopChampsForAug(db, augID, 8)
	if len(fits) > 0 {
		sub := "按相对英雄均值的增益排序 · 点击看英雄"
		if hideWR {
			sub = "综合适配排序 · 点击看英雄"
		}
		y = p.section(y, "最适配英雄", sub)
		is := px(36)
		x := pad
		for _, f := range fits {
			c := f.champ
			rank, _, _ := augRankGrade(f.est, c.ABase, f.tier)
			tip := fmt.Sprintf("%s · 适配档位 %s · 点击查看英雄详情", c.Title, rank)
			if !hideWR && f.est > 0 {
				tip = fmt.Sprintf("%s · 估计胜率 %.1f%%(%+.1fpp) · 点击查看英雄详情", c.Title, f.est*100, f.delta*100)
			}
			cid := c.ID
			p.icon(x, y, is, champSrc(c), tip, func() {
				browseUpdate(func(b *panelBrowseState) {
					b.mode = 0
					b.selectedAug = ""
					b.selectedChamp = cid
				})
				panelStateUpdate(func(st *panelUIState) { st.scrollY = 0 })
			}, rgba4{})
			if !hideWR && f.est > 0 {
				drawPctBadge(full, x+is-px(17), y+is-px(12), f.est, c.ABase, px(8.5))
			} else {
				drawAugGradeBadge(full, x+is-px(15), y+is-px(12), f.est, c.ABase, f.tier, px(8.5))
			}
			x += is + px(6)
			if x+is > W-pad {
				x = pad
				y += is + px(6)
			}
		}
		if x > pad {
			y += is + px(10)
		}
	}

	y += px(10)
	return sliceBodyCanvas(full.cropH(y), p.hits, viewH, scrollY)
}
