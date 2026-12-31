// opgg.go — 从 OP.GG 海克斯大乱斗英雄装备页解析「海克斯队列」出装统计
//
// 页面: https://op.gg/lol/modes/aram-mayhem/<英雄key小写>/items
// 页面是 Next.js 服务端渲染, 统计表在 self.__next_f.push([1,"..."]) 载荷里, 形如
//
//	{"data":[{"ids":[3078,6610,6333],"pick_rate":15.71,"play":"139","win_rate":55.39,...},...]}
//
// 表前面最近的英文标题是表名: Core builds / Boots / Starter items / Items。
// 注意: play 是带千分位的字符串("1,149"), pick_rate/win_rate 是 0..100 的百分数。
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

var (
	flightRE  = regexp.MustCompile(`self\.__next_f\.push\(\[1,"((?:[^"\\]|\\.)*)"\]\)`)
	opggTitle = regexp.MustCompile(`"children":"(Core builds|Boots|Starter items|Items)"`)
	opggPatch = regexp.MustCompile(`"sub":"aram_mayhem"[^}]*?"game_patch_version":"([0-9.]+)"`)
)

type opggRow struct {
	IDs  []int   `json:"ids"`
	PR   float64 `json:"pick_rate"` // 百分数
	Play any     `json:"play"`      // "1,149" 或数字
	WR   float64 `json:"win_rate"`  // 百分数
}

// games 场次; 解析不了返回 -1(调用方当作坏数据丢掉, 不当 0 场)
func (r opggRow) games() int {
	switch v := r.Play.(type) {
	case float64:
		return int(v)
	case string:
		if n, err := strconv.Atoi(strings.ReplaceAll(strings.TrimSpace(v), ",", "")); err == nil {
			return n
		}
	}
	return -1
}

// parseOpggItems 解出四张表和统计版本; 不是海克斯大乱斗页面或缺表时报错
func parseOpggItems(page []byte) (string, map[string][]opggRow, error) {
	var sb strings.Builder
	for _, m := range flightRE.FindAllSubmatch(page, -1) {
		var s string
		if err := json.Unmarshal([]byte(`"`+string(m[1])+`"`), &s); err == nil {
			sb.WriteString(s)
		}
	}
	f := sb.String()
	pm := opggPatch.FindStringSubmatch(f)
	if pm == nil {
		return "", nil, fmt.Errorf("页面里没有海克斯大乱斗统计标记")
	}
	tables := map[string][]opggRow{}
	const key = `"data":[{"ids"`
	for from := 0; ; {
		i := strings.Index(f[from:], key)
		if i < 0 {
			break
		}
		i += from
		from = i + len(key)
		ts := opggTitle.FindAllStringSubmatch(f[max(0, i-1500):i], -1)
		if len(ts) == 0 {
			continue
		}
		title := ts[len(ts)-1][1]
		if _, dup := tables[title]; dup {
			continue
		}
		var rows []opggRow
		if err := json.NewDecoder(strings.NewReader(f[i+len(`"data":`):])).Decode(&rows); err != nil {
			continue
		}
		tables[title] = rows
	}
	for _, t := range []string{"Core builds", "Boots", "Items"} {
		if len(tables[t]) == 0 {
			return pm[1], nil, fmt.Errorf("缺少表 %q", t)
		}
	}
	return pm[1], tables, nil
}

