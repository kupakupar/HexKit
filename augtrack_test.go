package main

import (
	"strings"
	"testing"
	"time"
)

// TestTrackOffer 按别人电脑上那局的真实过程: 三张 → 某帧只读到两张 → 一次误读 → 刷新换卡 → 逐帧位置抖动。
// 显示的结果应该稳定: 不少卡、不重复、误读不换、刷新两次确认后才换、矩形不跟着抖
func TestTrackOffer(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	byName := map[string]string{}
	for id, a := range db.Augments {
		byName[a.Name] = id
	}
	const H = 1440
	card := func(name string, slot, dx int) augChoice {
		c := augChoiceOf(byName[name], 904)
		if c.ID == "" {
			t.Fatalf("库里没有 %s", name)
		}
		cx := 1280 + (slot-1)*490 + dx
		c.By, c.Slot = "ocr", slot
		c.CardL, c.CardT, c.CardR, c.CardB, c.Snapped = cx-213, 257, cx+213, 958, true
		c.TextB = 720 + dx
		return c
	}
	scan := func(cs ...augChoice) string {
		var fresh [3]bool
		for _, c := range cs {
			fresh[c.Slot] = true
		}
		out := trackOffer(cs, fresh, H, time.Now())
		var ns []string
		for _, c := range out {
			ns = append(ns, c.Name)
		}
		return strings.Join(ns, " / ")
	}
	augState.Lock()
	defer augState.Unlock()
	augState.slots = [3]slotTrack{}
	augState.Active = true // 已在显示(沿用读不到的卡位)
	defer func() { augState.Active = false }()

	want := "生机迸发 / 珠光护手 / 冰雪爆裂"
	if got := scan(card("生机迸发", 0, 0), card("珠光护手", 1, 0), card("冰雪爆裂", 2, 0)); got != want {
		t.Fatalf("三张都读到: %s", got)
	}
	if got := scan(card("珠光护手", 1, 2), card("冰雪爆裂", 2, -3)); got != want {
		t.Errorf("某帧只读到两张, 应沿用第一张: %s", got)
	}
	if got := scan(card("生机迸发", 0, 1), card("星界躯体", 1, 0)); got != want {
		t.Errorf("中间那张误读一次不该换: %s", got)
	}
	scan(card("星界躯体", 2, 0)) // 右边刷新成星界躯体: 第一次读到
	if got := scan(card("星界躯体", 2, 1)); got != "生机迸发 / 珠光护手 / 星界躯体" {
		t.Errorf("刷新后连续两次读到新卡应换: %s", got)
	}
	// 同一张卡出现在两个卡位: 只留一个
	scan(card("星界躯体", 1, 0))
	scan(card("星界躯体", 1, 0))
	if got := scan(); strings.Count(got, "星界躯体") != 1 {
		t.Errorf("同一张卡不该占两个卡位: %s", got)
	}
	// 刷新后只读到一次新卡就点了它: 记录已选取该卡位最新读到的
	augState.slots = [3]slotTrack{}
	scan(card("生机迸发", 0, 0), card("珠光护手", 1, 0), card("冰雪爆裂", 2, 0))
	scan(card("黎明使者的坚决", 1, 0))
	if ids := slotLatestIDs(); db.Augments[ids[1]].Name != "黎明使者的坚决" || db.Augments[augState.slots[1].c.ID].Name != "珠光护手" {
		t.Errorf("换卡确认中: 显示仍是旧卡, 记已选应取新卡; 实际 %s / %s", db.Augments[ids[1]].Name, augState.slots[1].c.Name)
	}
	// 空卡位误读成别的卡位已有的卡: 当误读, 原卡位不受影响
	augState.slots = [3]slotTrack{}
	scan(card("生机迸发", 0, 0), card("冰雪爆裂", 2, 0))
	if got := scan(card("生机迸发", 1, 0)); got != "生机迸发 / 冰雪爆裂" {
		t.Errorf("误读成左边那张不该挤掉它: %s", got)
	}
	// 位置逐帧差几个像素: 矩形和文字底不变
	augState.slots = [3]slotTrack{}
	scan(card("生机迸发", 0, 0), card("珠光护手", 1, 0), card("冰雪爆裂", 2, 0))
	before := augState.slots[0].c
	scan(card("生机迸发", 0, 6), card("珠光护手", 1, -5), card("冰雪爆裂", 2, 4))
	if after := augState.slots[0].c; after.CardL != before.CardL || after.TextB != before.TextB {
		t.Errorf("小抖动不该改矩形/文字底: %d→%d, %d→%d", before.CardL, after.CardL, before.TextB, after.TextB)
	}
	augState.slots = [3]slotTrack{}
}
