package main

import (
	"sort"
	"testing"
	"time"
)

// 左侧出装: 各种分辨率、阵亡/活着、说明很多时, 整张都放得进竖直范围(不靠 itemsPlace 截掉, 装备一件不少);
// 活着时说明不往聊天框(itemsAliveBotY 以下)上压, 往下延只给装备用; 一般局中(5 件待买)活着时 1080p 以上整张在聊天框上面
func TestItemsLayoutFits(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	var all []string
	for id, it := range db.Items {
		if it.Gold >= 2500 {
			all = append(all, id)
		}
	}
	sort.Strings(all)
	if len(all) < 7 {
		t.Skip("推荐库装备太少")
	}
	long := "这是一条很长的说明文字, 用来把左侧出装撑到最高, 看看放不下时会不会把装备挤掉"
	full := &itemPlan{
		Src: "海克斯实战统计 · 推荐库 16.21(游戏已 16.23)", Live: true, Gold: 500, Mayhem: true,
		Picked: []string{"1205", "1067", "1030", "1001", "1002", "1003"},
		Note:   "局内数据中断, 显示上次的装备", Warn: "推荐库还是 16.21(游戏 16.23), 新卡可能认不出",
		Adjust: []string{long, long, long}, Dir: long, Style: "均衡", StyleNote: long,
		Band: "本局乐队 五杀乐队: 强化你的一个基础技能", BandTip: long + long,
	}
	full.Rows = append(full.Rows, planRow{ID: all[0], State: "owned"})
	for i, id := range all[1:7] {
		r := planRow{ID: id, State: "later", Cost: 3000}
		if i == 0 {
			r.State, r.Short, r.Buy, r.BuyAt, r.Why = "next", 2500, all[0], 400, long
		}
		full.Rows = append(full.Rows, r)
	}
	start := *full
	start.Rows = start.Rows[1:]
	start.Start, start.StartCost = [][2]string{{all[0], "1"}, {"2003", "2"}}, 1400
	typical := &itemPlan{Src: "海克斯实战统计", Live: true, Gold: 1700, Mayhem: true, Picked: []string{"1205"},
		Adjust: []string{long}, Style: "均衡", Band: "本局乐队 心之钢: 部分海克斯带贴纸", BandTip: long}
	typical.Rows = append(typical.Rows, planRow{ID: all[0], State: "owned"})
	for i, id := range all[1:6] {
		r := planRow{ID: id, State: "later", Cost: 3000}
		if i == 0 {
			r.State, r.Short, r.Buy, r.BuyAt, r.Why = "next", 1300, all[0], 1100, long
		}
		typical.Rows = append(typical.Rows, r)
	}
	for _, tc := range []struct {
		name string
		p    *itemPlan
	}{{"满屏说明", full}, {"开局出门装", &start}, {"一般局中", typical}} {
		for _, gh := range []int{720, 768, 900, 1080, 1200, 1440, 2160} {
			for _, dead := range []bool{false, true} {
				itemsLookMemo.key = ""
				t0 := time.Now()
				cv := renderItems(tc.p, gh, dead)
				cost := time.Since(t0)
				looks, top := itemsLooksGlance, itemsTopY
				if dead {
					looks, top = itemsLooksShop, itemsDeadTopY
				}
				lk := looks[itemsLookMemo.idx]
				H := float64(gh)
				_, must, total := drawItems(tc.p, gh, lk, int((lk.notesBot-top)*H), 0)
				t.Logf("%s %dp 阵亡=%v: 排法 %d(一行一件=%v 缩放 %.2f), 装备到 %.2fH, 整张到 %.2fH, 用时 %v",
					tc.name, gh, dead, itemsLookMemo.idx, lk.oneLine, lk.scale, top+float64(must)/H, top+float64(total)/H, cost)
				if avail := int((itemsBotY - top) * H); cv.h > avail {
					t.Errorf("%s %dp 阵亡=%v: 高 %d 超过可用 %d, 会被截掉", tc.name, gh, dead, cv.h, avail)
				}
				if notes := int((lk.notesBot - top) * H); total > must && total+4 > notes {
					t.Errorf("%s %dp 阵亡=%v: 说明画到了 %.2fH, 超过 %.2fH", tc.name, gh, dead, top+float64(total)/H, lk.notesBot)
				}
				if tc.p == typical && !dead && gh >= 1080 && lk.bot != itemsAliveBotY {
					t.Errorf("%dp 活着: 一般局中应该在 %.2fH 以内放下(实际用了排法 %d)", gh, itemsAliveBotY, itemsLookMemo.idx)
				}
				// 横向: 每种排法(含缩小的)文字都不该碰到画布右边(碰到就是被切掉了)
				for li, lk := range looks {
					_, _, tot := drawItems(tc.p, gh, lk, int((lk.notesBot-top)*H), 0)
					cv, _, _ := drawItems(tc.p, gh, lk, int((lk.notesBot-top)*H), tot+4)
					for y := 0; y < cv.h; y++ {
						if a := cv.px[(y*cv.w+cv.w-1)*4+3]; a > 0.05 {
							t.Errorf("%s %dp 阵亡=%v 排法 %d: 第 %d 行画到了画布最右边(被切)", tc.name, gh, dead, li, y)
							break
						}
					}
				}
			}
		}
	}
}

