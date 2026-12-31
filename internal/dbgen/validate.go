// validate.go — 推荐库自洽性校验(生成后、写盘前)
//
// 硬错误(有一条就不写库, 退出码非 0): 引用不存在的装备/海克斯/召唤师技能、流派核心里有非成装、
// 鞋位不是鞋、技能加点编码不在 1..4、胜率/局数越界、别名指向不存在。
// 指标(写进 db_report.md, 不阻断): 各来源版本、覆盖率、两套档位与胜率的吻合度、海克斯胜率版本分布。
// 注意: 「派生值和它的输入一致」是数学必然, 不算验收证据; 报告里只放跨来源的对照。
package dbgen

import (
	"fmt"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"hexkit/internal/atomicfile"
)

func validateDB(db *outDB) (errs []string, report string) {
	bad := func(f string, a ...any) { errs = append(errs, fmt.Sprintf(f, a...)) }
	item := func(id string) *outItem { return db.Items[id] }

	for id, it := range db.Items {
		if it.Canon != "" && item(it.Canon) == nil {
			bad("装备 %s %s 的别名指向不存在的 %s", id, it.Name, it.Canon)
		}
		for _, f := range it.From {
			if item(f) == nil {
				bad("装备 %s %s 的合成材料 %s 不在库里", id, it.Name, f)
			}
		}
	}
	for aid, a := range db.Augments {
		if a.Stage != nil {
			for _, x := range a.Stage {
				if math.IsNaN(x) || math.Abs(x) > 0.2 {
					bad("海克斯 %s %s 分轮修正越界 %v", aid, a.Name, *a.Stage)
					break
				}
			}
		}
		for _, x := range a.Items {
			if it := item(x); it == nil || !it.Final {
				bad("海克斯 %s %s 点名的装备 %s 不存在或不是成装", aid, a.Name, x)
			}
		}
	}
	for cid, c := range db.Champions {
		who := cid + " " + c.Name
		for _, v := range c.Variants {
			rows := map[string][]statRow{"core": v.Core, "next": v.Next, "situ": v.Situ, "boots": v.Boots}
			for kind, rs := range rows {
				for _, r := range rs {
					if len(r.IDs) == 0 {
						bad("%s/%s/%s 有空行", who, v.ID, kind)
					}
					for _, x := range r.IDs {
						it := item(x)
						switch {
						case it == nil:
							bad("%s/%s/%s 引用不存在的装备 %s", who, v.ID, kind, x)
						case !it.Final:
							bad("%s/%s/%s 引用非成装 %s %s", who, v.ID, kind, x, it.Name)
						case kind == "boots" && !it.Boots:
							bad("%s/%s 鞋位放了 %s", who, v.ID, it.Name)
						case kind != "core" && kind != "boots" && it.Boots:
							bad("%s/%s/%s 放了鞋 %s", who, v.ID, kind, it.Name)
						}
					}
				}
			}
			for _, r := range v.Spells {
				for _, x := range r.IDs {
					if db.Spells[x] == nil {
						bad("%s/%s 召唤师技能 %s 不存在", who, v.ID, x)
					}
				}
			}
			if v.Skills != nil {
				for _, k := range v.Skills.Order {
					if k < 1 || k > 4 {
						bad("%s/%s 技能加点编码 %d 越界", who, v.ID, k)
						break
					}
				}
			}
		}
		for aid, w := range c.AWR {
			if db.Augments[aid] == nil {
				bad("%s 胜率表里的海克斯 %s 不存在", who, aid)
			}
			if !(w[0] > 0 && w[0] < 1 && w[1] >= 1) {
				bad("%s 海克斯 %s 胜率/局数越界 %v", who, aid, w)
			}
		}
		for aid := range c.Aug {
			if db.Augments[aid] == nil {
				bad("%s 档位表里的海克斯 %s 不存在", who, aid)
			}
		}
		if len(c.AWR) > 0 && !(c.AMean > 0 && c.AMean < 1) {
			bad("%s 海克斯均值越界 %v", who, c.AMean)
		}
		for aid := range c.Aug {
			if c.AMean > 0 {
				if pr := c.AMean + db.AugTierOff[strconv.Itoa(c.Aug[aid])]; !(pr > 0.05 && pr < 0.95) {
					bad("%s 海克斯 %s 先验越界 %v", who, aid, pr)
				}
			}
		}
		for _, t := range c.Trios {
			if !(t.WR > 0 && t.WR < 1 && t.N >= 1) {
				bad("%s 三件套胜率/局数越界 %v", who, t)
			}
			for _, aid := range t.IDs {
				if db.Augments[aid] == nil {
					bad("%s 三件套里的海克斯 %s 不存在", who, aid)
				}
			}
		}
		for x := range c.ITier {
			if it := item(x); it == nil || !it.Final {
				bad("%s 装备档位引用非成装 %s", who, x)
			}
		}
		if c.CNWR != 0 && !(c.CNWR > 0 && c.CNWR < 1) {
			bad("%s 国服英雄胜率越界 %v", who, c.CNWR)
		}
		for aid, w := range c.MWR {
			if db.Augments[aid] == nil {
				bad("%s 台服胜率表里的海克斯 %s 不存在", who, aid)
			}
			if !(w[0] > 0 && w[0] < 1 && w[1] >= 1) {
				bad("%s 海克斯 %s 台服胜率/局数越界 %v", who, aid, w)
			}
		}
		if len(c.MWR) > 0 && !(c.MMean > 0.2 && c.MMean < 0.8) {
			bad("%s 台服海克斯均值越界 %v", who, c.MMean)
		}
		for aid, e := range c.AEst {
			if db.Augments[aid] == nil {
				bad("%s 估计表里的海克斯 %s 不存在", who, aid)
			}
			if !(e[0] > 0 && e[0] < 1 && e[1] > 0 && e[1] <= 0.05) || math.IsNaN(e[0]) || math.IsNaN(e[1]) {
				bad("%s 海克斯 %s 估计胜率/不确定度越界 %v", who, aid, e)
			}
		}
		for _, cb := range c.Combos {
			if len(cb.Augs) == 0 {
				bad("%s 社区组合 %d 是空的", who, cb.ID)
			}
			for _, aid := range cb.Augs {
				if db.Augments[aid] == nil {
					bad("%s 社区组合 %d 里的海克斯 %s 不存在", who, cb.ID, aid)
				}
			}
		}
		if len(c.AEst) > 0 && !(c.ABase > 0.2 && c.ABase < 0.8) {
			bad("%s 估计用的英雄基准越界 %v", who, c.ABase)
		}
	}
	sort.Strings(errs)
	return errs, buildReport(db)
}

