package main

import (
	"sort"
	"testing"
)

// 社区组合进统一估值: 2~3 卡真组合凑齐加 2 个点; >=4 卡大主题合集折减封顶 +1.2 个点; 推荐始终 = argmax(V)
func TestAugCombo(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	ids := make([]int, 0, len(db.Champions))
	for _, c := range db.Champions {
		ids = append(ids, c.ID)
	}
	sort.Ints(ids)
	findCombo := func(minLen, maxLen int) (*dbChamp, dbCombo) {
		for _, cid := range ids {
			c := champByID(cid)
			for _, x := range c.Combos {
				if s, _ := comboStrength(x.Tags, len(x.Augs) > 1); s >= 2 && len(x.Augs) >= minLen && len(x.Augs) <= maxLen {
					return c, x
				}
			}
		}
		return nil, dbCombo{}
	}
	champ, cb := findCombo(2, 3)
	if champ == nil {
		t.Skip("库里没有 2~3 卡组合")
	}
	pickedL, card := cb.Augs[:len(cb.Augs)-1], cb.Augs[len(cb.Augs)-1]
	inCombo := map[string]bool{}
	for _, a := range cb.Augs {
		inCombo[a] = true
	}
	var pool []string
	for id := range champ.AEst {
		if !inCombo[id] {
			pool = append(pool, id)
		}
	}
	sort.Strings(pool)
	mk := func(id string, est float64) augChoice {
		c := augChoiceOf(id, champ.ID)
		c.Est, c.SD = est, 0.01
		return c
	}
	ctx := augCtx{champ: champ, picked: pickedL, owned: map[string]bool{}, plan: map[string]bool{}}
	run := func(gap float64, picked []string) (thinkResult, []augChoice) {
		ctx.picked = picked
		cs := []augChoice{mk(pool[0], 0.55), mk(card, 0.55-gap), mk(pool[1], 0.50)}
		return augThink(cs, ctx, nil, nil), cs
	}
	r, _ := run(0.015, pickedL)
	r0, _ := run(0.015, nil)
	if d := r.AdjParts[1].Combo - r0.AdjParts[1].Combo; d < 0.0199 {
		t.Errorf("%s: 2~3 卡组合凑齐应加 2 个点, 实际 %.4f", champ.Title, d)
	}
	for _, gap := range []float64{0.005, 0.015, 0.025, 0.04} {
		r, cs := run(gap, pickedL)
		best := 0
		for i := range cs {
			if r.V[i] > r.V[best] {
				best = i
			}
		}
		if r.Best != best {
			t.Errorf("差 %.1f 个点: 推荐 %d, 估值最高的是 %d (V=%v)", gap*100, r.Best, best, r.V)
		}
		if r.Best == 1 && r.SwitchBy != "combo" {
			t.Errorf("因组合改推时原因应为 combo, 得到 %q", r.SwitchBy)
		}
		t.Logf("%s 差 %.1f 个点: 推荐 %s, V=%v", champ.Title, gap*100, cs[r.Best].Name, r.V)
	}
	if len(r.Combo) != 3 || r.Combo[1] != "组合" {
		t.Errorf("组合卡没打标记: %v", r.Combo)
	}
	if r0.SwitchBy == "combo" {
		t.Errorf("没有已选也按组合改推了")
	}

	// >=4 卡大主题合集: 凑满封顶 +1.2pp, 沾 1 张 +0.6pp, 防止大主题合集过度压过数据
	if bigChamp, bigCB := findCombo(4, 20); bigChamp != nil {
		bCard := bigCB.Augs[len(bigCB.Augs)-1]
		bFull := augThink([]augChoice{mk(pool[0], 0.55), augChoiceOf(bCard, bigChamp.ID), mk(pool[1], 0.50)},
			augCtx{champ: bigChamp, picked: bigCB.Augs[:2], owned: map[string]bool{}, plan: map[string]bool{}}, nil, nil)
		if bFull.AdjParts[1].Combo > 0.0121 || bFull.AdjParts[1].Combo < 0.0119 {
			t.Errorf("%s(%d 卡合集): 凑 2 张应封顶 +1.2pp, 实际 %.4f", bigChamp.Title, len(bigCB.Augs), bFull.AdjParts[1].Combo)
		}
		bPart := augThink([]augChoice{mk(pool[0], 0.55), augChoiceOf(bCard, bigChamp.ID), mk(pool[1], 0.50)},
			augCtx{champ: bigChamp, picked: bigCB.Augs[:1], owned: map[string]bool{}, plan: map[string]bool{}}, nil, nil)
		if bPart.AdjParts[1].Combo > 0.0061 || bPart.AdjParts[1].Combo < 0.0059 {
			t.Errorf("%s(%d 卡合集): 沾 1 张应为 +0.6pp, 实际 %.4f", bigChamp.Title, len(bigCB.Augs), bPart.AdjParts[1].Combo)
		}
	}
}