// 金币一变,「可先买」那行时有时无: 已经换成紧凑排法后, 差一点点放得下时不换回去(不在两种排法之间来回跳)
func TestItemsLayoutSticky(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	var all []string
	for id, it := range db.Items {
		if it.Gold >= 2500 {
			all = append(all, id)
		}
	}
	sort.Strings(all)
	if len(all) < 7 {
		t.Skip("推荐库装备太少")
	}
	long := "这是一条很长的理由, 把详细排法撑到刚好放不下, 看金币变化时排法会不会来回换"
	p := &itemPlan{Src: "海克斯实战统计", Live: true, Gold: 500, Note: "局内数据中断, 显示上次的装备",
		Warn: "推荐库还是 16.21(游戏 16.23), 新卡可能认不出"}
	for i, id := range all[:6] {
		r := planRow{ID: id, State: "later", Cost: 3000}
		if i == 0 {
			r.State, r.Short, r.Buy, r.BuyAt, r.Why = "next", 2500, all[6], 400, long+long
		}
		p.Rows = append(p.Rows, r)
	}
	// 找一个高度: 带「可先买」时详细排法刚好放不下, 不带时刚好放得下
	noBuy := *p
	noBuy.Rows = append([]planRow(nil), p.Rows...)
	noBuy.Rows[0].Buy = ""
	for gh := 500; gh <= 2400; gh++ {
		top, H := itemsDeadTopY, float64(gh)
		avail := int((itemsBotY - top) * H)
		lk := itemsLooksShop[0]
		_, withBuy, _ := drawItems(p, gh, lk, avail, 0)
		_, without, _ := drawItems(&noBuy, gh, lk, avail, 0)
		if !(withBuy > avail && without <= avail) {
			continue
		}
		itemsLookMemo.key = ""
		renderItems(p, gh, true)
		if itemsLookMemo.idx == 0 {
			t.Fatalf("%dp: 带「可先买」时详细排法放不下, 却选了详细排法", gh)
		}
		first := itemsLookMemo.idx
		renderItems(&noBuy, gh, true)
		t.Logf("%dp: 带「可先买」用排法 %d, 少一行后用排法 %d", gh, first, itemsLookMemo.idx)
		if itemsLookMemo.idx == 0 {
			t.Errorf("%dp: 少了一行就换回详细排法(没有余量), 会来回跳", gh)
		}
		return
	}
	t.Skip("没找到刚好卡在边上的高度")
}

