// static.go — 装备、符文、召唤师技能、英雄静态数据及海克斯列表/图标抓取组装
package dbgen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"hexkit/internal/atomicfile"
)

// ---------- 装备 ----------

var tagMap = map[string]string{
	"Health": "hp", "Damage": "ad", "SpellDamage": "ap", "AbilityHaste": "haste", "CooldownReduction": "haste",
	"Armor": "armor", "SpellBlock": "mr", "NonbootsMovement": "ms", "AttackSpeed": "aspd",
	"ManaRegen": "mana", "Mana": "mana", "OnHit": "onhit", "CriticalStrike": "crit",
	"ArmorPenetration": "armpen", "MagicPenetration": "mpen", "Active": "active",
	"LifeSteal": "vamp", "SpellVamp": "vamp", "Tenacity": "tenacity", "Aura": "aura", "Slow": "slow",
	"HealthRegen": "hpregen", "Boots": "boots",
}

var statMap = map[string]string{
	"FlatHPPoolMod": "hp", "FlatPhysicalDamageMod": "ad", "FlatMagicDamageMod": "ap",
	"FlatArmorMod": "armor", "FlatSpellBlockMod": "mr", "PercentAttackSpeedMod": "aspd",
	"FlatCritChanceMod": "crit", "PercentLifeStealMod": "vamp", "FlatMPPoolMod": "mana",
}

var descKW = []struct {
	re  *regexp.Regexp
	tag string
}{
	{regexp.MustCompile(`重伤`), "grievous"},
	{regexp.MustCompile(`治疗和护盾强度|治疗与护盾强度`), "healshield"},
	{regexp.MustCompile(`救主灵刃|灵液护盾|获得\s*魔法护盾|魔法伤害护盾|为你提供.{0,12}护盾|提供一个.{0,12}护盾|转化为\s*护盾值|为附近友军提供.{0,16}护盾`), "shield"},
	{regexp.MustCompile(`穿甲|护甲穿透`), "armpen"},
	{regexp.MustCompile(`法术穿透|魔法穿透|无视目标\s*\d+%\s*的\s*魔法抗性`), "mpen"},
	{regexp.MustCompile(`凝滞|无敌`), "stasis"},
	{regexp.MustCompile(`韧性`), "tenacity"},
	{regexp.MustCompile(`全能吸血|生命偷取`), "vamp"},
	{regexp.MustCompile(`减速`), "slow"},
	{regexp.MustCompile(`攻击特效`), "onhit"},
	{regexp.MustCompile(`(目标|敌人|敌方英雄)(的)?\s*(最大|当前|已损失)生命值|\d+%\s*最大生命值的(魔法|物理|真实)伤害|敌方英雄的额外生命值`), "pctdmg"},
	{regexp.MustCompile(`护甲降低|降低.{0,6}护甲|护甲削减`), "armpen"},
	{regexp.MustCompile(`法术护盾|魔法护盾`), "spellshield"},
}

var tagRE = regexp.MustCompile(`<[^>]+>`)
var spaceRE = regexp.MustCompile(`\s+`)
var iconRE = regexp.MustCompile(`%i:[A-Za-z]+%`)

func plain(s string) string {
	s = strings.ReplaceAll(s, "<br>", " ")
	s = iconRE.ReplaceAllString(s, "") // 游戏内图标占位符, 如 %i:scaleAD%
	s = tagRE.ReplaceAllString(s, " ")
	return strings.TrimSpace(spaceRE.ReplaceAllString(s, " "))
}

func onMap12(it *ddItem) bool {
	return it.Maps["12"] && it.Gold.Purchasable && it.Gold.Total > 0 && it.RequiredChampion == "" &&
		it.RequiredAlly == "" && !it.Consumed
}

