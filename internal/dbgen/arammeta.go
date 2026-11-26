// arammeta.go — 台服海克斯大乱斗每英雄海克斯胜率(arammeta.com, 公开静态 JSON, robots 允许, 每天更新)
//
// 数据: https://arammeta.com/api/tier-list.json            英雄 wr/rawWr/g/prevMix、patch_prefix、detailVersion
//
//	https://arammeta.com/api/champions/<id>.json?v=<detailVersion>
//	  poolAugments [{id, g, wr}]  本英雄全部海克斯(g≥15); wr 是发布值(见下)
//	  top/bot{kSilver,kGold,kPrismatic}[{id, g, wr, slots:[{g, wr, rawWr, prev}]×4}]  前 4 个选取位置各自的原始胜率
//
// 发布值怎么算的(上游开源 Lanternko/ARAM-Mayhem-Database, 2026-11-13 核对 287f2fb 的 tierlist_engine/tierlist_render):
//
//	wr = round4(clamp((b·K + W)/(K + g), Wilson95(W, g)))
//	W = 胜场(整数); b = 英雄原始胜率(tier-list 的 rawWr, 不是收缩过的 wr); K = 上游每次生成按 beta-binomial 极大似然拟合的先验强度
//	截限: 收缩后落在原始胜率 95% Wilson 区间外时取区间端点(小样本、偏离英雄均值大的条目), 这时线性反收缩会错几十个点
//
// 还原(fitArammetaK + amInvert): 扫 K, 每条找能精确复现发布值的整数 W(含截限分支); 对的 K 下几乎每条都找得到, K 偏 0.5 就明显掉
// (16.22: K=259.0 复现 99.7%, 258.5 / 260 分别 98% / 83%)。每条取复现得了的 W 的中点 → 原始胜率, 就是这 g 局的样本胜率,
// 合并时按局数算精度没问题。核对: 分轮局数之和等于总局数、没混上个版本的条目胜场已知(16.22 有 68 条), 反推 67 条正好是真值。
// 以前(到 16.21)用分轮汇总 + 线性反收缩: 4.0 起分轮只列前 4 个选取位置(K/DA 多一屏不列), 分轮之和很少等于总局数, 一半条目的分轮
// 还混了上个版本的局(prev), 拟合不出 K, 台服数据几乎全丢(11-12 服务器: 88 个英雄 128 条)。
//
// 地区是台服, 口径(选了这张的对局的胜率)和 aramgg 相同; 16.20 两者按档位先验校正后的残差去噪相关 0.994,
// 所以两边按精度合并(见 augmodel.go)。
package dbgen

import (
	"fmt"
	"log"
	"math"
	"net/url"
	"strconv"
	"time"
)

const arammetaBase = "https://arammeta.com/api/"

type amTierList struct {
	Champs map[string]struct {
		WR      float64 `json:"wr"`
		RawWR   float64 `json:"rawWr"`
		G       float64 `json:"g"`
		PrevMix float64 `json:"prevMix"`
	} `json:"champs"`
	Patch         string `json:"patch_prefix"`
	DetailBase    string `json:"detailBase"`
	DetailVersion string `json:"detailVersion"`
}

type amEntry struct {
	ID    int     `json:"id"`
	G     float64 `json:"g"`
	WR    float64 `json:"wr"`
	Slots []*struct {
		G     float64  `json:"g"`
		RawWR *float64 `json:"rawWr"` // 缺失和 0 要分开
		Prev  *float64 `json:"prev"`  // 这一轮混进上个版本的比例(本版本样本少时才有; 这时 g 是折算局数)
	} `json:"slots"`
}

type amChamp struct {
	Pool []amEntry            `json:"poolAugments"`
	Top  map[string][]amEntry `json:"top"`
	Bot  map[string][]amEntry `json:"bot"`
}

// amRaw 一个英雄从 arammeta 读到的东西(还原前)
type amRaw struct {
	id      string
	c       *outChamp
	b       float64 // 英雄原始胜率(收缩锚点)
	prevMix float64
	pool    map[string]amEntry
	known   map[string]int // 分轮之和等于总局数、没混上个版本: 胜场已知(核对还原用)
}

