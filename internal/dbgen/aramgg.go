// aramgg.go — 每英雄海克斯的历史胜率/档位/三件套组合 + 海克斯点名的装备
//
// 数据: https://cdn.dtodo.cn/hextech/champion-details/<英雄id>.json (aramgg.com 英雄页用的同一份)
//
//	{"championAugments":[["147","<内层 JSON 字符串>","16.20","2026-10-12"]], ...}
//	内层: augments{id:{tier,win_rate,num_games,win_rate_game_patch,...}}  数字多为字符串
//	      augment_trios{"a:b:c":{win_rate,num_games}}                      只有胜率最高的 5 组
//
// 口径(页面原话): 胜率来自匿名上传的国服客户端对局, 海克斯 ≥255 局、三件套 ≥151 局才出现; 档位来源标 tencent。
// 这是「选了这张的对局」的历史胜率, 有选取偏差, 也不是官方全服胜率 —— 覆盖层里按「历史样本胜率」措辞。
package dbgen

import (
	"encoding/json"
	"fmt"
	"log"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const aramggChampURL = "https://cdn.dtodo.cn/hextech/champion-details/"

func finite(xs ...float64) bool {
	for _, x := range xs {
		if math.IsNaN(x) || math.IsInf(x, 0) {
			return false
		}
	}
	return true
}

// num 兼容 "0.5448" / 0.5448 / "268"
func num(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
		if err == nil {
			return f
		}
	}
	return math.NaN()
}

func (g *generator) aramggHeader() map[string]string {
	if g.opt.AramggKey == "" || g.aramggKeyBad {
		return nil
	}
	return map[string]string{"Authorization": "Bearer " + g.opt.AramggKey}
}

// aramggChampTuples 单英雄海克斯统计的原始元组 [[id, stats_json, version, date]]:
// 有 Key 走官方接口(/data/champion-augments, 1 额度), 否则/失败时用网站的公开文件
func (g *generator) aramggChampTuples(id string) ([][]any, error) {
	if h := g.aramggHeader(); h != nil {
		b, err := g.fetchH(aramggAPI+"champion-augments/"+id+".json", h)
		if err == nil {
			var t [][]any
			if json.Unmarshal(b, &t) == nil {
				g.aramggUsedAPI = true
				return t, nil
			}
			g.dropCache(aramggAPI + "champion-augments/" + id + ".json")
		} else if err == errAramggAPI {
			g.aramggKeyBad = true
		}
	}
	var outer struct {
		ChampionAugments [][]any `json:"championAugments"`
	}
	if err := g.fetchJSON(aramggChampURL+id+".json", &outer); err != nil {
		return nil, err
	}
	return outer.ChampionAugments, nil
}

// buildAramggChamp 填 c.AWR/AMean/AWRPatch/Trios; 返回胜率的统计版本。
// 腾讯标的每海克斯档位不进库: 体检显示它和国服胜率的吻合度不如 iesdev(秩相关 -0.63 vs -0.71),
// 两套档位混用会自相矛盾; 原始响应仍在 gendb_cache 里可查。
func (g *generator) buildAramggChamp(c *outChamp, id string, enabled map[string]bool) (string, error) {
	tuples, err := g.aramggChampTuples(id)
	if err != nil {
		return "", err
	}
	if len(tuples) == 0 || len(tuples[0]) < 2 {
		return "", fmt.Errorf("没有 championAugments")
	}
	raw, ok := tuples[0][1].(string)
	if !ok {
		return "", fmt.Errorf("championAugments 格式变了")
	}
	var inner struct {
		Augments map[string]map[string]any `json:"augments"`
		Trios    map[string]map[string]any `json:"augment_trios"`
	}
	if err := json.Unmarshal([]byte(raw), &inner); err != nil {
		g.dropCache(aramggChampURL + id + ".json")
		g.dropCache(aramggAPI + "champion-augments/" + id + ".json")
		return "", err
	}
	// aramgg 逐个海克斯切换统计版本(热门的先攒够 255 局切到新版本), 同英雄常混着 16.19/16.20。
	// 先全保留并记下每条的版本; finishAramgg 会检查「按档位先验校正后各版本的残差」,
	// 有系统偏差(>1 个百分点)才退回每英雄只用局数最多的版本。
	c.AWR, c.AWRMinor, c.awrPatchOf = map[string][2]float64{}, map[string]string{}, map[string]string{}
	games := map[string]float64{}
	for aid, a := range inner.Augments {
		if !enabled[aid] {
			continue
		}
		wr, n := num(a["win_rate"]), num(a["num_games"])
		if !finite(wr, n) || wr <= 0 || wr >= 1 || n < 1 {
			continue
		}
		p, _ := a["win_rate_game_patch"].(string)
		c.AWR[aid] = [2]float64{r4(wr), n}
		c.awrPatchOf[aid] = p
		games[p] += n
	}
	for p, g := range games {
		if g > games[c.AWRPatch] {
			c.AWRPatch = p
		}
	}
	for aid, p := range c.awrPatchOf {
		if p != c.AWRPatch {
			c.AWRMinor[aid] = p
		}
	}
	c.AMean = awrMean(c.AWR)
	for k, t := range inner.Trios {
		ids := strings.Split(k, ":")
		wr, n := num(t["win_rate"]), num(t["num_games"])
		if len(ids) != 3 || !finite(wr, n) || wr <= 0 || wr >= 1 || n < 1 {
			continue
		}
		if !enabled[ids[0]] || !enabled[ids[1]] || !enabled[ids[2]] { // 含删掉的卡(新版本 aramgg 还挂着旧统计)
			continue
		}
		c.Trios = append(c.Trios, outTrio{IDs: ids, WR: r4(wr), N: int(n)})
	}
	sort.Slice(c.Trios, func(i, j int) bool { return c.Trios[i].WR > c.Trios[j].WR })
	if len(c.AWR) == 0 {
		return c.AWRPatch, fmt.Errorf("没有胜率数据")
	}
	return c.AWRPatch, nil
}