func itemTagsOf(it *ddItem) (tags []string, boots bool) {
	m := map[string]bool{}
	for _, t := range it.Tags {
		if v, ok := tagMap[t]; ok {
			m[v] = true
		}
	}
	for s, v := range it.Stats {
		if name, ok := statMap[s]; ok && v != 0 {
			m[name] = true
		}
	}
	desc := plain(it.Description)
	for _, kw := range descKW {
		if kw.re.MatchString(desc) {
			m[kw.tag] = true
		}
	}
	boots = m["boots"]
	delete(m, "boots")
	for t := range m {
		tags = append(tags, t)
	}
	sort.Strings(tags)
	return tags, boots
}

func mergeItemTags(a, b []string) []string {
	m := map[string]bool{}
	for _, t := range a {
		m[t] = true
	}
	for _, t := range b {
		m[t] = true
	}
	out := make([]string, 0, len(m))
	for t := range m {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

func buildItemsFromDD(db *outDB, rawData map[string]*ddItem) (int, int) {
	// 规范 id: 同名装备优先用基础 id(4 位), 其次 ARAM 专属变体(12xxxx); 77xxxx 是另一套旧版商店, 只做别名
	byName := map[string][]string{}
	for id, it := range rawData {
		if onMap12(it) {
			byName[it.Name] = append(byName[it.Name], id)
		}
	}
	rank := func(id string) int {
		switch {
		case len(id) <= 4:
			return 0
		case strings.HasPrefix(id, "12"):
			return 1
		case strings.HasPrefix(id, "77"):
			return 9
		}
		return 5
	}
	canon := map[string]string{}
	for _, ids := range byName {
		sort.Slice(ids, func(a, b int) bool {
			if rank(ids[a]) != rank(ids[b]) {
				return rank(ids[a]) < rank(ids[b])
			}
			return ids[a] < ids[b]
		})
		for _, id := range ids {
			canon[id] = ids[0]
		}
	}
	for id, it := range rawData {
		if !onMap12(it) {
			continue
		}
		tl, boots := itemTagsOf(it)
		desc := plain(it.Description)
		// 成装: 不能再合成(或只能合成进本地图买不到的), 且 >= 2000 金; 二级鞋例外
		final := true
		for _, into := range it.Into {
			if x := rawData[into]; x != nil && onMap12(x) {
				final = false
			}
		}
		if boots {
			final = final && len(it.From) > 0
		} else if it.Gold.Total < 2000 {
			final = false
		}
		if rank(id) == 9 {
			final = false
		}
		o := &outItem{Name: it.Name, Gold: it.Gold.Total, Tags: tl, Desc: truncRunes(desc, 90),
			Boots: boots, Final: final, From: it.From}
		if c := canon[id]; c != id {
			o.Canon = c
			o.Final = false
		}
		db.Items[id] = o
	}
	// 叠满层后变身的装备(炽天使之拥/魔切/末日寒冬等)商店里买不到, 局内出现时按前身算「已有」,
	// 并把变身形态的新增能力标签(如炽天使/末日寒冬的护盾、魔切的攻击特效)合并回前身规范装备与别名
	alias := 0
	for id, it := range rawData {
		if db.Items[id] != nil || it.SpecialRecipe == 0 || !it.Maps["12"] {
			continue
		}
		src := strconv.Itoa(it.SpecialRecipe)
		base := db.Items[src]
		if base == nil {
			continue
		}
		c := src
		if base.Canon != "" {
			c = base.Canon
		}
		canonItem := db.Items[c]
		tags := base.Tags
		if !strings.HasPrefix(id, "77") {
			tTags, _ := itemTagsOf(it)
			tags = mergeItemTags(canonItem.Tags, tTags)
			canonItem.Tags = tags
		}
		db.Items[id] = &outItem{Name: it.Name, Gold: base.Gold, Tags: tags, Desc: truncRunes(plain(it.Description), 90), Canon: c}
		alias++
	}
	nFinal := 0
	for _, it := range db.Items {
		if it.Final {
			nFinal++
		}
	}
	return nFinal, alias
}

func (g *generator) buildItems(db *outDB, ver string) {
	var raw struct {
		Data map[string]*ddItem `json:"data"`
	}
	must(g.fetchJSON(ddBase+"cdn/"+ver+"/data/zh_CN/item.json", &raw))
	n, alias := buildItemsFromDD(db, raw.Data)
	log.Printf("装备: 嚎哭深渊可购 %d 件, 其中成装 %d 件, 变身装备别名 %d 件", len(db.Items)-alias, n, alias)
}

func truncRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// ---------- 符文 / 召唤师技能 ----------

func (g *generator) buildRunes(db *outDB, ver string) {
	var styles []struct {
		ID    int    `json:"id"`
		Name  string `json:"name"`
		Icon  string `json:"icon"`
		Slots []struct {
			Runes []struct {
				ID        int    `json:"id"`
				Name      string `json:"name"`
				Icon      string `json:"icon"`
				ShortDesc string `json:"shortDesc"`
			} `json:"runes"`
		} `json:"slots"`
	}
	must(g.fetchJSON(ddBase+"cdn/"+ver+"/data/zh_CN/runesReforged.json", &styles))
	for _, s := range styles {
		db.Styles[strconv.Itoa(s.ID)] = &outRune{Name: s.Name, Icon: "img:" + s.Icon}
		for _, sl := range s.Slots {
			for _, r := range sl.Runes {
				db.Runes[strconv.Itoa(r.ID)] = &outRune{Name: r.Name, Icon: "img:" + r.Icon, Style: s.ID,
					Desc: truncRunes(plain(r.ShortDesc), 80)}
			}
		}
	}
	// 属性碎片(ddragon 没有), 图标走 CommunityDragon
	shards := map[int][2]string{
		5008: {"适应之力", "statmodsadaptiveforceicon"}, 5005: {"攻击速度", "statmodsattackspeedicon"},
		5007: {"技能急速", "statmodscdrscalingicon"}, 5010: {"移动速度", "statmodsmovementspeedicon"},
		5001: {"成长生命值", "statmodshealthscalingicon"}, 5011: {"生命值", "statmodshealthplusicon"},
		5013: {"韧性与减速抗性", "statmodstenacityicon"}, 5002: {"护甲", "statmodsarmoricon"},
		5003: {"魔法抗性", "statmodsmagicresicon"},
	}
	for id, s := range shards {
		db.Runes[strconv.Itoa(id)] = &outRune{Name: s[0], Icon: "cd:" + s[1] + ".png"}
	}
}

func (g *generator) buildSpells(db *outDB, ver string) {
	var raw struct {
		Data map[string]struct {
			Key   string `json:"key"`
			Name  string `json:"name"`
			Image struct {
				Full string `json:"full"`
			} `json:"image"`
		} `json:"data"`
	}
	must(g.fetchJSON(ddBase+"cdn/"+ver+"/data/zh_CN/summoner.json", &raw))
	for _, s := range raw.Data {
		db.Spells[s.Key] = &outSpell{Name: s.Name, Image: s.Image.Full}
	}
}

// ---------- 英雄静态 ----------

func (g *generator) loadChampions(ver string) map[string]*ddChamp {
	var raw struct {
		Data map[string]*ddChamp `json:"data"`
	}
	must(g.fetchJSON(ddBase+"cdn/"+ver+"/data/zh_CN/champion.json", &raw))
	out := map[string]*ddChamp{}
	for _, c := range raw.Data {
		out[c.Key] = c
	}
	log.Printf("英雄: %d", len(out))
	return out
}

// ---------- 海克斯强化 ----------

func (g *generator) buildAugments(db *outDB) map[string]bool {
	var lib map[string]*aramggAug
	must(g.fetchJSON(aramggJS, &lib))
	var tiers struct {
		Data []struct {
			AugmentID string `json:"augment_id"`
			Patch     string `json:"patch"`
			Dt        string `json:"dt"`
			Stats     struct {
				Tier int `json:"tier"`
			} `json:"stats"`
		} `json:"data"`
	}
	must(g.fetchJSON(iesBase+"aram_mayhem_augments", &tiers))
	gt := map[string]int{}
	for _, t := range tiers.Data {
		gt[t.AugmentID] = t.Stats.Tier
		if db.Patch == "" {
			db.Patch, db.StatsDate = t.Patch, t.Dt
		}
	}
	iconDir := filepath.Join(g.opt.Out, "assets", "augicons")
	_ = os.MkdirAll(iconDir, 0o755)
	keep := map[string]bool{}
	ic := newAugIcons(iconDir, g.fetchAugIcon)
	enabled := map[string]bool{}
	augmap := map[string]map[string]string{}
	// 先算游戏文件目录和删卡集合: 已经被游戏文件移除/停用的卡直接跳过, 避免无谓请求图标(如 2108 主玩辅助每次 4 次 404)
	cd, cdErr := g.cdragonAugments()
	// 删掉的卡 = 以前累计的 + 上一份库的目录里有、这次原始目录里没有的(目录明显不完整时不新增删除)。
	// 游戏文件今天下载失败时照样按以前累计的删(否则 aramgg 还挂着的删掉的卡会回来), 目录沿用上一份的, 明天还能接着比
	removed := map[string]bool{}
	old := g.loadOldDB()
	if old != nil {
		for _, id := range old.Removed {
			removed[id] = true
		}
	}
	if cdErr != nil {
		log.Printf("游戏文件海克斯目录不可用(只用 aramgg 列表, 按上一份库累计的删卡 %d 张): %v", len(removed), cdErr)
		if old != nil {
			db.Catalog = old.Catalog
		}
	} else {
		for id := range g.cd.all {
			db.Catalog = append(db.Catalog, id)
		}
		sort.Strings(db.Catalog)
		if old != nil && len(old.Catalog) >= 100 {
			var add []string
			for _, id := range old.Catalog {
				if !g.cd.all[id] {
					add = append(add, id)
				}
			}
			switch {
			case len(g.cd.all) < len(old.Catalog)*85/100 || len(add) > 30:
				log.Printf("游戏文件海克斯目录 %d 张, 比上一份(%d 张)少太多或删得太多(%d), 可能没读全: 这次不认定删卡", len(g.cd.all), len(old.Catalog), len(add))
			default:
				for _, id := range add {
					removed[id] = true
				}
			}
		}
		for id := range removed {
			if g.cd.all[id] { // 又回来了(重新启用)
				delete(removed, id)
			}
		}
		for id := range g.cd.goh { // 乐队专属选择: 不管哪个来源收进来的都去掉
			removed[id] = true
		}
		for id := range g.cd.off { // 游戏文件里停用的卡(aramgg 列表可能还挂着): 不进卡池, 以后重新启用会回到 all, 下次自动恢复
			removed[id] = true
		}
	}
	for id := range removed {
		db.Removed = append(db.Removed, id)
	}
	sort.Strings(db.Removed)
	// 游戏文件目录可用时, 以 kiwi.bin 为权威卡池白名单: 过滤 aramgg 列表里从未进过海克斯大乱斗的幽灵/竞技场卡(如 7001~7015)
	skip := map[string]bool{}
	for id := range removed {
		skip[id] = true
	}
	if cdErr == nil && len(g.cd.all) >= 100 {
		for id := range lib {
			if !g.cd.all[id] {
				skip[id] = true
			}
		}
	}
	gone := applyAramggAugs(db, lib, gt, skip, enabled, augmap, keep, ic.get)
	if len(gone) > 0 {
		sort.Strings(gone)
		log.Printf("游戏文件里已经没有/不是三选一卡池的海克斯 %d 张, 去掉: %s", len(gone), strings.Join(gone, "、"))
	}
	nCD := 0
	for id, a := range cd {
		if db.Augments[id] != nil || removed[id] {
			continue
		}
		o := &outAug{Name: a.Name, Rarity: a.Rarity, Tier: gt[id], Src: "cdragon"}
		if a.Icon != "" {
			o.IconKey = strings.TrimSuffix(a.Icon, ".png")
			if err := ic.get(id, a.Icon); err == nil {
				fn := id + ".png"
				keep[fn] = true
				o.Icon = "augicons/" + fn
				augmap[id] = map[string]string{"name": a.Name, "icon": o.Icon, "rarity": a.Rarity, "iconKey": o.IconKey}
			}
		}
		db.Augments[id] = o
		enabled[id] = true
		nCD++
	}
	// 清理旧图标与废弃的 iconKey 记录
	if ents, err := os.ReadDir(iconDir); err == nil {
		for _, e := range ents {
			if !keep[e.Name()] {
				_ = os.Remove(filepath.Join(iconDir, e.Name()))
			}
		}
	}
	if ic.pruneKeys(keep) {
		must(ic.save())
	}
	b, _ := json.MarshalIndent(augmap, "", " ")
	must(atomicfile.WriteNoSync(filepath.Join(g.opt.Out, "assets", "augmap.json"), b))
	nOn := 0
	for _, on := range enabled {
		if on {
			nOn++
		}
	}
	log.Printf("强化: 启用 %d 个(其中游戏文件补充 %d 个), 图标 %d 张(沿用已有的 %d 张), 全局 tier %d 条", nOn, nCD, len(keep), ic.reused, len(gt))
	return enabled
}

// applyAramggAugs 收录 aramgg 列表中启用且未从游戏文件卡池移除的海克斯; 返回被跳过(已移除)的卡名
func applyAramggAugs(db *outDB, lib map[string]*aramggAug, gt map[string]int, removed, enabled map[string]bool, augmap map[string]map[string]string, keep map[string]bool, getIcon func(id, icon string) error) []string {
	rar := map[int]string{0: "silver", 1: "gold", 2: "prismatic"}
	var gone []string
	for id, a := range lib {
		if a == nil || !a.Enabled {
			continue
		}
		r, ok := rar[a.Rarity]
		if !ok {
			continue
		}
		if removed[id] {
			gone = append(gone, a.DisplayName)
			continue
		}
		enabled[id] = true
		o := &outAug{Name: a.DisplayName, Rarity: r, Tier: gt[id], Desc: truncRunes(plain(a.Description), 140),
			Items: augItems(db, a.DisplayName, a.Description+"\n"+a.Tooltip)}
		icon := strings.ToLower(a.IconLarge)
		if icon != "" {
			o.IconKey = strings.TrimSuffix(icon, ".png")
			if err := getIcon(id, icon); err == nil {
				fn := id + ".png"
				keep[fn] = true
				o.Icon = "augicons/" + fn
				augmap[id] = map[string]string{"name": a.DisplayName, "icon": o.Icon, "rarity": r, "iconKey": o.IconKey}
			} else {
				log.Printf("  强化图标缺失 %s %s: %v", id, a.DisplayName, err)
			}
		}
		db.Augments[id] = o
	}
	return gone
}

// augIcons 海克斯图标: 输出目录里已有这张卡的图标、图标文件名(iconKey)没变、而且没到期(30 天 + 按卡 id 错开 0~9 天), 就直接用,
// 不下载; 到期了才重新下载, 下载失败也沿用旧的; 一次生成里下载图标超过 10 分钟后, 已有的到期图标也先沿用(下次再刷)。
// 以前每天按 3 天的缓存重下: 2026-11-13 CDragon 很慢(每张 20~80 秒), 258 张缓存同时过期, 一次生成要 3 小时、超过 90 分钟上限被杀。
// 磁盘上每张图标对应哪个 iconKey 记在 assets/augicon_keys.json: 换图标时先删记录、再写图标、最后记新 key, 中途被杀下次会重下,
// 不会出现「新图标 + 旧 key」(没有这个文件时从上一份 augmap.json 起步)
type augIcons struct {
	dir     string
	keyFile string
	keys    map[string]string // 卡 id → 磁盘上这张图标的 iconKey
	reused  int
	spent   time.Duration
	fetchFn func(string) ([]byte, error)
}

// augIconBudget 一次生成里下载图标(到期刷新)的总时间
const augIconBudget = 10 * time.Minute

func newAugIcons(dir string, fetchFn func(string) ([]byte, error)) *augIcons {
	a := &augIcons{
		dir:     dir,
		keyFile: filepath.Join(filepath.Dir(dir), "augicon_keys.json"),
		keys:    map[string]string{},
		fetchFn: fetchFn,
	}
	if b, err := os.ReadFile(a.keyFile); err == nil && json.Unmarshal(b, &a.keys) == nil && a.keys != nil {
		return a
	}
	a.keys = map[string]string{}
	var m map[string]map[string]string
	if b, err := os.ReadFile(filepath.Join(filepath.Dir(dir), "augmap.json")); err == nil && json.Unmarshal(b, &m) == nil {
		for id, v := range m {
			if v["iconKey"] != "" {
				a.keys[id] = v["iconKey"]
			}
		}
	}
	return a
}

func (a *augIcons) save() error {
	b, err := json.Marshal(a.keys)
	if err != nil {
		return err
	}
	return atomicfile.WriteNoSync(a.keyFile, b)
}

func (a *augIcons) pruneKeys(keep map[string]bool) bool {
	changed := false
	for id := range a.keys {
		if !keep[id+".png"] {
			delete(a.keys, id)
			changed = true
		}
	}
	return changed
}

// get 保证输出目录里有这张卡的图标(id.png); err != nil 表示没有可用的图标
func (a *augIcons) get(id, name string) error {
	key := strings.TrimSuffix(name, ".png")
	p := filepath.Join(a.dir, id+".png")
	st, serr := os.Stat(p)
	same := serr == nil && st.Size() > 0 && a.keys[id] == key
	if same {
		life := time.Duration(30+crc32.ChecksumIEEE([]byte(id))%10) * 24 * time.Hour
		if time.Since(st.ModTime()) < life || a.spent > augIconBudget {
			a.reused++
			return nil
		}
	}
	if a.fetchFn == nil {
		if same {
			a.reused++
			return nil
		}
		return fmt.Errorf("未配置图标下载器")
	}
	t0 := time.Now()
	b, err := a.fetchFn(name)
	a.spent += time.Since(t0)
	if err != nil {
		if same {
			a.reused++
			return nil
		}
		return err
	}
	// 写盘失败就中止整次生成: 不能让后面的清理把还能用的旧图标删掉
	delete(a.keys, id)
	must(a.save())
	must(atomicfile.WriteNoSync(p, b))
	a.keys[id] = key
	must(a.save())
	return nil
}

// fetchAugIcon 下载强化大图标(kiwi 目录优先, 回退 cherry), 缩到 64×64 RGBA
func (g *generator) fetchAugIcon(name string) ([]byte, error) {
	var raw []byte
	var err error
	names := []string{name}
	if small := strings.Replace(name, "_large.", "_small.", 1); small != name { // 4.0 的新卡游戏文件里只有 64×64 小图标
		names = append(names, small)
	}
try:
	for _, n := range names {
		for _, dir := range []string{"kiwi", "cherry"} {
			if raw, err = g.fetch(cdBase + dir + "/augments/icons/" + n); err == nil {
				break try
			}
		}
	}
	if err != nil {
		return nil, err
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	small := downscale(img, 64)
	var buf bytes.Buffer
	if err := png.Encode(&buf, small); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// downscale 区域平均缩放(预乘 alpha 空间), 输出 NRGBA
func downscale(src image.Image, n int) *image.NRGBA {
	b := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := 0; y < n; y++ {
		y0, y1 := b.Min.Y+y*b.Dy()/n, b.Min.Y+(y+1)*b.Dy()/n
		for x := 0; x < n; x++ {
			x0, x1 := b.Min.X+x*b.Dx()/n, b.Min.X+(x+1)*b.Dx()/n
			var r, g, bb, a, cnt float64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					pr, pg, pb, pa := src.At(sx, sy).RGBA() // 预乘
					r += float64(pr)
					g += float64(pg)
					bb += float64(pb)
					a += float64(pa)
					cnt++
				}
			}
			if cnt == 0 || a == 0 {
				continue
			}
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(math.Min(255, r/a*255)), G: uint8(math.Min(255, g/a*255)),
				B: uint8(math.Min(255, bb/a*255)), A: uint8(a / cnt / 257),
			})
		}
	}
	return dst
}
