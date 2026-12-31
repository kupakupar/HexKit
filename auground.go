// auground.go — 第几屏(选取轮次)识别 + 分轮修正 + 刷新的期望值决策
//
// 规则(LoL Wiki 等): 3/7/11/15 级各一屏; 每张卡每屏能免费刷新一次(同稀有度换一张); 出现过的卡本局不会再出现。
// 所以「这一屏的卡和之前某一屏有重叠」= 同一屏(刷新/隐藏后重开), 全新的三张 = 新的一屏, 第几屏可以可靠地数出来;
// 只有从开局就看着(第一屏在开局 90 秒内出现)才算数得准, 中途打开程序的局不修正。等级给上限(第 N 屏要 3/7/11/15 级)。
//
// 分轮修正: 生成器从台服分轮数据算出每张卡第 1~4 屏相对它自己平均水平的偏差(augments[].stage), 和各屏选取占比(stageW)。
// 本英雄的估计已经混着各屏, 所以按占比重新居中: 修正 = stage[r] - Σ stageW[k]·stage[k]。
//
// 刷新(期望值): 每张还能刷的卡, 比较「现在就选最好的」和「刷这张, 之后继续按最优策略」的期望,
// 新卡按本英雄同稀有度、本局还没出现过的卡的估计值等概率抽(没有估计的按英雄平均)。推荐卡也可能值得刷(兜底卡够好时)。
// 这是「模拟评分」意义上的最优, 不是实战胜率保证; 只提示收益 ≥0.2 个点的。
package main

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

// augScreens 本局见过的每一屏(卡 id 集合)
var augScreens struct {
	sync.Mutex
	game     int64
	screens  []map[string]bool
	seen     map[string]bool
	reliable bool // 从开局就看着(第一屏在开局 90 秒内出现)
	// 和之前每屏都不重叠、但等级还不够出新一屏的卡: 可能是三张都刷了(属于上一屏), 也可能是等级接口晚了一秒(新一屏)。
	// 先放这里不算; 等级跟上了就算新的一屏, 超过 3 秒还没跟上就并进上一屏
	pend   map[string]bool
	pendAt time.Time
}

// noteScreen 记下这一屏的卡, 返回这是第几屏(1 起; 0 = 不确定)
func noteScreen(ids []string) int {
	game, gt, lvl := session.RoundContext()
	augScreens.Lock()
	defer augScreens.Unlock()
	if augScreens.game != game || augScreens.seen == nil {
		augScreens.game, augScreens.screens, augScreens.seen, augScreens.reliable = game, nil, map[string]bool{}, false
		augScreens.pend = nil
	}
	for _, id := range ids {
		augScreens.seen[id] = true // 不管算第几屏, 出现过的卡本局都不会再出现(刷新池子要扣掉)
	}
	idx := -1
	for i, s := range augScreens.screens {
		for _, id := range ids {
			if s[id] {
				idx = i
				break
			}
		}
		if idx >= 0 {
			break
		}
	}
	room := lvl <= 0 || len(augScreens.screens) < roundsUnlocked(lvl)
	if idx < 0 {
		inPend := false
		for _, id := range ids {
			inPend = inPend || augScreens.pend[id]
		}
		switch {
		case len(augScreens.screens) == 0 || room: // 新的一屏(连带之前暂放的)
			if len(augScreens.screens) == 0 {
				// 开局 90 秒内, 或局内接口稍晚起来但等级仍在 6 级以内(第 2 屏 7 级还没解锁)都算可靠第 1 屏
				augScreens.reliable = (gt > 0 && gt <= 90) || (gt > 0 && gt <= 180 && lvl > 0 && lvl <= 6)
			}
			scr := map[string]bool{}
			if inPend {
				for id := range augScreens.pend {
					scr[id] = true
				}
			}
			augScreens.pend = nil
			augScreens.screens = append(augScreens.screens, scr)
			idx = len(augScreens.screens) - 1
		case inPend && time.Since(augScreens.pendAt) > 3*time.Second: // 等级一直没跟上: 是上一屏刷出来的
			idx = len(augScreens.screens) - 1
			for id := range augScreens.pend {
				augScreens.screens[idx][id] = true
			}
			augScreens.pend = nil
		default: // 先暂放, 这次不修正
			if !inPend {
				augScreens.pend, augScreens.pendAt = map[string]bool{}, time.Now()
			}
			for _, id := range ids {
				augScreens.pend[id] = true
			}
			return 0
		}
	}
	for _, id := range ids {
		augScreens.screens[idx][id] = true
	}
	r := idx + 1
	maxR := 4
	if b := headlinerNow(); b == "Worlds" || b == "KDA" {
		maxR = 5
	}
	if !augScreens.reliable || r > maxR || (lvl > 0 && r > roundsUnlocked(lvl)) {
		return 0
	}
	return min(r, 4) // 超级粉丝 21 级 / K/DA 集齐 4 小卡的第 5 屏分轮修正按第 4 屏算, 且首帧稳定不跳变
}

func roundsUnlocked(level int) int {
	n := 0
	for _, l := range []int{3, 7, 11, 15} {
		if level >= l {
			n++
		}
	}
	switch headlinerNow() {
	case "Worlds":
		if level >= 21 {
			n++
		}
	case "KDA":
		if level >= 3 { // K/DA 集齐 4 张小卡可额外触发一屏, 允许超出当前等级常规上限 1 屏
			n++
		}
	}
	return n
}

// currentAugRound 返回本局当前可靠的第几屏(1..4; 不可靠或未开始返回 0), 供心之钢贴纸按轮次微调用
func currentAugRound() int {
	game := session.GameID()
	augScreens.Lock()
	defer augScreens.Unlock()
	if game == 0 || augScreens.game != game || !augScreens.reliable || len(augScreens.screens) == 0 {
		return 0
	}
	return min(len(augScreens.screens), 4)
}