// buildReport 跨来源对照(不阻断)
func buildReport(db *outDB) string {
	var b strings.Builder
	p := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	p("# 推荐库体检报告")
	p("")
	p("生成于 %s。硬错误为 0 才会写库。", db.Generated)
	p("")
	p("## 来源与版本")
	var keys []string
	for k := range db.Meta {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		m := db.Meta[k]
		p("- **%s** 版本 %s %s — %s", k, m.Patch, m.Date, m.Note)
	}
	p("")
	// 覆盖
	nC, nMay, nWR, nCN := len(db.Champions), 0, 0, 0
	borrowSp, borrowSk := 0, 0
	patches := map[string]int{}
	for _, c := range db.Champions {
		if len(c.AWR) > 0 {
			nWR++
			patches[c.AWRPatch]++
		}
		if c.TierSrc == "cnwr" {
			nCN++
		}
		for _, v := range c.Variants {
			if v.Mode == "mayhem" {
				nMay++
				if v.SpellSrc == "450" {
					borrowSp++
				}
				if v.SkillSrc == "450" {
					borrowSk++
				}
			}
		}
	}
	p("## 覆盖")
	p("- 英雄 %d：海克斯实战出装 %d（召唤师技能借 450 的 %d、技能加点借 450 的 %d）；海克斯胜率 %d（版本 %v）；英雄档位由国服胜率推出 %d，其余退回 iesdev", nC, nMay, borrowSp, borrowSk, nWR, patches, nCN)
	nA, noData := len(db.Augments), 0
	has := map[string]bool{}
	for _, c := range db.Champions {
		for a := range c.Aug {
			has[a] = true
		}
		for a := range c.AWR {
			has[a] = true
		}
		for a := range c.MWR {
			has[a] = true
		}
	}
	for a := range db.Augments {
		if !has[a] {
			noData++
		}
	}
	p("- 海克斯 %d：没有任何英雄的档位或胜率 %d（新海克斯/特殊海克斯，三选一里只显示「无数据」）", nA, noData)
	minor := 0
	for _, c := range db.Champions {
		minor += len(c.AWRMinor)
	}
	p("- 海克斯胜率版本：多数 %s，另有 %d 条是其它版本（热门海克斯先攒够样本切到新版本）；%s", db.AugWRPatch, minor, db.AugPatchCheck)
	p("")
	// 档位与胜率吻合度(跨来源; 派生档位和它的输入胜率一致是必然, 不放进来)
	var champ, aug []tw
	for _, c := range db.Champions {
		if c.CNWR > 0 && c.iesTier > 0 {
			champ = append(champ, tw{float64(c.iesTier), c.CNWR})
		}
		for a, w := range c.AWR {
			if t := c.Aug[a]; t > 0 {
				aug = append(aug, tw{float64(t), w[0] - c.AMean})
			}
		}
	}
	p("## 跨来源对照")
	p("- 英雄：iesdev 档位 vs 国服海克斯英雄胜率 秩相关 %.2f（越接近 -1 越吻合）；各档平均胜率 %s", spearman(champ), byTier(champ, false))
	p("- 海克斯：iesdev 本英雄档位 vs 本英雄历史胜率(相对英雄均值) 秩相关 %.2f；各档平均差 %s", spearman(aug), byTier(aug, true))
	var tws []tw
	nTW := 0
	for _, c := range db.Champions {
		if len(c.MWR) > 0 {
			nTW++
		}
		for a, w := range c.MWR {
			if t := c.Aug[a]; t > 0 {
				tws = append(tws, tw{float64(t), w[0] - c.MMean})
			}
		}
	}
	p("- 台服(arammeta %s, %d 个英雄)：iesdev 本英雄档位 vs 本英雄胜率(相对英雄均值) 秩相关 %.2f；各档平均差 %s", db.AugTWPatch, nTW, spearman(tws), byTier(tws, true))
	if m := db.AugModel; m != nil {
		p("- 合并估计：先验(档位差) %v；τ²=%.2fe-4，过时版本 δ²=%.2fe-4；两来源共有当前版本条目 %d 条，去噪相关 %.3f（%s）", m.TierOff, m.Tau2*1e4, m.Stale*1e4, m.NOverlap, m.Rho, m.Note)
	}
	p("- 英雄档位切点 %v；aramgg 单独收缩强度 k=%.0f（只作对照）", db.ChampTierCut, db.AugK)
	p("")
	p("## 已知局限")
	p("- 海克斯胜率是「选了这张的对局」的历史胜率（aramgg 地区 WORLD、arammeta 台服，都是玩家客户端上传），有选取偏差；不是国服专门的统计。估计胜率 = 国服英雄胜率 + 合并后的加成，绝对值只作参考，同英雄三张之间的比较才是重点。")
	p("- 不确定度 sd 是固定模型参数下的条件误差，不含地区迁移和模型失配；「也可以」按估计差 <1 个点判断。")
	p("- 装备档位（iesdev itier）和 OP.GG 实战装备胜率对不上（有混杂），只在热度相近时决胜，不再用于满装替换建议。")
	p("- 三件套只有每英雄前 5 组，是筛选后的赢家，只作提示不参与排序。")
	return b.String()
}