// 720p/1080p/1440p × 90%/100%/110% 缩放 × 左手小地图 × 动态死亡回顾高度 × 重伤/局势/敌方海克斯提示:
// 装备一件不少、绝不越过竖直/横向边界、左手小地图绝不遮挡左下角、暗底三档透明度单调递增
func TestItemsLayoutOverlayConfigs(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	defer func() {
		itemsLookMemo.Lock()
		itemsLookMemo.key, itemsLookMemo.idx = "", 0
		itemsLookMemo.Unlock()
	}()
	var all []string
	for id, it := range db.Items {
		if it.Gold >= 2500 {
			all = append(all, id)
		}
	}
	sort.Strings(all)
	if len(all) < 7 {
		t.Skip("推荐库装备太少")
	}
	p := &itemPlan{
		Src:         "海克斯实战统计",
		Live:        true,
		Gold:        1450,
		Mayhem:      true,
		Picked:      []string{"1205", "1067", "1030"},
		GrievousNow: "重伤建议: 可先花 800 金挂 湮灭宝珠(不挤占核心三件)",
		ThreatNote:  "局势: 法伤 74% · 对面最肥 萨勒芬妮 8/1 · 队友未出重伤",
		Adjust:      []string{"已选海克斯强化护盾与技能急速, 提前做出装核心"},
		Style:       "均衡",
		Band:        "本局乐队 五杀乐队: 强化你的一个基础技能",
		BandTip:     "强化技能: 默认选主升的 Q(按常见加点)",
	}
	p.Rows = append(p.Rows, planRow{ID: all[0], State: "owned"})
	for i, id := range all[1:7] {
		r := planRow{ID: id, State: "later", Cost: 3000}
		if i == 0 {
			r.State, r.Short, r.Buy, r.BuyAt, r.Why = "next", 1550, all[0], 800, "对面法伤占 74%, 优先抗性"
		}
		p.Rows = append(p.Rows, r)
	}
	tabHints := []string{
		"计分板: 敌方已拿 2 个治疗系海克斯, 注意重伤",
		"计分板: 敌方已拿 2 个控制系海克斯, 注意韧性",
	}

	for _, gh := range []int{720, 1080, 1440} {
		gw := gh * 16 / 9
		H := float64(gh)
		for _, scaleMode := range []int{0, 1, 2} {
			for _, leftMap := range []bool{false, true} {
				for _, dead := range []bool{false, true} {
					deadTops := []float64{itemsDeadTopY}
					if dead {
						deadTops = []float64{0.28, 0.36, itemsDeadTopY}
					}
					for _, dt := range deadTops {
						cfg := itemsRenderCfg{
							deadTopY:    dt,
							leftMinimap: leftMap,
							alphaMode:   0,
							scaleMode:   scaleMode,
							tabHints:    tabHints,
						}
						itemsLookMemo.Lock()
						itemsLookMemo.key = ""
						itemsLookMemo.Unlock()

						cv := renderItemsWithCfg(p, gh, dead, cfg)
						if cv == nil {
							t.Fatalf("%dp scale=%d leftMap=%v dead=%v dt=%.2f: renderItemsWithCfg 返回 nil", gh, scaleMode, leftMap, dead, dt)
						}
						looks, top, bot := itemsLooksFor(dead, cfg)
						itemsLookMemo.Lock()
						lk := looks[itemsLookMemo.idx]
						usedIdx := itemsLookMemo.idx
						itemsLookMemo.Unlock()

						avail := int((bot - top) * H)
						rawCV, must, total := drawItemsWithHints(p, gh, lk, int((lk.notesBot-top)*H), 0, cfg.tabHints)
						_ = rawCV
						if must > avail {
							t.Errorf("%dp scale=%d leftMap=%v dead=%v dt=%.2f: 待买装备高 %d 超过可用 %d(排法 %d)",
								gh, scaleMode, leftMap, dead, dt, must, avail, usedIdx)
						}
						if cv.h > avail {
							t.Errorf("%dp scale=%d leftMap=%v dead=%v dt=%.2f: 画布高 %d 超过可用 %d(排法 %d)",
								gh, scaleMode, leftMap, dead, dt, cv.h, avail, usedIdx)
						}
						if notesAvail := int((lk.notesBot - top) * H); total > must && total+4 > notesAvail {
							t.Errorf("%dp scale=%d leftMap=%v dead=%v dt=%.2f: 说明底 %.3fH 超过 %.3fH",
								gh, scaleMode, leftMap, dead, dt, top+float64(total)/H, lk.notesBot)
						}
						placed, _, py := itemsPlaceWithCfg(cv, 0, 0, gw, gh, dead, cfg)
						if leftMap && py+placed.h > int(itemsLeftMapBotY*H)+1 {
							t.Errorf("%dp scale=%d dead=%v dt=%.2f: 左手小地图模式下底边 %d 超过安全区 %d",
								gh, scaleMode, dead, dt, py+placed.h, int(itemsLeftMapBotY*H))
						}
						if dead && py != int(dt*H) {
							t.Errorf("%dp dead dt=%.2f: 起始 y=%d, 期望 %d", gh, dt, py, int(dt*H))
						}
						// 横向不切字: 所选排法(不带暗底渐隐扩展)最右一列像素不得被文字/图标碰到
						noBG, _, _ := drawItemsWithHints(p, gh, lk, int((lk.notesBot-top)*H), total+4, cfg.tabHints)
						for y := 0; y < noBG.h; y++ {
							if a := noBG.px[(y*noBG.w+noBG.w-1)*4+3]; a > 0.05 {
								t.Errorf("%dp scale=%d leftMap=%v dead=%v dt=%.2f 排法 %d: 第 %d 行触及最右边界(w=%d)",
									gh, scaleMode, leftMap, dead, dt, usedIdx, y, noBG.w)
								break
							}
						}
					}
				}
			}
		}
	}

	// 动态死亡回顾上移(0.28H vs 0.47H): 1080p 左手小地图阵亡态下, 0.28H 空间更大、能放下局势/重伤/敌方海克斯提示
	cfgShort := itemsRenderCfg{deadTopY: 0.28, leftMinimap: true, tabHints: tabHints}
	cfgDefault := itemsRenderCfg{deadTopY: itemsDeadTopY, leftMinimap: true, tabHints: tabHints}
	cvShort := renderItemsWithCfg(p, 1080, true, cfgShort)
	cvDef := renderItemsWithCfg(p, 1080, true, cfgDefault)
	_, _, yShort := itemsPlaceWithCfg(cvShort, 0, 0, 1920, 1080, true, cfgShort)
	_, _, yDef := itemsPlaceWithCfg(cvDef, 0, 0, 1920, 1080, true, cfgDefault)
	if !(yShort < yDef) {
		t.Errorf("动态死亡回顾(0.28H)应比默认(0.47H)位置更高: yShort=%d yDef=%d", yShort, yDef)
	}

	// 暗底三档透明度(1=淡 0.42 < 0=标准 0.66 < 2=深 0.82)
	sampleAlpha := func(mode int) float32 {
		blank := newCanvas(120, 80)
		bg := withBackdropAlpha(blank, overlayBackdropAlpha(mode))
		return bg.px[(40*bg.w+20)*4+3]
	}
	aLight, aStd, aDark := sampleAlpha(1), sampleAlpha(0), sampleAlpha(2)
	if !(aLight < aStd && aStd < aDark) {
		t.Errorf("暗底透明度应满足 淡 < 标准 < 深, 实际 light=%.3f std=%.3f dark=%.3f", aLight, aStd, aDark)
	}
}
