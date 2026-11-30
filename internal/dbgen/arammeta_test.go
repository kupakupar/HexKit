package dbgen

import (
	"math"
	"math/rand"
	"os"
	"strconv"
	"testing"
	"time"
)

// 合成数据: 按上游发布函数(收缩 + Wilson 截限 + 四位小数)生成发布值, 英雄胜率也取四位小数 →
// fitArammetaK 要找回 K, amInvert 要把真实胜场包含在反推范围里; 截限的例子(实测 16.22 英雄 13 海克斯 1337)也要对
func TestArammetaInvert(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	const K = 259.0
	type row struct {
		q, g, b float64
		w       int
	}
	var rows []row
	var obs []amObs
	for i := 0; i < 4000; i++ {
		g := float64(15 + rng.Intn(4000))
		if i%3 == 0 {
			g = float64(15 + rng.Intn(300)) // 小样本多一些(截限多半在这里)
		}
		b := 0.45 + 0.12*rng.Float64()
		tr := b + rng.NormFloat64()*0.04
		w := 0
		for j := 0; j < int(g); j++ {
			if rng.Float64() < tr {
				w++
			}
		}
		v, _ := amPublish(float64(w), g, b, K)
		q, b4 := math.Round(v*1e4)/1e4, math.Round(b*1e4)/1e4
		rows = append(rows, row{q, g, b4, w})
		obs = append(obs, amObs{q, g, b4})
	}
	k, rate, second, n, ok := fitArammetaK(obs)
	t.Logf("K=%.2f 复现率 %.4f 别处最高 %.3f(拟合 %d 条)", k, rate, second, n)
	if !ok || math.Abs(k-K) > 0.5 || rate < 0.99 || second > 0.6 {
		t.Errorf("K=%.2f 复现率 %.3f 别处 %.3f, 要 259 左右、≥99%%、只有一个峰", k, rate, second)
	}
	miss, clamped := 0, 0
	for _, r := range rows {
		lo, hi, ok := amInvert(r.q, r.g, r.b, K)
		if !ok || r.w < lo || r.w > hi {
			miss++
		}
		if _, cl := amPublish(float64(r.w), r.g, r.b, K); cl {
			clamped++
		}
	}
	t.Logf("反推不含真值 %d / %d, 其中截限 %d 条", miss, len(rows), clamped)
	if miss > len(rows)/100 || clamped < 20 {
		t.Errorf("反推不含真值 %d 条(截限 %d 条)", miss, clamped)
	}
	// 截限例子: 324 局 78 胜(24.07%), 英雄 52.73% → 收缩到 0.3646 超过 Wilson 上界 0.2902, 发布 0.2902; 线性反收缩会算成 10.4%
	v, cl := amPublish(78, 324, 0.5273, K)
	if !cl || math.Abs(v-0.2902) > 0.5e-4 {
		t.Errorf("截限例子发布值 %.5f 截限=%v", v, cl)
	}
	if lo, hi, ok := amInvert(0.2902, 324, 0.5273, K); !ok || lo > 78 || hi < 78 {
		t.Errorf("截限例子反推 %d~%d ok=%v, 要含 78", lo, hi, ok)
	}
	// 截限分支的可行范围要找全(GPT r17): 10 万局 1 胜发布 0.0001, 能复现的是 1~7 胜
	if lo, hi, ok := amInvert(0.0001, 100000, 0.5, K); !ok || lo != 1 || hi != 7 {
		t.Errorf("大样本截限反推 %d~%d ok=%v, 要 1~7", lo, hi, ok)
	}
	// 局数、英雄胜率都一样的数据: 整数格点能凑出别的 K 也全部复现 → 必须报出第二个峰(GPT r17 的反例)
	var flat []amObs
	for i := 0; i < 240; i++ {
		v, _ := amPublish(float64(50+2*(i%6)), 100, 0.5, K)
		flat = append(flat, amObs{math.Round(v*1e4) / 1e4, 100, 0.5})
	}
	if k, rate, second, _, ok := fitArammetaK(flat); ok && second <= 0.6 {
		t.Errorf("单一数据只报了一个峰: K=%.2f 复现 %.3f 别处 %.3f", k, rate, second)
	}
	if _, _, _, _, ok := fitArammetaK(flat[:100]); ok {
		t.Error("不到 200 条不该拟合")
	}
}

// HEXKIT_AMLIVE=1 go test -run TestArammetaLive ./internal/dbgen/ —— 拉 arammeta 当前全部英雄, 看还原用了多少条、K、分轮修正
func TestArammetaLive(t *testing.T) {
	if os.Getenv("HEXKIT_AMLIVE") == "" {
		t.Skip("设 HEXKIT_AMLIVE=1")
	}
	g := newGenerator(Options{Cache: t.TempDir(), Light: time.Hour, Heavy: time.Hour})
	g.arammetaInit()
	if g.am.off != "" {
		t.Fatal(g.am.off)
	}
	var tl struct {
		Augs map[string]struct{} `json:"augs"`
	}
	if err := g.fetchJSON(arammetaBase+"tier-list.json", &tl); err != nil {
		t.Fatal(err)
	}
	enabled := map[string]bool{}
	db := &outDB{Augments: map[string]*outAug{}, Champions: map[string]*outChamp{}}
	for id := range tl.Augs {
		enabled[id] = true
		db.Augments[id] = &outAug{}
	}
	fails := 0
	for id := range g.am.tl.Champs {
		c := &outChamp{}
		db.Champions[id] = c
		if err := g.buildArammetaChamp(c, id, enabled); err != nil {
			fails++
			t.Logf("%s: %v", id, err)
		}
	}
	g.finishArammeta(db)
	nC, nE := 0, 0
	for _, c := range db.Champions {
		if len(c.MWR) > 0 {
			nC++
			nE += len(c.MWR)
		}
	}
	t.Logf("版本 %s; 失败 %d; %s", g.am.patch, fails, g.am.note)
	t.Logf("有数据的英雄 %d, 条目 %d", nC, nE)
	t.Logf("分轮修正: %s", g.finishStage(db, false))
	big := 0
	for aid, a := range db.Augments {
		if a.Stage != nil {
			for _, s := range a.Stage {
				if math.Abs(s) >= 0.015 {
					big++
					t.Logf("  %s 分轮 %v 占比 %v", aid+"("+strconv.Itoa(len(aid))+")", *a.Stage, *a.StageW)
					break
				}
			}
		}
	}
	if nC < 150 {
		t.Errorf("有数据的英雄只有 %d", nC)
	}
}
