// augtrack.go — 一次三选一之内的卡位跟踪, 让标注稳定
//
// 别人电脑上实测(一次扫描 1~2 秒): 某一帧只读到两张、读错一张、整块兜底把卡排错位置, 标注就在
// 三张/两张之间来回跳, 推荐卡和理由跟着变。现在每个卡位记住当前的卡:
//   - 这次至少读到一张时, 读不到的卡位沿用(显示中最多 slotKeep); 一张都没读到才算没有(连续两次收起)
//   - 同一卡位读到另一张卡要 4 秒内连续两次才换(刷新是真换, 一次误读不算)
//   - 一轮三选一里不会出现重复的卡: 读到别的卡位已有的卡当误读丢掉
//   - 卡片矩形/描述文字底边按第一次量准的锁住, 变化明显(超过 moveRect / moveTextB)才更新, 不跟着逐帧误差抖
//   - 每个卡位另记「最近一次读到的卡」(不管确认没有): 刷新后马上点新卡时, 记录已选用它
package main

import (
	"math"
	"time"
)

const (
	slotKeep  = 10 * time.Second
	pendKeep  = 4 * time.Second // 换卡的两次读数最多隔多久
	moveRect  = 0.02            // ×H
	moveTextB = 0.03            // ×H
)

type slotTrack struct {
	c      augChoice // 当前采信的卡(矩形/文字底已稳定)
	seen   time.Time // 最近一次读到它
	pendID string    // 这个卡位读到的另一张卡(待确认)
	pendN  int
	pendAt time.Time
	rawID  string // 最近一次读到的卡(不管确认没有)
	rawAt  time.Time
	// 刷新按钮状态要连续两次读到一样的才改(鼠标悬停/特效会让一次读数变; 一变「建议刷新」和推荐内容就跟着重算)
	rerPend, rerPendN int
}

func rectFar(a, b augChoice, H int) bool {
	d := moveRect * float64(H)
	return math.Abs(float64(a.CardL-b.CardL)) > d || math.Abs(float64(a.CardT-b.CardT)) > d ||
		math.Abs(float64(a.CardR-b.CardR)) > d || math.Abs(float64(a.CardB-b.CardB)) > d
}

// adoptRect 矩形: 按金边量准的优先; 都量准了只在明显移动时更新
func adoptRect(dst *augChoice, src augChoice, H int) {
	if src.CardR <= src.CardL {
		return
	}
	if dst.CardR <= dst.CardL || (src.Snapped && !dst.Snapped) || (src.Snapped == dst.Snapped && rectFar(*dst, src, H)) {
		dst.CardL, dst.CardT, dst.CardR, dst.CardB, dst.Snapped = src.CardL, src.CardT, src.CardR, src.CardB, src.Snapped
	}
}

// keepStable 同一张卡又读到一次: 矩形/文字底只在变化明显时更新; 刷新按钮状态第一次读到直接用, 之后要连续两次一样才改
func keepStable(st *slotTrack, c augChoice, H int) {
	dst := &st.c
	adoptRect(dst, c, H)
	if c.Sticker != "" { // 心之钢贴纸: 读到一次就算(动画中可能有几帧读不到)
		dst.Sticker = c.Sticker
	}
	if c.TextB > 0 && (dst.TextB == 0 || math.Abs(float64(c.TextB-dst.TextB)) > moveTextB*float64(H)) {
		dst.TextB = c.TextB
	}
	switch {
	case c.Reroll == 0 || c.Reroll == dst.Reroll:
		st.rerPend, st.rerPendN = 0, 0
	case dst.Reroll == 0:
		dst.Reroll = c.Reroll
	default:
		if st.rerPend == c.Reroll {
			st.rerPendN++
		} else {
			st.rerPend, st.rerPendN = c.Reroll, 1
		}
		if st.rerPendN >= 2 {
			dst.Reroll, st.rerPend, st.rerPendN = c.Reroll, 0, 0
		}
	}
}

// trackOffer 用这次新读到的卡更新卡位记忆, 返回稳定的卡列表(按卡位从左到右, 已 markBest)。调用方持 augState 锁
func trackOffer(read []augChoice, fresh [3]bool, H int, now time.Time) []augChoice {
	held := map[string]int{} // 已采信的卡 → 卡位
	for k, st := range augState.slots {
		if st.c.ID != "" {
			held[st.c.ID] = k
		}
	}
	var done [3]bool
	for _, c := range read {
		k := c.Slot
		if c.By != "ocr" || k < 0 || k > 2 || !fresh[k] || done[k] {
			continue
		}
		done[k] = true // 每个卡位每次扫描只算一次
		st := &augState.slots[k]
		st.rawID, st.rawAt = c.ID, now
		if j, ok := held[c.ID]; ok && j != k { // 别的卡位已经是这张: 当误读
			continue
		}
		switch {
		case st.c.ID == "" || now.Sub(st.seen) > slotKeep:
			if st.c.ID != "" {
				delete(held, st.c.ID)
			}
			st.c, st.seen, st.pendID, st.pendN, st.rerPend, st.rerPendN = c, now, "", 0, 0, 0
			held[c.ID] = k
		case st.c.ID == c.ID:
			st.seen, st.pendID, st.pendN = now, "", 0
			keepStable(st, c, H)
		default: // 读到另一张: 4 秒内连续两次才换(刷新换了卡, 或之前读错了); 位置沿用量准的
			if st.pendID == c.ID && now.Sub(st.pendAt) <= pendKeep {
				st.pendN++
			} else {
				st.pendID, st.pendN = c.ID, 1
			}
			st.pendAt = now
			if st.pendN >= 2 {
				nc := c
				adoptRect(&nc, st.c, H)
				delete(held, st.c.ID)
				st.c, st.seen, st.pendID, st.pendN, st.rerPend, st.rerPendN = nc, now, "", 0, 0, 0
				held[c.ID] = k
			}
		}
	}
	keep := slotKeep
	if !augState.Active { // 还没显示时只认最近读到的(别把之前零星读到、没成型的卡并进来)
		keep = 3 * time.Second
	}
	var out []augChoice
	for k := 0; k < 3; k++ {
		if st := augState.slots[k]; st.c.ID != "" && now.Sub(st.seen) <= keep {
			c := st.c
			c.Slot, c.Best = k, false
			out = append(out, c)
		}
	}
	markBest(out)
	return out
}

// slotLatestIDs 每个卡位当前的卡: 正在换卡确认中的取最近读到的(刷新后马上点了新卡)。调用方持 augState 锁
func slotLatestIDs() [3]string {
	var ids [3]string
	for k, st := range augState.slots {
		ids[k] = st.c.ID
		if st.pendID != "" && st.rawID == st.pendID { // 最近一次读到的就是待确认的新卡(读回旧卡时 pend 会清掉)
			ids[k] = st.rawID
		}
	}
	return ids
}
