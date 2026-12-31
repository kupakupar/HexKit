// augmodel.go — 海克斯估计胜率(GenVersion 6 起): aramgg + arammeta 按精度合并, iesdev 档位作先验
//
// 只在「相对英雄均值的加成」空间里合并, 最后加英雄基准(全部用概率单位, 不是百分点):
//
//	x_s   = 来源 s 的胜率 - 来源 s 的英雄均值(同一来源同一批记录按局数加权)
//	t     = tierOff[iesdev 本英雄档位](两来源合并拟合; 没有档位的 = tierOff[0])
//	w_s   = 1 / (p(1-p)/n_s + δ²_s)        δ²_s: 这条数据不是当前版本时的额外失配(当前版本 = 0)
//	lift  = t + Σ w_s (x_s - t) / (1/τ² + Σ w_s)
//	sd    = sqrt(1 / (1/τ² + Σ w_s))       只是固定参数下的条件误差, 不含地区迁移、模型失配
//	est   = 英雄基准 + lift                英雄基准 = 国服海克斯英雄胜率(cnwr, 面板上那个); 没有就用来源均值
//
// τ²(先验之外、两来源共有的真实差异) = 两来源都是当前版本的共有条目的残差协方差;
// δ²(过时版本的额外失配) = 过时那一侧的残差方差 - 噪声 - 协方差。都有上下限, 条目不够就用默认值(2026-10-17 实测)。
// 检验(2026-10-17, 见 TASK.md 3h): 合并比只用 aramgg 的去噪误差小约 12%; 选卡上差别很小(+0.03pp)。
package dbgen

import (
	"fmt"
	"log"
	"math"
	"sort"
	"strconv"
	"strings"
)

const (
	augTau2Default  = 2.2e-4
	augTau2Min      = 1.5e-4
	augTau2Max      = 3.5e-4
	augStaleDefault = 0.84e-4
	augStaleMin     = 0.3e-4
	augStaleMax     = 3e-4
)

type augObs struct {
	x, n, wr float64
	stale    bool
	gap      int // PatchGap(数据版本, 当前版本): 0=当前版本, 1=上个版本, >=2或<0=更早/跨赛季
}

func (o augObs) noise() float64 { return math.Max(o.wr*(1-o.wr), 0.16) / o.n }

// patchMinor "16.20.1" → "16.20"
func patchMinor(v string) string {
	p := strings.Split(v, ".")
	if len(p) >= 2 {
		return p[0] + "." + p[1]
	}
	return v
}