// amState 一次生成里 arammeta 的状态(buildChampions 逐个英雄收集, finishArammeta 统一还原)
var amState struct {
	tl    *amTierList
	off   string // 不可用的原因
	patch string // 统计版本(patch_prefix)
	start time.Time
	spent time.Duration // 花在这个来源请求上的时间(和别的来源交错进行, 不能按总时长算)
	fails int           // 连续失败次数
	raws  []*amRaw
	note  string // 还原自检结论(db_report)
	// 选取轮次(第几屏)统计: 海克斯 → 每轮 [Σ局数×(该轮胜率 - 这几轮合计胜率), Σ局数]; 跨英雄合并, 见 finishStage
	stage map[string]*[4][2]float64
}

func arammetaInit() {
	amState.tl, amState.off, amState.raws, amState.note, amState.patch = nil, "", nil, "", ""
	amState.stage = map[string]*[4][2]float64{}
	amState.start, amState.spent, amState.fails = time.Now(), 0, 0
	var tl amTierList
	if err := fetchJSON(arammetaBase+"tier-list.json", &tl); err != nil {
		amState.off = "tier-list 下载失败: " + err.Error()
		return
	}
	if len(tl.Champs) < 100 || tl.DetailVersion == "" || tl.Patch == "" {
		amState.off = fmt.Sprintf("tier-list 结构变了(英雄 %d, detailVersion %q, patch %q)", len(tl.Champs), tl.DetailVersion, tl.Patch)
		return
	}
	if tl.DetailBase != "api/champions" {
		amState.off = "detailBase 变了: " + tl.DetailBase
		return
	}
	amState.tl, amState.patch = &tl, tl.Patch
}

// buildArammetaChamp 下载一个英雄的海克斯统计(还原放到 finishArammeta, 要先用全体数据拟合 K)
func buildArammetaChamp(c *outChamp, id string, enabled map[string]bool) error {
	tl := amState.tl
	if tl == nil {
		return fmt.Errorf("arammeta 不可用")
	}
	tc, ok := tl.Champs[id]
	if !ok || !(tc.WR > 0.2 && tc.WR < 0.8) || !(tc.RawWR > 0.2 && tc.RawWR < 0.8) {
		return fmt.Errorf("没有这个英雄")
	}
	if amState.spent > arammetaBudget || amState.fails >= 5 {
		amState.tl = nil // 可选来源不能拖住整次生成: 已收集的照常还原
		amState.off = fmt.Sprintf("超过时间预算或连续失败(请求用时 %s, 连续失败 %d), 后面的英雄不再请求", amState.spent.Round(time.Second), amState.fails)
		return fmt.Errorf("%s", amState.off)
	}
	u := arammetaBase + "champions/" + id + ".json?v=" + url.QueryEscape(tl.DetailVersion)
	var m amChamp
	t0 := time.Now()
	err := fetchJSON(u, &m)
	amState.spent += time.Since(t0)
	if err != nil {
		amState.fails++
		if err == errArammetaBlocked {
			amState.tl, amState.off = nil, "源站拒绝访问(429/403)" // 后面的英雄不再请求; 已收集的照常还原
		}
		return err
	}
	amState.fails = 0
	if len(m.Pool) == 0 {
		dropCache(u)
		return fmt.Errorf("没有 poolAugments")
	}
	r := &amRaw{id: id, c: c, b: tc.RawWR, prevMix: tc.PrevMix, pool: map[string]amEntry{}, known: map[string]int{}}
	for _, e := range m.Pool {
		aid := strconv.Itoa(e.ID)
		if enabled[aid] && e.G >= 1 && e.G == math.Trunc(e.G) && e.WR > 0 && e.WR < 1 && finite(e.G, e.WR) {
			r.pool[aid] = e
		}
	}
	done := map[string]bool{}
	for _, side := range []map[string][]amEntry{m.Top, m.Bot} {
		for _, lst := range side {
			for _, e := range lst {
				aid := strconv.Itoa(e.ID)
				pe, ok := r.pool[aid]
				if !ok || pe.G != e.G { // 和 poolAugments 不是同一窗口的不用
					continue
				}
				if done[aid] { // 卡池小时同一张卡会同时在 top 和 bot 里: 只算一次(分轮累计不能重复)
					continue
				}
				done[aid] = true
				var sg, sw, wins float64
				ok = true
				exactWins := true // 每轮 rawWr 四位小数, 局数 <1 万时才能唯一还原成整数胜场
				for _, s := range e.Slots {
					if s == nil || s.G == 0 {
						continue
					}
					if s.G < 0 || s.RawWR == nil || *s.RawWR < 0 || *s.RawWR > 1 || !finite(s.G, *s.RawWR) ||
						(s.Prev != nil && *s.Prev != 0) { // 混了上个版本的局: g 是折算局数, 不是本版本的原始值
						ok = false
						break
					}
					sg += s.G
					sw += s.G * *s.RawWR
					wins += math.Round(s.G * *s.RawWR)
					exactWins = exactWins && s.G < 1e4 && s.G == math.Trunc(s.G)
				}
				if !ok || sg <= 0 || sw <= 0 || sw >= sg { // 全胜/全败(小样本)不要
					continue
				}
				if sg == e.G && exactWins {
					r.known[aid] = int(wins)
				}
				// 第 k 个 slot = 第 k 个选取位置选到它的对局; 各轮相对这几轮合计的偏差(只比轮次之间, 不要求分轮之和等于总局数)
				if len(e.Slots) == 4 && sg >= 100 && sg <= e.G {
					st := amState.stage[aid]
					if st == nil {
						st = &[4][2]float64{}
						amState.stage[aid] = st
					}
					mean := sw / sg
					for k, s := range e.Slots {
						if s != nil && s.G > 0 && s.RawWR != nil {
							st[k][0] += s.G * (*s.RawWR - mean)
							st[k][1] += s.G
						}
					}
				}
			}
		}
	}
	amState.raws = append(amState.raws, r)
	return nil
}