// finishAramgg 清理远古/跨赛季胜率条 → 拟合估计模型先验与收缩强度 → 校验各版本残差
func finishAramgg(db *outDB) {
	cur := patchMinor(db.DDragon)
	droppedOld := 0
	for _, c := range db.Champions {
		if len(c.AWR) == 0 {
			continue
		}
		changed := false
		for aid := range c.AWR {
			p := c.awrPatchOf[aid]
			if p == "" {
				if mp, ok := c.AWRMinor[aid]; ok {
					p = mp
				} else {
					p = c.AWRPatch
				}
				if c.awrPatchOf == nil {
					c.awrPatchOf = map[string]string{}
				}
				c.awrPatchOf[aid] = p
			}
			// 丢弃无版本号、间隔 >=2 个版本或跨赛季(gap==99)的远古条; 不删比 cur 更新的版本
			if p == "" || (cur != "" && PatchGap(p, cur) >= 2) {
				delete(c.AWR, aid)
				delete(c.AWRMinor, aid)
				delete(c.awrPatchOf, aid)
				changed = true
				droppedOld++
			}
		}
		if changed {
			games := map[string]float64{}
			c.AWRPatch = ""
			for aid, w := range c.AWR {
				p := c.awrPatchOf[aid]
				games[p] += w[1]
				if games[p] > games[c.AWRPatch] {
					c.AWRPatch = p
				}
			}
			c.AWRMinor = map[string]string{}
			for aid, p := range c.awrPatchOf {
				if _, ok := c.AWR[aid]; ok && p != c.AWRPatch {
					c.AWRMinor[aid] = p
				}
			}
			if len(c.AWRMinor) == 0 {
				c.AWRMinor = nil
			}
			c.AMean = awrMean(c.AWR)
		}
	}
	if droppedOld > 0 {
		log.Printf("aramgg 清理间隔 ≥2 版本/跨赛季远古条目 %d 条(当前 %s)", droppedOld, cur)
	}
	fitAugModel(db)
	// 版本混用检查: 按档位先验校正后, 各有效样本版本(>=50000 局)的加权残差应接近 0
	const minPatchCheckGames = 50000.0
	res := map[string][2]float64{}
	for _, c := range db.Champions {
		for aid, w := range c.AWR {
			t := c.Aug[aid]
			if t == 0 {
				continue
			}
			p := c.awrPatchOf[aid]
			if p == "" {
				p = c.AWRPatch
			}
			d := w[0] - (c.AMean + db.AugTierOff[strconv.Itoa(t)])
			r := res[p]
			res[p] = [2]float64{r[0] + d*w[1], r[1] + w[1]}
		}
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	checked := 0
	var parts []string
	for p, r := range res {
		if r[1] > 0 {
			m := r[0] / r[1]
			parts = append(parts, fmt.Sprintf("%s %+.2f%%", p, m*100))
			if r[1] >= minPatchCheckGames {
				lo, hi = math.Min(lo, m), math.Max(hi, m)
				checked++
			}
		}
	}
	sort.Strings(parts)
	db.AugPatchCheck = "按档位先验校正后各版本残差: " + strings.Join(parts, " / ")
	if checked > 1 && hi-lo > 0.01 {
		db.AugPatchCheck += " → 差距超过 1 个百分点, 仅剔除比英雄多数版本更旧的条目(保留更新版本)"
		for _, c := range db.Champions {
			for aid, p := range c.AWRMinor {
				if PatchGap(p, c.AWRPatch) > 0 { // 只删更旧版本, 绝不误删比多数版本更新的新版本数据
					delete(c.AWR, aid)
					delete(c.AWRMinor, aid)
					delete(c.awrPatchOf, aid)
				}
			}
			if len(c.AWRMinor) == 0 {
				c.AWRMinor = nil
			}
			c.AMean = awrMean(c.AWR)
		}
		fitAugModel(db)
	} else if len(parts) > 1 {
		db.AugPatchCheck += " → 无系统偏差, 混用"
	}
}

func awrMean(m map[string][2]float64) float64 {
	var sw, sn float64
	for _, w := range m {
		sw += w[0] * w[1]
		sn += w[1]
	}
	if sn == 0 {
		return 0
	}
	return r4(sw / sn)
}

// fitAugModel 估计模型参数: 各 iesdev 档位相对英雄均值的平均胜率差(按局数加权) + 收缩强度 k
func fitAugModel(db *outDB) {
	type acc struct{ sw, sn float64 }
	off := map[int]*acc{}
	for _, c := range db.Champions {
		if c.AMean <= 0 {
			continue
		}
		for aid, w := range c.AWR {
			if t := c.Aug[aid]; t > 0 {
				if off[t] == nil {
					off[t] = &acc{}
				}
				off[t].sw += (w[0] - c.AMean) * w[1]
				off[t].sn += w[1]
			}
		}
	}
	db.AugTierOff = map[string]float64{}
	for t, a := range off {
		if a.sn > 0 {
			db.AugTierOff[strconv.Itoa(t)] = r4(a.sw / a.sn)
		}
	}
	var sq, noise, pq float64
	n := 0
	for _, c := range db.Champions {
		for aid, w := range c.AWR {
			prior := c.AMean + db.AugTierOff[strconv.Itoa(c.Aug[aid])]
			d := w[0] - prior
			sq += d * d
			noise += w[0] * (1 - w[0]) / w[1]
			pq += w[0] * (1 - w[0])
			n++
		}
	}
	db.AugK = 270
	if n > 100 {
		if tau2 := (sq - noise) / float64(n); tau2 > 1e-5 {
			db.AugK = math.Round(pq / float64(n) / tau2)
		}
	}
}

// champTierCut 英雄档位切点(国服海克斯英雄胜率): 取 iesdev 各档英雄的国服平均胜率
// (T1 53.9 / T2 51.2 / T3 49.1 / T4 47.3 / T5 45.6, 16.20) 相邻两档的中点, 取整到 0.5%。
// 固定切点(不按分位数), 胜率没变档位就不会变。
var champTierCut = []float64{0.525, 0.50, 0.48, 0.465}

func champTierOf(wr float64) int {
	for i, c := range champTierCut {
		if wr >= c {
			return i + 1
		}
	}
	return 5
}

// buildCNChampStats 国服海克斯英雄胜率(aramgg champions-stats, 来源 tencent CN) → 英雄档位
func (g *generator) buildCNChampStats(db *outDB) (string, string) {
	var rows []struct {
		ID      string  `json:"championId"`
		WR      float64 `json:"winRate"`
		PR      float64 `json:"pickRate"`
		Version string  `json:"version"`
		Date    string  `json:"date"`
		Source  string  `json:"source"`
	}
	err := fmt.Errorf("没有官方接口 Key")
	if h := g.aramggHeader(); h != nil {
		var b []byte
		if b, err = g.fetchH(aramggAPI+"champions-stats.json", h); err == nil {
			err = json.Unmarshal(b, &rows)
		}
		if err == errAramggAPI {
			g.aramggKeyBad = true
		}
	}
	if err != nil {
		err = g.fetchJSON("https://aramgg.com/data/champions-stats.json", &rows)
	}
	if err != nil {
		log.Printf("国服英雄胜率缺失(退回 iesdev 档位): %v", err)
		return "", ""
	}
	ver, date := "", ""
	seen := map[string]string{} // 英雄 → 已采用记录的 日期+版本(同英雄多条取最新)
	for _, r := range rows {
		c := db.Champions[r.ID]
		if c == nil || r.Source != "tencent" || !finite(r.WR) || r.WR <= 0 || r.WR >= 1 {
			continue
		}
		if k := r.Date + r.Version; k < seen[r.ID] {
			continue
		}
		seen[r.ID] = r.Date + r.Version
		c.CNWR, c.CNPick = r4(r.WR), r4(r.PR)
		c.Tier, c.TierSrc = champTierOf(c.CNWR), "cnwr" // 用存进库的值分档, 库内可复算
		if r.Date+r.Version > date+ver {
			ver, date = r.Version, r.Date
		}
	}
	return ver, date
}

var (
	itemRefRE = regexp.MustCompile(`【([^】]+)】`)
	markupRE  = regexp.MustCompile(`<[^>]+>`)
)

// isQuestRewardItem 商店买不到的任务奖励装备(如 994403 金铲铲、228002 沃格勒特的巫师帽、223069 虚空献祭、226668 终极九头蛇)
func isQuestRewardItem(id string, it *outItem) bool {
	if it == nil {
		return false
	}
	return len(it.From) == 0 && len(id) >= 6 && (strings.HasPrefix(id, "22") || strings.HasPrefix(id, "99"))
}

// augItems 海克斯标题/描述里点名的「前提」装备 → 规范成装 id(点名小件时展开成用它合成的成装)
// 过滤任务奖励/赠送装备(如金铲铲、沃格勒特的巫师帽、终极九头蛇), 同时覆盖「升级：X」与 <attention>/<keywordMajor>/<passive> 标签
func augItems(db *outDB, name, text string) []string {
	byName := map[string]string{}
	for id, it := range db.Items {
		if isQuestRewardItem(id, it) {
			continue
		}
		c := id
		if it.Canon != "" {
			c = it.Canon
		}
		if cit := db.Items[c]; isQuestRewardItem(c, cit) {
			continue
		}
		if old, ok := byName[it.Name]; !ok || len(c) < len(old) {
			byName[it.Name] = c
		}
	}
	// 小件 → 直接用它合成的物品
	into := map[string][]string{}
	for id, it := range db.Items {
		if it.Canon != "" || isQuestRewardItem(id, it) {
			continue
		}
		for _, f := range it.From {
			into[f] = append(into[f], id)
		}
	}
	seen := map[string]bool{}
	var out []string
	var add func(id string, depth int)
	add = func(id string, depth int) {
		it := db.Items[id]
		if it == nil || depth > 3 || seen[id] || isQuestRewardItem(id, it) {
			return
		}
		seen[id] = true
		if it.Final {
			out = append(out, id)
			return
		}
		for _, x := range into[id] {
			add(x, depth+1)
		}
	}
	lookup := func(raw string) (string, bool) {
		s := strings.TrimSpace(raw)
		if id, ok := byName[s]; ok {
			return id, true
		}
		// 兼容 <passive>风暴狂涌 - 风啸</passive> 这类「装备名 - 被动名」写法
		for _, sep := range []string{" - ", "—", "-"} {
			if head, _, found := strings.Cut(s, sep); found {
				if id, ok := byName[strings.TrimSpace(head)]; ok {
					return id, true
				}
			}
		}
		return "", false
	}
	// 紧跟在「获得 / 合成为 / 奖励 / 成为」后面的是赠送或任务奖励, 不算前提(按句末截断, 避免前句「获得500金币。」误伤下句「装备无尽之刃」)
	isRewardCtx := func(beforeRaw string) bool {
		s := markupRE.ReplaceAllString(beforeRaw, "")
		if idx := strings.LastIndexAny(s, "。！!\n"); idx >= 0 {
			s = s[idx+1:]
		}
		r := []rune(s)
		if len(r) > 12 {
			r = r[len(r)-12:]
		}
		w := string(r)
		return strings.Contains(w, "获得") || strings.Contains(w, "合成为") || strings.Contains(w, "奖励") || strings.Contains(w, "成为")
	}

	// 1) 标题「升级：装备名」(如 升级：无尽之刃 / 升级：死亡之舞 / 升级：风暴狂涌 / 升级：耀光)
	for _, pfx := range []string{"升级：", "升级:"} {
		if strings.HasPrefix(strings.TrimSpace(name), pfx) {
			target := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(name), pfx))
			if id, ok := lookup(target); ok {
				add(id, 0)
			}
		}
	}

	// 2) 描述/tooltip 里 <attention>/<keywordMajor>/<passive> 标签中的装备名
	tagItemRE := regexp.MustCompile(`<(?:attention|keywordMajor|passive)>([^<]+)</(?:attention|keywordMajor|passive)>`)
	for _, m := range tagItemRE.FindAllStringSubmatchIndex(text, -1) {
		if isRewardCtx(text[:m[0]]) {
			continue
		}
		if id, ok := lookup(text[m[2]:m[3]]); ok {
			add(id, 0)
		}
	}

	// 3) 去标签后的【装备名】
	plainText := markupRE.ReplaceAllString(text, "")
	for _, m := range itemRefRE.FindAllStringSubmatchIndex(plainText, -1) {
		if isRewardCtx(plainText[:m[0]]) {
			continue
		}
		if id, ok := lookup(plainText[m[2]:m[3]]); ok {
			add(id, 0)
		}
	}
	sort.Slice(out, func(i, j int) bool { // 基础装备(4 位 id)排前面, 显示用第一个
		if len(out[i]) != len(out[j]) {
			return len(out[i]) < len(out[j])
		}
		return out[i] < out[j]
	})
	return out
}

func (g *generator) aramggVia() string {
	if g.aramggUsedAPI {
		return "官方数据 API"
	}
	return "网站公开数据文件"
}