// opggMayhemVariant 生成 id="mayhem" 的流派。
//
//	核心   = 场次最多的核心组合里的成装(女神之泪这类小件去掉, 变身装备归到前身)
//	备选   = 和核心有两件相同的其它组合里, 第三件换成了什么(真实的同流派替换)
//	情境装 = 单件热度表(不分购买顺序), 去掉核心/鞋/与核心伤害类型冲突的
//	鞋/出门装照搬; 召唤师技能/技能加点 OP.GG 这页没有, 借用极地大乱斗主流派
func (g *generator) opggMayhemVariant(db *outDB, c *outChamp, key string) (*outVariant, string, error) {
	page, err := g.fetch(opggBase + strings.ToLower(key) + "/items")
	if err != nil {
		return nil, "", err
	}
	patch, t, err := parseOpggItems(page)
	if err != nil {
		g.dropCache(opggBase + strings.ToLower(key) + "/items") // 改版/挑战页: 不留缓存
		return nil, patch, err
	}
	// 总局数: 用场次最多的单件反推(低热度行的百分比舍入误差太大)
	total := 0
	var top opggRow
	for _, r := range t["Items"] {
		if r.games() > top.games() {
			top = r
		}
	}
	if g := top.games(); g > 0 && top.PR > 0 {
		total = int(math.Round(float64(g) * 100 / top.PR))
	}
	finalID := func(id int) (string, *outItem) {
		s := strconv.Itoa(id)
		it := db.Items[s]
		if it != nil && it.Canon != "" {
			s, it = it.Canon, db.Items[it.Canon]
		}
		if it == nil || !it.Final || isQuestRewardItem(s, it) {
			return "", nil
		}
		return s, it
	}
	row := func(ids []string, r opggRow, g int) statRow {
		return statRow{IDs: ids, Games: g, PR: r4(r.PR / 100), WR: r4(r.WR / 100)}
	}

	// 核心组合: 只留成装, 合并过滤后相同的组合
	type agg struct {
		ids      []string
		games    int
		wins, pr float64
	}
	var cores []*agg
	byKey := map[string]*agg{}
	for _, r := range t["Core builds"] {
		g := r.games()
		if g <= 0 {
			continue
		}
		var ids []string
		seen := map[string]bool{}
		for _, x := range r.IDs {
			if s, it := finalID(x); it != nil && !it.Boots && !seen[s] && len(ids) < 3 {
				seen[s] = true
				ids = append(ids, s)
			}
		}
		if len(ids) < 2 {
			continue
		}
		k := strings.Join(ids, ",")
		a := byKey[k]
		if a == nil {
			a = &agg{ids: ids}
			byKey[k] = a
			cores = append(cores, a)
		}
		a.games += g
		a.wins += float64(g) * r.WR / 100
		a.pr += r.PR / 100
	}
	sort.SliceStable(cores, func(i, j int) bool { return cores[i].games > cores[j].games })
	if len(cores) == 0 {
		return nil, patch, fmt.Errorf("没有可用的核心组合")
	}
	if total < 150 || cores[0].games < 20 {
		return nil, patch, fmt.Errorf("样本不足(约 %d 局, 核心 %d 局)", total, cores[0].games)
	}
	v := &outVariant{ID: "mayhem", Name: "海克斯实战", Tags: "海克斯实战", Mode: "mayhem", Games: total}
	for _, a := range cores {
		if len(v.Core) >= 3 {
			break
		}
		v.Core = append(v.Core, statRow{IDs: a.ids, Games: a.games, PR: r4(a.pr), WR: r4(a.wins / float64(a.games))})
	}
	core := map[string]bool{}
	for _, id := range v.Core[0].IDs {
		core[id] = true
	}

	// 备选: 和核心共享两件的组合里, 另一件是什么
	alt := map[string]*agg{}
	var alts []*agg
	for _, a := range cores[1:] {
		same := 0
		var other []string
		for _, id := range a.ids {
			if core[id] {
				same++
			} else {
				other = append(other, id)
			}
		}
		if same < 2 || len(other) != 1 {
			continue
		}
		x := alt[other[0]]
		if x == nil {
			x = &agg{ids: other}
			alt[other[0]] = x
			alts = append(alts, x)
		}
		x.games += a.games
		x.wins += a.wins
		x.pr += a.pr
	}
	sort.SliceStable(alts, func(i, j int) bool { return alts[i].games > alts[j].games })
	for _, a := range alts {
		if len(v.Next) < 4 {
			v.Next = append(v.Next, statRow{IDs: a.ids, Games: a.games, PR: r4(a.pr), WR: r4(a.wins / float64(a.games))})
		}
	}

	// 伤害类型: 核心全是法强装就不推纯物理装, 反之亦然(单件热度表混着不同流派)
	coreAP, coreAD := false, false
	for id := range core {
		for _, tg := range db.Items[id].Tags {
			coreAP = coreAP || tg == "ap"
			coreAD = coreAD || tg == "ad"
		}
	}
	clash := func(it *outItem) bool {
		ap, ad := false, false
		for _, tg := range it.Tags {
			ap = ap || tg == "ap"
			ad = ad || tg == "ad"
		}
		return (ap && !ad && coreAD && !coreAP) || (ad && !ap && coreAP && !coreAD)
	}
	seen := map[string]bool{}
	for _, r := range t["Items"] {
		g := r.games()
		if g < 5 || len(r.IDs) != 1 {
			continue
		}
		s, it := finalID(r.IDs[0])
		if it == nil || it.Boots || core[s] || seen[s] || clash(it) {
			continue
		}
		seen[s] = true
		if len(v.Situ) < 18 {
			v.Situ = append(v.Situ, row([]string{s}, r, g))
		}
	}
	for _, r := range t["Boots"] {
		g := r.games()
		if g < 5 || len(r.IDs) != 1 {
			continue
		}
		if s, it := finalID(r.IDs[0]); it != nil && it.Boots && len(v.Boots) < 4 {
			v.Boots = append(v.Boots, row([]string{s}, r, g))
		}
	}
	for _, r := range t["Starter items"] {
		g := r.games()
		if g <= 0 || r.PR < 5 || len(v.Start) >= 2 {
			continue
		}
		var ids []string
		for _, x := range r.IDs {
			ids = append(ids, strconv.Itoa(x))
		}
		v.Start = append(v.Start, row(ids, r, g))
	}
	// 召唤师技能/技能加点: 也取 OP.GG 海克斯页(同一来源、同一模式); 取不到才借极地大乱斗主流派并标明
	v.SpellSrc, v.SkillSrc = "mayhem", "mayhem"
	if sp, err := g.opggSpells(key); err == nil {
		v.Spells = sp
	} else if len(c.Variants) > 0 {
		v.Spells, v.SpellSrc = c.Variants[0].Spells, "450"
		log.Printf("  %s 海克斯召唤师技能缺失, 借极地大乱斗: %v", c.Name, err)
	}
	if sk, err := g.opggSkills(key); err == nil {
		v.Skills = sk
	} else if len(c.Variants) > 0 {
		v.Skills, v.SkillSrc = c.Variants[0].Skills, "450"
		log.Printf("  %s 海克斯技能加点缺失, 借极地大乱斗: %v", c.Name, err)
	}
	return v, patch, nil
}