type tw struct{ t, w float64 }

func byTier(ps []tw, diff bool) string {
	sum, n := map[int]float64{}, map[int]int{}
	for _, p := range ps {
		sum[int(p.t)] += p.w
		n[int(p.t)]++
	}
	var out []string
	for t := 1; t <= 5; t++ {
		if n[t] > 0 {
			if diff {
				out = append(out, fmt.Sprintf("T%d %+.1f%%(n=%d)", t, sum[t]/float64(n[t])*100, n[t]))
			} else {
				out = append(out, fmt.Sprintf("T%d %.1f%%(n=%d)", t, sum[t]/float64(n[t])*100, n[t]))
			}
		}
	}
	return strings.Join(out, " ")
}

func spearman(ps []tw) float64 {
	n := len(ps)
	if n < 3 {
		return math.NaN()
	}
	rank := func(get func(int) float64) []float64 {
		idx := make([]int, n)
		for i := range idx {
			idx[i] = i
		}
		sort.Slice(idx, func(a, b int) bool { return get(idx[a]) < get(idx[b]) })
		r := make([]float64, n)
		for i := 0; i < n; {
			j := i
			for j+1 < n && get(idx[j+1]) == get(idx[i]) {
				j++
			}
			for k := i; k <= j; k++ {
				r[idx[k]] = float64(i+j) / 2
			}
			i = j + 1
		}
		return r
	}
	rx := rank(func(i int) float64 { return ps[i].t })
	ry := rank(func(i int) float64 { return ps[i].w })
	var mx, my float64
	for i := range rx {
		mx += rx[i]
		my += ry[i]
	}
	mx /= float64(n)
	my /= float64(n)
	var num, dx, dy float64
	for i := range rx {
		num += (rx[i] - mx) * (ry[i] - my)
		dx += (rx[i] - mx) * (rx[i] - mx)
		dy += (ry[i] - my) * (ry[i] - my)
	}
	return num / math.Sqrt(dx*dy)
}

// writeReport 写 db_report.md(项目根目录, 和 reco_db.json 一起提交)
func writeReport(outDir, report string) {
	_ = atomicfile.Write(filepath.Join(outDir, "db_report.md"), []byte(report))
}