// fitAugEstimates 写每个英雄的 AEst / ABase 和库级的 AugModel
func fitAugEstimates(db *outDB, amPatch string) {
	cur := patchMinor(db.DDragon)
	type ent struct {
		c    *outChamp
		aid  string
		tier int
		g, m *augObs
	}
	var ents []*ent
	for _, c := range db.Champions {
		byA := map[string]*ent{}
		get := func(aid string) *ent {
			if e := byA[aid]; e != nil {
				return e
			}
			e := &ent{c: c, aid: aid, tier: c.Aug[aid]}
			byA[aid] = e
			ents = append(ents, e)
			return e
		}
		if c.AMean > 0 {
			for aid, w := range c.AWR {
				p := c.AWRPatch
				if v, ok := c.AWRMinor[aid]; ok {
					p = v
				}
				gap := PatchGap(p, cur)
				stale := p != cur && PatchGap(cur, p) <= 0
				get(aid).g = &augObs{x: w[0] - c.AMean, n: w[1], wr: w[0], stale: stale, gap: gap}
			}
		}
		if c.MMean > 0 {
			mGap := PatchGap(amPatch, cur)
			stale := (amPatch != cur && PatchGap(cur, amPatch) <= 0) || c.MPrevMix > 0.05
			if stale && mGap == 0 {
				mGap = 1
			}
			for aid, w := range c.MWR {
				get(aid).m = &augObs{x: w[0] - c.MMean, n: w[1], wr: w[0], stale: stale, gap: mGap}
			}
		}
		for aid := range c.Aug {
			get(aid)
		}
	}
	// 1) 档位先验: 当前版本的数据按精度合并拟合(太少就连过时的也用)
	fitOff := func(useStale bool) (map[int]float64, int) {
		type acc struct {
			sw, swx float64
			n       int
		}
		a := map[int]*acc{}
		n := 0
		for _, e := range ents {
			if e.tier <= 0 { // 无 iesdev 档位不拟合: 先验固定为 0(英雄平均水平), 防止少数缺档位卡毒化全局先验
				continue
			}
			for _, o := range []*augObs{e.g, e.m} {
				if o == nil || (o.stale && !useStale) {
					continue
				}
				w := 1 / (o.noise() + augTau2Default)
				if a[e.tier] == nil {
					a[e.tier] = &acc{}
				}
				a[e.tier].sw += w
				a[e.tier].swx += w * o.x
				a[e.tier].n++
				n++
			}
		}
		off := map[int]float64{}
		for t, v := range a {
			if v.n >= 200 { // 条目太少的档(多是「没有档位」)不拟合, 先验就是英雄平均水平
				off[t] = v.swx / v.sw
			}
		}
		return off, n
	}
	off, nOff := fitOff(false)
	if nOff < 3000 {
		off, nOff = fitOff(true)
	}
	t := func(e *ent) float64 { return off[e.tier] }
	// 2) τ²: 两来源都是当前版本的共有条目的残差协方差; δ²: 过时一侧的残差方差 - 噪声 - 协方差
	covOf := func(sel func(e *ent) bool) (cov, sigG, sigM float64, n int) {
		var rs [][4]float64
		for _, e := range ents {
			if e.g != nil && e.m != nil && e.g.n >= 255 && e.m.n >= 300 && sel(e) {
				rs = append(rs, [4]float64{e.g.x - t(e), e.m.x - t(e), e.g.noise(), e.m.noise()})
			}
		}
		n = len(rs)
		if n == 0 {
			return
		}
		var ma, mb float64
		for _, r := range rs {
			ma += r[0]
			mb += r[1]
		}
		ma, mb = ma/float64(n), mb/float64(n)
		for _, r := range rs {
			cov += (r[0] - ma) * (r[1] - mb)
			sigG += (r[0]-ma)*(r[0]-ma) - r[2]
			sigM += (r[1]-mb)*(r[1]-mb) - r[3]
		}
		return cov / float64(n), sigG / float64(n), sigM / float64(n), n
	}
	clamp := func(v, lo, hi float64) float64 { return math.Max(lo, math.Min(hi, v)) }
	tau2, tauNote := augTau2Default, "默认"
	cov, sg, sm, nCur := covOf(func(e *ent) bool { return !e.g.stale && !e.m.stale })
	if nCur >= 2000 {
		tau2, tauNote = clamp(cov, augTau2Min, augTau2Max), fmt.Sprintf("共有当前版本条目 %d 条的残差协方差 %.2fe-4", nCur, cov*1e4)
	}
	rho := 0.0
	if sg > 0 && sm > 0 {
		rho = cov / math.Sqrt(sg*sm)
	}
	stale, staleNote := augStaleDefault, "默认"
	// 两个方向分开估(aramgg 过时/台服当前, 和反过来), 用和 covOf 相同的筛选; 够数的按条目数加权平均
	var dSum, dN float64
	var dParts []string
	for _, dir := range []struct {
		name    string
		gStale  bool
		pickSig func(sg, sm float64) float64
	}{{"aramgg 过时", true, func(sg, sm float64) float64 { return sg }}, {"台服过时", false, func(sg, sm float64) float64 { return sm }}} {
		c2, sg2, sm2, n2 := covOf(func(e *ent) bool {
			if e.g.stale != dir.gStale || e.m.stale == dir.gStale {
				return false
			}
			if dir.gStale {
				return e.g.gap == 1
			}
			return e.m.gap == 1
		})
		if n2 >= 500 {
			d := dir.pickSig(sg2, sm2) - c2
			dSum += d * float64(n2)
			dN += float64(n2)
			dParts = append(dParts, fmt.Sprintf("%s %d 条 %.2fe-4", dir.name, n2, d*1e4))
		}
	}
	if dN > 0 {
		stale, staleNote = clamp(dSum/dN, augStaleMin, augStaleMax), "一侧过时的共有条目: "+strings.Join(dParts, ", ")
	}
	// 3) 每条的后验
	nEst, nBoth, nTierOnly := 0, 0, 0
	for _, e := range ents {
		c := e.c
		base, src := c.CNWR, "cnwr"
		if base <= 0 {
			base, src = c.AMean, "aramgg"
		}
		if base <= 0 {
			base, src = c.MMean, "arammeta"
		}
		if base <= 0 || db.Augments[e.aid] == nil {
			continue
		}
		if e.g == nil && e.m == nil && e.tier == 0 {
			continue
		}
		pr := t(e)
		num, den := 0.0, 1/tau2
		for _, o := range []*augObs{e.g, e.m} {
			if o == nil {
				continue
			}
			d2 := 0.0
			if o.stale {
				mult := 1.0
				if o.gap < 0 || o.gap >= 2 {
					mult = 4.0 // 间隔 >=2 个版本或跨赛季: 大幅降权
				}
				if a := db.Augments[e.aid]; a != nil && a.Changed == cur {
					mult = math.Max(mult, 4.0) // 这个版本改过描述(数值/机制变了): 旧版本数据更不可信
				}
				d2 = mult * stale
			}
			w := 1 / (o.noise() + d2)
			num += w * (o.x - pr)
			den += w
		}
		est := math.Max(0.01, math.Min(0.99, base+pr+num/den))
		if c.AEst == nil {
			c.AEst = map[string][2]float64{}
		}
		c.AEst[e.aid] = [2]float64{r4(est), r4(math.Sqrt(1 / den))}
		c.ABase, c.ABaseSrc = r4(base), src
		nEst++
		switch {
		case e.g != nil && e.m != nil:
			nBoth++
		case e.g == nil && e.m == nil:
			nTierOnly++
		}
	}
	m := &outAugModel{Patch: cur, Tau2: r6(tau2), Stale: r6(stale), TierOff: map[string]float64{}, Rho: r4(rho), NOverlap: nCur,
		Note: fmt.Sprintf("τ² %s; δ²(过时版本) %s", tauNote, staleNote)}
	var ks []int
	for k := range off {
		ks = append(ks, k)
	}
	sort.Ints(ks)
	var parts []string
	for _, k := range ks {
		m.TierOff[strconv.Itoa(k)] = r4(off[k])
		parts = append(parts, fmt.Sprintf("T%d %+.2f%%", k, off[k]*100))
	}
	db.AugModel = m
	// 运行时「先验 = 英雄基准 + 档位差」用同一套档位差
	db.AugTierOff = map[string]float64{}
	for k, v := range m.TierOff {
		if k != "0" {
			db.AugTierOff[k] = v
		}
	}
	log.Printf("海克斯估计: %d 条(两来源都有 %d, 只有档位 %d); 档位先验 %s; τ²=%.2fe-4 δ²=%.2fe-4; 共有条目去噪相关 %.3f; %s",
		nEst, nBoth, nTierOnly, strings.Join(parts, " "), tau2*1e4, stale*1e4, rho, m.Note)
}

func r6(x float64) float64 { return math.Round(x*1e6) / 1e6 }

// outAugModel 估计模型的参数(db_report、界面注脚用; 运行时不用它重算)
type outAugModel struct {
	Patch    string             `json:"patch"`    // 当前版本(Data Dragon), 不是这个版本的数据算「过时」
	TierOff  map[string]float64 `json:"tierOff"`  // 各 iesdev 档位的平均加成("0" = 没有档位)
	Tau2     float64            `json:"tau2"`     // 先验之外的真实差异方差
	Stale    float64            `json:"stale"`    // 过时版本数据的额外方差
	Rho      float64            `json:"rho"`      // 两来源共有当前版本条目的去噪相关(体检用)
	NOverlap int                `json:"nOverlap"` // 估 τ² 用的共有条目数
	Note     string             `json:"note"`
}