// carryMayhemVariant 本版本 OP.GG 样本不够时, 沿用上一份库里这个英雄的海克斯实战出装(统计版本最多早一个版本)。
// 装备按现在的装备表重新过一遍(删掉/不再是成装的去掉); 核心一件不剩就不沿用。v.Patch 保留原统计版本, 界面据此标出来
func carryMayhemVariant(db, old *outDB, champID string) *outVariant {
	if old == nil || old.Champions[champID] == nil {
		return nil
	}
	var ov *outVariant
	for _, v := range old.Champions[champID].Variants {
		if v != nil && v.Mode == "mayhem" {
			ov = v
		}
	}
	if ov == nil {
		return nil
	}
	src := ov.Patch
	if src == "" { // 10-24 以前的库没有逐英雄版本: 那时整库只有一个出装版本
		if m := old.Meta["mayhem"]; m != nil && m.Patch != "" && !strings.Contains(m.Patch, "/") {
			src = m.Patch
		} else {
			src = patchMinor(old.DDragon)
		}
	}
	if g := PatchGap(src, patchMinor(db.DDragon)); g < 0 || g > 1 {
		return nil
	}
	// 按现在的装备表: 变成别名的归到规范 id(和新抓取的 finalID 一样), 不再是成装/鞋位不对的整行丢
	keep := func(rows []statRow, boots bool, max int) []statRow {
		var out []statRow
		for _, r := range rows {
			var ids []string
			seen := map[string]bool{}
			all := len(r.IDs) > 0
			for _, x := range r.IDs {
				it := db.Items[x]
				if it != nil && it.Canon != "" {
					x, it = it.Canon, db.Items[it.Canon]
				}
				if it == nil || !it.Final || it.Boots != boots || isQuestRewardItem(x, it) {
					all = false
					break
				}
				if !seen[x] {
					seen[x] = true
					ids = append(ids, x)
				}
			}
			if all && len(out) < max {
				r.IDs = ids
				out = append(out, r)
			}
		}
		return out
	}
	// 第一套核心有一件不在了: 备选和情境装都是围绕它统计的, 整套不沿用(退回极地大乱斗出装)
	if len(ov.Core) == 0 || len(keep(ov.Core[:1], false, 1)) == 0 {
		return nil
	}
	v := *ov
	v.Patch = src
	v.Core = keep(ov.Core, false, 3)
	v.Next = keep(ov.Next, false, 4)
	v.Situ = keep(ov.Situ, false, 18)
	v.Boots = keep(ov.Boots, true, 4)
	var start []statRow
	for _, r := range ov.Start { // 出门装里有药水这类不在装备表的消耗品(20xx), 不按成装过滤
		all := len(r.IDs) > 0
		for _, x := range r.IDs {
			all = all && (db.Items[x] != nil || strings.HasPrefix(x, "20"))
		}
		if all {
			start = append(start, r)
		}
	}
	v.Start = start
	var spells []statRow
	for _, r := range ov.Spells {
		all := len(r.IDs) > 0
		for _, x := range r.IDs {
			all = all && db.Spells[x] != nil
		}
		if all {
			spells = append(spells, r)
		}
	}
	v.Spells = spells
	return &v
}

