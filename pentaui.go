// pentaui.go — 五杀乐队(海克斯大乱斗 4.0)的技能强化卡: 认出来后直接在卡上标推荐哪张(规则同 bandadvice.go)
//
// 界面和海克斯三选一同一套卡位, 卡名是 重型(Q) / 力量(W) / 鞭挞(E) / 厄运(R), 卡面写「强化【技能名】技能!」。
// 第一次(开局)只有 Q/W/E; 18 级第二次三张里会有 R。实战画面: 2026-10-31 B 站 4.0 整局视频 17:33 那次是 W/E/R。
// 不进海克斯三选一的流程(不数屏、不记已选、不算刷新), 只在卡上标。
package main

import (
	"fmt"
	"image"
	"strings"
	"sync"
	"time"
)

var pentaOffer struct {
	sync.Mutex
	at                     time.Time
	keys                   [3]int             // 每个卡位 1~4 = Q/W/E/R, 0 = 没读到
	rects                  [3]image.Rectangle // 截图内坐标
	textB                  [3]int
	orgX, orgY, orgW, orgH int
	hwnd                   uintptr
	game                   int64
	logged                 string
}

// notePentaOffer 扫描线程: 认出五杀技能卡时记下卡位(标准布局 + 金边修正)
func notePentaOffer(img *image.RGBA, keys [3]int, ox, oy int, hwnd uintptr) {
	b := img.Bounds()
	W, H := float64(b.Dx()), float64(b.Dy())
	var rects [3]image.Rectangle
	var textB [3]int
	for k := 0; k < 3; k++ {
		if keys[k] == 0 {
			continue
		}
		cx := W/2 + float64(k-1)*cardDX*H
		l, t, r, bt, _ := snapCardRect(img, int(cx-cardHalfW*H), int(cardTopY*H), int(cx+cardHalfW*H), int(cardBotY*H))
		rects[k] = image.Rect(l, t, r, bt)
		textB[k] = cardTextBottom(img, l, t, r, bt)
	}
	game := session.GameID()
	hasKey := false
	for _, k := range keys {
		if k > 0 {
			hasKey = true
			break
		}
	}
	if hasKey {
		headlinerInferForGame(game, "Pentakill", "五杀技能卡")
	}
	pentaOffer.Lock()
	defer pentaOffer.Unlock()
	pentaOffer.at, pentaOffer.keys, pentaOffer.rects, pentaOffer.textB = time.Now(), keys, rects, textB
	pentaOffer.orgX, pentaOffer.orgY, pentaOffer.orgW, pentaOffer.orgH, pentaOffer.hwnd = ox, oy, b.Dx(), b.Dy(), hwnd
	pentaOffer.game = game
	if sig := fmt.Sprint(game, keys); pentaOffer.logged != sig {
		pentaOffer.logged = sig
		var ks []string
		for _, k := range keys {
			if k > 0 {
				ks = append(ks, []string{"", "Q", "W", "E", "R"}[k])
			}
		}
		logf("aug: 五杀乐队技能卡 %s", strings.Join(ks, "/"))
	}
}

// pentaPick 几张技能卡里推荐哪张(卡位下标, -1 = 没有加点数据不推荐)、「也可以」哪张、理由。
// 三张里有大招(18 级那次)且大招不是基础技能: 默认大招(冷却最长, 20 急速省下的秒数最多), 第二主升标「也可以」;
// 否则按加点顺序的主次(乌迪尔 R 也算基础技能)
func pentaPick(keys [3]int, v *dbVariant) (int, int, []augLine) {
	if v == nil || v.Skills == nil || len(v.Skills.Order) < 6 {
		return -1, -1, nil
	}
	order := skillRank(v.Skills.Order) // 0~3 = Q/W/E/R
	rank := func(key int) int {
		for i, a := range order {
			if a == key-1 {
				return i
			}
		}
		return 9
	}
	best, also := -1, -1
	ultBasic := len(order) == 4
	for k, key := range keys {
		if key == 4 && !ultBasic {
			best = k
		}
	}
	if best >= 0 {
		for k, key := range keys {
			if key > 0 && k != best && (also < 0 || rank(key) < rank(keys[also])) {
				also = k
			}
		}
		why := []augLine{{"大招冷却最长, 20 急速省下的秒数最多", 0, 0}}
		if also >= 0 {
			why = append(why, augLine{"靠小技能打伤害的英雄, 选「也可以」那张(第二主升)", 2, 2})
		}
		return best, also, why
	}
	for k, key := range keys {
		if key == 0 {
			continue
		}
		switch {
		case best < 0 || rank(key) < rank(keys[best]):
			best, also = k, best
		case also < 0 || rank(key) < rank(keys[also]):
			also = k
		}
	}
	if best < 0 {
		return -1, -1, nil
	}
	return best, also, []augLine{
		{"主升技能, 用得最多", 0, 0},
		{"按常见加点 " + skillPriority(v.Skills.Order) + "; 你更依赖哪个技能就选哪个", 2, 2},
	}
}

// pentaOverlayCards 五杀技能卡的标注(屏幕坐标); 没有(或已过时、窗口变了)返回 nil
func pentaOverlayCards() ([]augCard, int, int, string) {
	pentaOffer.Lock()
	at, keys, rects, textB := pentaOffer.at, pentaOffer.keys, pentaOffer.rects, pentaOffer.textB
	orgX, orgY, orgW, orgH, h, game := pentaOffer.orgX, pentaOffer.orgY, pentaOffer.orgW, pentaOffer.orgH, pentaOffer.hwnd, pentaOffer.game
	pentaOffer.Unlock()
	if at.IsZero() || time.Since(at) > 2500*time.Millisecond {
		return nil, 0, 0, ""
	}
	cur, champID, vid, abil := session.PentaOverlayContext()
	champ := champByID(champID)
	if cur != game || champ == nil {
		return nil, 0, 0, ""
	}
	if h != 0 {
		x, y, w, hh, ok := clientRect(h)
		if !ok || x != orgX || y != orgY || w != orgW || hh != orgH || !gameIsForeground(h) {
			return nil, 0, 0, ""
		}
	}
	known := 0
	for _, k := range keys {
		if k > 0 {
			known++
		}
	}
	best, also, why := pentaPick(keys, champ.pickVariant(vid, true))
	if best < 0 || known < 2 { // 只读到一张: 不知道另外两张是什么, 不标
		return nil, 0, 0, ""
	}
	var cards []augCard
	var sig strings.Builder
	for k, key := range keys {
		rc := rects[k]
		if key == 0 || rc.Dx() <= 0 {
			continue
		}
		name := []string{"", "Q", "W", "E", "R"}[key]
		if n := abil[key-1]; n != "" { // 局内接口的技能名(游戏语言)
			name += "「" + n + "」"
		}
		cd := augCard{l: orgX + rc.Min.X, t: orgY + rc.Min.Y, r: orgX + rc.Max.X, b: orgY + rc.Max.Y, label: name}
		if textB[k] > rc.Min.Y {
			cd.textB = orgY + textB[k]
		}
		switch k {
		case best:
			cd.best, cd.label, cd.reason = true, "★ 推荐强化 "+name, why
		case also:
			cd.also, cd.label = true, "也可以 · "+name
		}
		cards = append(cards, cd)
		fmt.Fprintf(&sig, "penta:%d,%d,%d,%d,%s;", cd.l, cd.t, cd.r, cd.b, cd.label)
	}
	return cards, orgW, orgH, sig.String()
}