// arammetaBudget 这个来源请求时间的预算(只算它自己的请求; 服务器上正常 5~6 分钟; 10-18 按总时长算时被 aramgg 官方接口的节流拖到 20 分钟只取了 129 个英雄)
const arammetaBudget = 20 * time.Minute

// amWilson 95% Wilson 区间(上游 raw_wilson_bounds, z=1.96)
func amWilson(w, n float64) (float64, float64) {
	const z = 1.96
	p := w / n
	den := 1 + z*z/n
	c := (p + z*z/(2*n)) / den
	h := z / den * math.Sqrt(p*(1-p)/n+z*z/(4*n*n))
	return math.Max(0, c-h), math.Min(1, c+h)
}

// amPublish 上游发布函数(取整之前): 收缩到英雄原始胜率 b, 再截到原始胜率的 Wilson 区间里
func amPublish(w, g, b, k float64) (float64, bool) {
	m := (b*k + w) / (k + g)
	lo, hi := amWilson(w, g)
	switch {
	case m < lo:
		return lo, true
	case m > hi:
		return hi, true
	}
	return m, false
}

// amInvert 能复现发布值 q 的胜场范围 [wLo, wHi](ok=false: 找不到)。发布函数随胜场单调不减(收缩值和 Wilson 两端都随 W 增),
// 所以可行的胜场是一段连续区间: 二分找第一个 ≥ q-tol 和最后一个 ≤ q+tol 的。
// 容差 = 四位小数取整 + 英雄胜率 b 也是四位小数(经收缩传过来最多 0.5e-4·K/(K+g))
func amInvert(q, g, b, k float64) (wLo, wHi int, ok bool) {
	tol := 0.5e-4 + 0.5e-4*k/(k+g) + 1e-9
	gi := int(g)
	pub := func(w int) float64 {
		v, _ := amPublish(float64(w), g, b, k)
		return v
	}
	first := func(pred func(int) bool) int { // 第一个满足 pred 的 w(pred 单调: 前面假后面真); 都不满足返回 gi+1
		a, z := 0, gi+1
		for a < z {
			mid := (a + z) / 2
			if pred(mid) {
				z = mid
			} else {
				a = mid + 1
			}
		}
		return a
	}
	wLo = first(func(w int) bool { return pub(w) >= q-tol })
	wHi = first(func(w int) bool { return pub(w) > q+tol }) - 1
	return wLo, wHi, wLo <= wHi
}

// amObs 一条发布值(拟合 K 用)
type amObs struct{ q, g, b float64 }