// PatchGap 版本 from 到 to 隔了几个版本(主.次); 跨赛季隔了几个版本不知道(上赛季最后一个版本号不固定), 返回 99;
// 解析不了或 to 更早返回 -1
func PatchGap(from, to string) int {
	split := func(s string) (int, int, bool) {
		p := strings.Split(s, ".")
		if len(p) < 2 {
			return 0, 0, false
		}
		a, e1 := strconv.Atoi(p[0])
		b, e2 := strconv.Atoi(p[1])
		return a, b, e1 == nil && e2 == nil
	}
	fa, fb, ok1 := split(from)
	ta, tb, ok2 := split(to)
	switch {
	case !ok1 || !ok2:
		return -1
	case fa == ta && tb >= fb:
		return tb - fb
	case ta > fa:
		return 99
	}
	return -1
}

func carryNote(n int) string {
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("; 本版本样本不够的 %d 个英雄沿用上个版本", n)
}

func keysOf(m map[string]int) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

var (
	spellRowRE  = regexp.MustCompile(`"spell_table_(\d+)"`)
	metaIDRE    = regexp.MustCompile(`"metaId":(\d+),"metaType":"spell"`)
	masteriesRE = regexp.MustCompile(`"skill_masteries":\[`)
)

// flight 把 Next.js 页面里的 self.__next_f 载荷拼成一个字符串
func flight(page []byte) string {
	var sb strings.Builder
	for _, m := range flightRE.FindAllSubmatch(page, -1) {
		var s string
		if err := json.Unmarshal([]byte(`"`+string(m[1])+`"`), &s); err == nil {
			sb.WriteString(s)
		}
	}
	return sb.String()
}

// opggSpells 海克斯出装页的召唤师技能表(按热度排序, 页面上没有选取率数字)
func (g *generator) opggSpells(key string) ([]statRow, error) {
	page, err := g.fetch(opggBase + strings.ToLower(key) + "/build")
	if err != nil {
		return nil, err
	}
	f := flight(page)
	if !opggPatch.MatchString(f) {
		g.dropCache(opggBase + strings.ToLower(key) + "/build")
		return nil, fmt.Errorf("出装页没有海克斯大乱斗标记")
	}
	var out []statRow
	seen := map[string]bool{}
	for _, m := range spellRowRE.FindAllStringSubmatchIndex(f, -1) {
		seg := f[m[0]:min(len(f), m[0]+3000)]
		if nx := spellRowRE.FindStringIndex(seg[len(`"spell_table_0"`):]); nx != nil { // 不跨到下一行
			seg = seg[:len(`"spell_table_0"`)+nx[0]]
		}
		ids := metaIDRE.FindAllStringSubmatch(seg, 2)
		if len(ids) != 2 {
			continue
		}
		k := ids[0][1] + "," + ids[1][1]
		if !seen[k] && len(out) < 3 {
			seen[k] = true
			out = append(out, statRow{IDs: []string{ids[0][1], ids[1][1]}})
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("出装页没有召唤师技能表")
	}
	return out, nil
}

// opggSkills 海克斯技能页 skill_masteries 里局数最多的加点顺序(Q/W/E/R → 1/2/3/4, 与 iesdev 相同)
func (g *generator) opggSkills(key string) (*outSkills, error) {
	page, err := g.fetch(opggBase + strings.ToLower(key) + "/skills")
	if err != nil {
		return nil, err
	}
	f := flight(page)
	loc := masteriesRE.FindStringIndex(f)
	if loc == nil || !opggPatch.MatchString(f) {
		g.dropCache(opggBase + strings.ToLower(key) + "/skills")
		return nil, fmt.Errorf("技能页没有 skill_masteries")
	}
	var ms []struct {
		Builds []struct {
			Order []string `json:"order"`
			Play  any      `json:"play"`
		} `json:"builds"`
	}
	if err := json.NewDecoder(strings.NewReader(f[loc[1]-1:])).Decode(&ms); err != nil {
		return nil, err
	}
	code := map[string]int{"Q": 1, "W": 2, "E": 3, "R": 4}
	var best *outSkills
	for _, m := range ms {
		for _, b := range m.Builds {
			g := opggRow{Play: b.Play}.games()
			if len(b.Order) < 15 || g <= 0 || (best != nil && g <= best.Games) {
				continue
			}
			o := make([]int, 0, len(b.Order))
			ok := true
			for _, k := range b.Order {
				if code[k] == 0 {
					ok = false
				}
				o = append(o, code[k])
			}
			if ok {
				best = &outSkills{Order: o, Games: g}
			}
		}
	}
	if best == nil {
		return nil, fmt.Errorf("技能页没有可用的加点顺序")
	}
	return best, nil
}

func sumMap(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}
