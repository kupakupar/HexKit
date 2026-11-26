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