// fitArammetaK 扫先验强度 K(上游允许 5~5000, 每步 0.15%), 取能复现发布值的条目最多的那个, 再在附近每 0.05 细扫。
// 用 15~1500 局的条目(局数少的对 K 最敏感), 最多取 1500 条; 少于 200 条不拟合(ok=false)。
// second = 离最好的 K 超过 3% 的地方最高的复现率: 整数格点可能凑出另一个「也能复现」的 K(条目局数、英雄胜率都很单一时),
// 真实数据各条局数和英雄胜率五花八门, 只有真 K 附近复现率高(16.22: 259 处 100%, 别处最高 20%)
func fitArammetaK(obs []amObs) (k, rate, second float64, n int, ok bool) {
	var s []amObs
	for _, o := range obs {
		if o.g >= 15 && o.g <= 1500 {
			s = append(s, o)
		}
	}
	if step := len(s)/1500 + 1; step > 1 {
		var t []amObs
		for i := 0; i < len(s); i += step {
			t = append(t, s[i])
		}
		s = t
	}
	if n = len(s); n < 200 {
		return 0, 0, 0, n, false
	}
	rateAt := func(k float64) float64 {
		m := 0
		for _, o := range s {
			if _, _, ok := amInvert(o.q, o.g, o.b, k); ok {
				m++
			}
		}
		return float64(m) / float64(len(s))
	}
	type pt struct{ k, r float64 }
	var scan []pt
	for k := 5.0; k <= 5000*1.0015; k *= 1.0015 {
		scan = append(scan, pt{math.Min(k, 5000), rateAt(math.Min(k, 5000))})
	}
	k, rate = 0, -1
	for _, p := range scan {
		if p.r > rate {
			k, rate = p.k, p.r
		}
	}
	lo, hi := math.Max(5, k*0.997), math.Min(5000, k*1.003)
	for kk := math.Ceil(lo*20) / 20; kk <= hi; kk += 0.05 {
		if r := rateAt(kk); r > rate {
			k, rate = kk, r
		}
	}
	for _, p := range scan { // 按细扫后的 K 算「别处」
		if math.Abs(p.k-k) > 0.03*k && p.r > second {
			second = p.r
		}
	}
	return k, rate, second, n, true
}

// finishArammeta 拟合 K → 核对 → 逐条反推原始胜率(MWR) 和英雄均值(MMean)
func finishArammeta(db *outDB) {
	if len(amState.raws) == 0 {
		return
	}
	var obs []amObs
	for _, r := range amState.raws {
		for _, e := range r.pool {
			obs = append(obs, amObs{e.WR, e.G, r.b})
		}
	}
	K, fitRate, second, nFit, fitted := fitArammetaK(obs)
	nOK := 0
	if fitted {
		for _, o := range obs {
			if _, _, ok := amInvert(o.q, o.g, o.b, K); ok {
				nOK++
			}
		}
	}
	allRate := float64(nOK) / float64(len(obs))
	nKnown, nHit := 0, 0
	for _, r := range amState.raws {
		for aid, w := range r.known {
			e := r.pool[aid]
			nKnown++
			if lo, hi, ok := amInvert(e.WR, e.G, r.b, K); fitted && ok && lo <= w && w <= hi {
				nHit++
			}
		}
	}
	note := fmt.Sprintf("按发布函数反推: K=%.2f, 复现率 %.1f%%(拟合用的 %d 条 %.1f%%, 别处最高 %.1f%%); 胜场已知 %d 条, 反推对上 %d 条",
		K, allRate*100, nFit, fitRate*100, second*100, nKnown, nHit)
	miss := nKnown - nHit
	good := fitted && allRate >= 0.97 && second <= 0.6 && // 只有一个峰: 别处凑出来的 K 复现率要低得多
		(miss <= 1 || float64(miss) <= 0.1*float64(nKnown)) // 胜场已知的条目要对得上
	if !good {
		note += " → 不可信, 只用胜场已知的条目"
	}
	nInv, nClamp, nMiss, nWide := 0, 0, 0, 0
	for _, r := range amState.raws {
		c := r.c
		c.MWR = map[string][2]float64{}
		var sw, sg float64
		for aid, e := range r.pool {
			raw, ok := -1.0, false
			if w, known := r.known[aid]; known { // 胜场已知的直接用(不管反推)
				raw, ok = float64(w)/e.G, true
			} else if good {
				lo, hi, found := amInvert(e.WR, e.G, r.b, K)
				switch {
				case !found:
					nMiss++
				case float64(hi-lo) > 0.01*e.G: // 复现得了的胜场跨度超过 1 个点(截限分支两头都能对上之类): 不用
					nWide++
				default:
					raw, ok = float64(lo+hi)/2/e.G, true
					nInv++
					if _, cl := amPublish(float64(lo+hi)/2, e.G, r.b, K); cl {
						nClamp++
					}
				}
			}
			// 全胜/全败、30 局以下不当观测(和以前一样); 英雄均值用全部条目(没还原的用发布值, 权重小)
			if ok && !(raw > 0 && raw < 1 && e.G >= 30) {
				ok = false
			}
			v := e.WR
			if ok {
				v = raw
				c.MWR[aid] = [2]float64{r4(raw), e.G}
			}
			sw += v * e.G
			sg += e.G
		}
		if sg > 0 && len(c.MWR) > 0 {
			c.MMean = r4(sw / sg)
			c.MPrevMix = r4(r.prevMix)
		} else {
			c.MWR = nil
		}
	}
	if good {
		note += fmt.Sprintf("; 反推 %d 条(其中截限分支 %d), 复现不了 %d 条, 胜场跨度太大 %d 条", nInv, nClamp, nMiss, nWide)
	}
	amState.note = note
	log.Printf("arammeta: %s", amState.note)
}