// seenAugs 本局出现过的卡(刷新时不会再抽到)
func seenAugs() map[string]bool {
	augScreens.Lock()
	defer augScreens.Unlock()
	out := map[string]bool{}
	for k := range augScreens.seen {
		out[k] = true
	}
	return out
}

// screenCards 本局每一屏见过的卡(按屏的顺序)、第几屏是否数得准、见过的全部卡(计分板认已选用)
func screenCards() (screens [][]string, reliable bool, seen []string) {
	game := session.GameID()
	augScreens.Lock()
	defer augScreens.Unlock()
	if augScreens.game != game {
		return nil, false, nil
	}
	for _, s := range augScreens.screens {
		var ids []string
		for id := range s {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		screens = append(screens, ids)
	}
	for id := range augScreens.seen {
		seen = append(seen, id)
	}
	sort.Strings(seen)
	return screens, augScreens.reliable, seen
}

// stageAdj 第 r 屏的分轮修正(已按各屏选取占比重新居中); r=0 或没有数据返回 0
func stageAdj(a *dbAug, r int) float64 {
	if a == nil || a.Stage == nil || a.StageW == nil || r < 1 || r > 4 {
		return 0
	}
	var mean, w float64
	for k := 0; k < 4; k++ {
		mean += a.StageW[k] * a.Stage[k]
		w += a.StageW[k]
	}
	if w > 0 {
		mean /= w
	}
	return a.Stage[r-1] - mean
}

// ---------- 刷新的期望值 ----------

// rerollPool 本英雄某稀有度、本局还没出现过的卡的估计值(第 r 屏修正后)
func rerollPool(c *dbChamp, rarity string, r int, seen map[string]bool, adj func(id string) float64) []float64 {
	db := curDB()
	if db == nil || c == nil || c.ABase <= 0 {
		return nil
	}
	var out []float64
	for id, a := range db.Augments {
		if a.Rarity != rarity || seen[id] || strings.HasPrefix(id, "7") { // 7xxx 是任务奖励类, 不会出现在三选一
			continue
		}
		v := c.ABase
		if e, ok := c.AEst[id]; ok {
			v = e[0]
		} else if _, ok := c.Aug[id]; !ok && a.Src != "cdragon" {
			continue // 这个英雄既没数据也没档位: 多半不在它的卡池里
		}
		if adj != nil {
			v += adj(id) // 情境修正(和已选凑组合、吃不到收益), 和三选一的 V 一致
		}
		out = append(out, v+stageAdj(a, r))
	}
	sort.Float64s(out)
	return out
}

// rerollEV 每张卡「现在刷它(之后按最优继续)」比「现在直接选最好的」多出来的期望(没法刷的为 0)。
// up != nil: 这一屏的下一次刷新从 up 抽(命令行乐队: 每屏第一次刷新升一档稀有度), 之后的刷新从 pool 抽
func rerollEV(vals []float64, canReroll []bool, pool, up []float64) []float64 {
	return rerollEVSlots(vals, canReroll, pool, up, nil)
}

// rerollEVSlots 同 rerollEV, bonus[i] = 跟着卡位走的加成(心之钢贴纸刷新后还在原卡位上, 刷出来的新卡也带着)
func rerollEVSlots(vals []float64, canReroll []bool, pool, up, bonus []float64) []float64 {
	gain := make([]float64, len(vals))
	if len(pool) < 5 { // 同稀有度的卡池正常有几十张; 不到 5 张说明目录/数据不全(新版本刚出等), 估不准就不建议
		return gain
	}
	if len(up) < 5 {
		up = nil
	}
	stop := maxf(vals)
	for i := range vals {
		if !canReroll[i] {
			continue
		}
		gain[i] = evReroll(vals, canReroll, i, pool, up, bonus) - stop
	}
	return gain
}

// evReroll 刷第 i 张后的期望(之后继续最优); 新卡从 up(有的话, 只用一次)或 pool 等概率抽(近似: 不扣除已抽到的)
func evReroll(vals []float64, can []bool, i int, pool, up, bonus []float64) float64 {
	v := append([]float64(nil), vals...)
	c := append([]bool(nil), can...)
	c[i] = false
	draw := pool
	if up != nil {
		draw = up
	}
	b := 0.0
	if i < len(bonus) {
		b = bonus[i]
	}
	var sum float64
	for _, x := range draw {
		v[i] = x + b
		sum += evBest(v, c, pool, nil, bonus)
	}
	return sum / float64(len(draw))
}

// evBest 当前状态下的最优期望: 直接选最好的, 或刷某张能刷的(取期望最高)
func evBest(vals []float64, can []bool, pool, up, bonus []float64) float64 {
	best := maxf(vals)
	for i := range vals {
		if can[i] {
			if e := evReroll(vals, can, i, pool, up, bonus); e > best {
				best = e
			}
		}
	}
	return best
}

// nextRarity 高一档稀有度(棱彩已经最高)
func nextRarity(r string) string {
	switch r {
	case "silver":
		return "gold"
	case "gold":
		return "prismatic"
	}
	return r
}

func maxf(v []float64) float64 {
	m := math.Inf(-1)
	for _, x := range v {
		m = math.Max(m, x)
	}
	return m
}

// rerollCache 期望值算一次要几十毫秒(三层展开), 按 卡+可刷状态 缓存
var rerollCache struct {
	sync.Mutex
	sig  string
	gain []float64
	upOK bool // 最近一次算进了命令行乐队的升档(卡池够)
}