// finishStage 每张海克斯各轮次(第 1~4 屏)相对它自己全轮平均的胜率偏差, 跨英雄合并 + 经验贝叶斯收缩,
// 写进 outAug.Stage / StageW(各轮次选取占比, 运行时按它重新居中, 避免和本英雄已混好各轮次的估计重复修正)。
// 2026-10-18 检验: 30 张卡 |z|>4(燃烧利息第 1 轮 +2.2 / 第 4 轮 -3.4); 一半英雄估、另一半验, 去噪误差降 67%。
// stale: arammeta 不是当前版本 → 偏差减半(机制大体不变, 但数值可能改了)
func finishStage(db *outDB, stale bool) string {
	if len(amState.stage) == 0 {
		return "没有分轮数据"
	}
	// 收缩强度: 各(海克斯, 轮次)偏差的平方均值 - 抽样方差均值 = 真实轮次效应方差
	var sq, nv float64
	n := 0
	for _, st := range amState.stage {
		for _, x := range st {
			if x[1] >= 300 {
				d := x[0] / x[1]
				sq += d * d
				nv += 0.25 / x[1]
				n++
			}
		}
	}
	if n < 50 {
		return fmt.Sprintf("分轮条目太少(%d)", n)
	}
	tau2 := math.Max(1e-6, (sq-nv)/float64(n))
	k := 1.0
	if stale {
		k = 0.5
	}
	nAug, nBig := 0, 0
	for aid, st := range amState.stage {
		a := db.Augments[aid]
		if a == nil {
			continue
		}
		var tot float64
		for _, x := range st {
			tot += x[1]
		}
		if tot < 1000 {
			continue
		}
		var s [4]float64
		var w [4]float64
		big := false
		for i, x := range st {
			w[i] = r4(x[1] / tot)
			if x[1] <= 0 {
				continue
			}
			d, v := x[0]/x[1], 0.25/x[1]
			s[i] = r4(k * d * tau2 / (tau2 + v))
			big = big || math.Abs(s[i]) >= 0.015
		}
		a.Stage, a.StageW, a.StageP, a.StageOld = &s, &w, amState.patch, stale // stale: 已经减过半, 以后沿用不再减
		nAug++
		if big {
			nBig++
		}
	}
	return fmt.Sprintf("%d 张卡有分轮偏差(其中 %d 张某一轮偏差 ≥1.5pp); 轮次效应方差 %.2fe-4, 过时版本减半=%v", nAug, nBig, tau2*1e4, stale)
}

// carryStage 这次没算出分轮修正的卡(新版本头几天每张卡要 ≥1000 局, 4.0 第三天只有 21 张够), 沿用上一份库里
// 统计版本最多早一个版本的: 同版本照搬; 上个版本的减半(机制大体不变、数值可能改了), 已经减过的不再减。返回沿用张数
func carryStage(db, old *outDB) int {
	if old == nil {
		return 0
	}
	cur := patchMinor(db.DDragon)
	def := ""
	if m := old.Meta["stage"]; m != nil {
		def = m.Patch
	}
	n := 0
	for id, a := range db.Augments {
		o := old.Augments[id]
		if a.Stage != nil || o == nil || o.Stage == nil {
			continue
		}
		src := o.StageP
		if src == "" { // 10-24 以前的库没有逐卡版本
			src = def
		}
		g := PatchGap(src, cur)
		if g < 0 || g > 1 {
			continue
		}
		s := *o.Stage
		var w [4]float64
		if o.StageW != nil {
			w = *o.StageW
		}
		if g == 1 && !o.StageOld {
			for i := range s {
				s[i] = r4(s[i] / 2)
			}
		}
		a.Stage, a.StageW, a.StageP, a.StageOld = &s, &w, src, o.StageOld || g == 1
		n++
	}
	return n
}
