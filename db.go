// db.go — 内嵌与外部推荐库(v2)数据结构、校验加载与英雄/图标查询索引
package main

import (
	"embed"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"

	"hexkit/internal/dbgen"
)

//go:embed reco_db.json
var recoAssets embed.FS

// ---------- DB(与 cmd/gendb 输出一致) ----------

type dbItem struct {
	Name  string   `json:"name"`
	Gold  int      `json:"gold"`
	Tags  []string `json:"tags"`
	Desc  string   `json:"desc"`
	Boots bool     `json:"boots"`
	Final bool     `json:"final"`
	Canon string   `json:"canon"`
	From  []string `json:"from"`
}

type dbRune struct {
	Name  string `json:"name"`
	Icon  string `json:"icon"`
	Style int    `json:"style"`
	Desc  string `json:"desc"`
}

type dbSpell struct {
	Name  string `json:"name"`
	Image string `json:"image"`
}

type dbAug struct {
	Name    string   `json:"name"`
	Rarity  string   `json:"rarity"`
	Tier    int      `json:"tier"`
	Desc    string   `json:"desc"`
	Icon    string   `json:"icon"`
	IconKey string   `json:"iconKey"`
	Items   []string `json:"items"`   // 描述里点名的成装(升级：中娅 → 中娅沙漏)
	Since   string   `json:"since"`   // 第一次出现的版本(新版本当天 = 当前版本 → 「新卡」)
	Changed string   `json:"changed"` // 描述最近一次变化的版本(= 当前版本 → 「本版改动」)
	// 第 1~4 屏相对平均的胜率偏差 / 各屏选取占比(gendb finishStage; 运行时 stageAdj 重新居中后加进估计)
	Stage  *[4]float64 `json:"stage"`
	StageW *[4]float64 `json:"stageW"`
	Src    string      `json:"src"` // cdragon = 只在游戏文件里(还没有描述/数据)
}

// dbCombo 社区组合(arammayhem.com, CC BY 4.0): 本英雄 + 这几张海克斯; 标签 god/strong/trap/blackTech/entertainment/bug
type dbCombo struct {
	Augs []string `json:"augs"`
	Tags []string `json:"tags"`
	ID   int      `json:"id"`
}

type statRow struct {
	IDs   []string `json:"items"`
	Games int      `json:"games"`
	PR    float64  `json:"pr"`
	WR    float64  `json:"wr"`
}

type dbRunes struct {
	Primary   int     `json:"primary"`
	Keystone  int     `json:"keystone"`
	Perks     []int   `json:"perks"`
	Secondary int     `json:"secondary"`
	SPerks    []int   `json:"sperks"`
	Shards    []int   `json:"shards"`
	PR        float64 `json:"pr"`
	WR        float64 `json:"wr"`
}

type dbVariant struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Tags     string    `json:"tags"`
	Mode     string    `json:"mode"`     // "mayhem" = 海克斯大乱斗队列统计(OP.GG); 空 = 极地大乱斗 450
	Patch    string    `json:"patch"`    // mayhem 的统计版本(新版本样本不够时是沿用的上个版本)
	SpellSrc string    `json:"spellSrc"` // 召唤师技能来源: mayhem / 450(借用)
	SkillSrc string    `json:"skillSrc"`
	Games    int       `json:"games"`
	PR       float64   `json:"pr"`
	WR       float64   `json:"wr"`
	Core     []statRow `json:"core"`
	Next     []statRow `json:"next"`
	Situ     []statRow `json:"situ"`
	Boots    []statRow `json:"boots"`
	Spells   []statRow `json:"spells"`
	Start    []statRow `json:"start"`
	Skills   *struct {
		Order []int   `json:"order"`
		Games int     `json:"games"`
		WR    float64 `json:"wr"`
	} `json:"skills"`
	Runes *dbRunes `json:"runes"`
}

type dbMeta struct {
	Patch string `json:"patch"`
	Date  string `json:"date"`
	Note  string `json:"note"`
}

type dbTrio struct {
	IDs []string `json:"ids"`
	WR  float64  `json:"wr"`
	N   int      `json:"n"`
}

type dbFeat struct {
	AP   float64 `json:"ap"`
	AD   float64 `json:"ad"`
	True float64 `json:"true"`
	Heal float64 `json:"heal"`
	CC   float64 `json:"cc"`
	Tank float64 `json:"tank"`
}

type dbChamp struct {
	ID        int            `json:"-"`
	Name      string         `json:"name"`  // 称号, 如 万花通灵
	Title     string         `json:"title"` // 名字, 如 妮蔻
	Key       string         `json:"key"`
	Class     string         `json:"class"`
	Tags      []string       `json:"tags"`
	Dmg       string         `json:"dmg"`
	Tier      int            `json:"tier"`
	ARAMWR    float64        `json:"aramWr"`
	ARAMGames int            `json:"aramGames"`
	Feat      dbFeat         `json:"feat"`
	Variants  []*dbVariant   `json:"variants"`
	ITier     map[string]int `json:"itier"`
	Aug       map[string]int `json:"aug"`
	TierSrc   string         `json:"tierSrc"` // 英雄档位来源: cnwr(由国服海克斯英雄胜率推出) / iesdev
	CNWR      float64        `json:"cnwr"`    // 国服海克斯英雄胜率(腾讯来源)
	CNPick    float64        `json:"cnpick"`
	// aramgg: 本英雄各海克斯的历史样本胜率(aramgg 客户端玩家上传, 数据源标注 WORLD)/胜率最高的三件套
	AWR      map[string][2]float64 `json:"awr"`
	AMean    float64               `json:"amean"`
	AWRPatch string                `json:"awrPatch"`
	AWRMinor map[string]string     `json:"awrMinor"` // 版本和 AWRPatch 不同的海克斯 → 它的版本
	Trios    []dbTrio              `json:"trios"`
	// arammeta 台服同口径数据(还原后的原始值) + 两来源合并估计(gendb augmodel.go; 运行时直接用, 不自己算)
	MWR    map[string][2]float64 `json:"mwr"`   // [胜率, 局数]
	MMean  float64               `json:"mmean"` // 台服英雄均值
	AEst   map[string][2]float64 `json:"aest"`  // [估计胜率, 不确定度 sd]
	ABase  float64               `json:"abase"` // 英雄基准(估计 = 基准 + 加成; 多数是国服英雄胜率)
	Combos []dbCombo             `json:"combos"`
}

type recoDB struct {
	Version   int                 `json:"version"`
	GenVer    int                 `json:"genVer"` // 生成规则版本(dbgen.GenVersion)
	Generated string              `json:"generated_at"`
	Patch     string              `json:"patch"`
	DDragon   string              `json:"ddragon"`
	StatsDate string              `json:"stats_date"`
	Sources   map[string]string   `json:"sources"`
	Items     map[string]*dbItem  `json:"items"`
	Runes     map[string]*dbRune  `json:"runes"`
	Styles    map[string]*dbRune  `json:"styles"`
	Spells    map[string]*dbSpell `json:"spells"`
	Augments  map[string]*dbAug   `json:"augments"`
	Champions map[string]*dbChamp `json:"champions"`
	// 海克斯估计(gendb augmodel.go): 每张卡的 [估计, sd] 在 dbChamp.AEst; 这里是档位先验(英雄基准 + AugTierOff[档位])
	AugTierOff   map[string]float64 `json:"augTierOff"`
	AugWRPatch   string             `json:"augWrPatch"`
	AugTWPatch   string             `json:"augTwPatch"` // arammeta 台服数据版本
	ChampTierCut []float64          `json:"champTierCut"`
	Meta         map[string]*dbMeta `json:"meta"`

	byID     map[int]*dbChamp
	byName   map[string]*dbChamp // 英文 key / 称号 / 名字 (小写)
	augNames []augNameEntry      // OCR 名字表(随这份库一起建, 不和其它版本混用)
	from     string              // 来源: 内置 / 外部文件路径(日志、托盘状态用)
}

type recoReason struct {
	Text string   `json:"text"`
	Kind string   `json:"kind"` // comp / ally / live
	Tags []string `json:"tags"`
}

// isMayhemQueue 海克斯大乱斗队列: 外服 2400, 国服 3270
func isMayhemQueue(q int) bool { return q == 2400 || q == 3270 }

// variantKey 流派选择按模式分开记: 海克斯大乱斗里选的不影响普通大乱斗, 反之亦然
func variantKey(champID int, mayhem bool) int {
	if mayhem {
		return champID + 1_000_000
	}
	return champID
}

func recoVariantFile() string { return filepath.Join(dataDir(), "reco_variants.json") }

// sanitizeDB 丢掉结构不完整的条目, 保证后续代码不用到处判空; 返回剩余英雄数
func sanitizeDB(db *recoDB) int {
	if db.Items == nil {
		db.Items = map[string]*dbItem{}
	}
	if db.Runes == nil {
		db.Runes = map[string]*dbRune{}
	}
	if db.Styles == nil {
		db.Styles = map[string]*dbRune{}
	}
	if db.Spells == nil {
		db.Spells = map[string]*dbSpell{}
	}
	if db.Augments == nil {
		db.Augments = map[string]*dbAug{}
	}
	for k, v := range db.Items {
		if v == nil {
			delete(db.Items, k)
		}
	}
	for k, v := range db.Augments {
		if v == nil {
			delete(db.Augments, k)
		}
	}
	cleanRows := func(rows []statRow, n int) []statRow {
		out := rows[:0]
		for _, r := range rows {
			if len(r.IDs) >= n {
				out = append(out, r)
			}
		}
		return out
	}
	for sid, c := range db.Champions {
		id, err := strconv.Atoi(sid)
		if c == nil || err != nil || id <= 0 {
			delete(db.Champions, sid)
			continue
		}
		if c.ITier == nil {
			c.ITier = map[string]int{}
		}
		if c.Aug == nil {
			c.Aug = map[string]int{}
		}
		for k, t := range c.Aug {
			if t <= 0 || db.Augments[k] == nil {
				delete(c.Aug, k)
			}
		}
		for k, w := range c.AWR {
			if db.Augments[k] == nil || !(w[0] > 0 && w[0] < 1 && w[1] >= 1) {
				delete(c.AWR, k)
			}
		}
		if !(c.AMean > 0 && c.AMean < 1) {
			c.AMean, c.AWR = 0, nil
		}
		for k, w := range c.MWR {
			if db.Augments[k] == nil || !(w[0] > 0 && w[0] < 1 && w[1] >= 1) {
				delete(c.MWR, k)
			}
		}
		for k, e := range c.AEst {
			if db.Augments[k] == nil || !(e[0] > 0 && e[0] < 1 && e[1] > 0 && e[1] < 0.1) {
				delete(c.AEst, k)
			}
		}
		if !(c.ABase > 0 && c.ABase < 1) || len(c.AEst) == 0 {
			c.ABase, c.AEst = 0, nil // 没有估计就不用胜率排序(退回档位)
		}
		cbs := c.Combos[:0]
		for _, cb := range c.Combos {
			ok := len(cb.Augs) > 0
			for _, a := range cb.Augs {
				ok = ok && db.Augments[a] != nil
			}
			if ok {
				cbs = append(cbs, cb)
			}
		}
		c.Combos = cbs
		ts := c.Trios[:0]
		for _, t := range c.Trios {
			if len(t.IDs) == 3 && t.N > 0 && t.WR > 0 && t.WR < 1 {
				ts = append(ts, t)
			}
		}
		c.Trios = ts
		vs := c.Variants[:0]
		for _, v := range c.Variants {
			if v == nil {
				continue
			}
			v.Core = cleanRows(v.Core, 1)
			v.Next = cleanRows(v.Next, 1)
			v.Situ = cleanRows(v.Situ, 1)
			v.Boots = cleanRows(v.Boots, 1)
			v.Start = cleanRows(v.Start, 1)
			v.Spells = cleanRows(v.Spells, 2)
			if v.Skills != nil && len(v.Skills.Order) == 0 {
				v.Skills = nil
			}
			vs = append(vs, v)
		}
		c.Variants = vs
	}
	return len(db.Champions)
}

// dbPtr 当前推荐库(整份不可变快照): 自更新只在空闲时整份替换, 读的一方每个任务开头取一次 curDB()
var dbPtr atomic.Pointer[recoDB]

func curDB() *recoDB { return dbPtr.Load() }

func setDB(db *recoDB) {
	if db != nil {
		dbPtr.Store(db)
	}
}

type augNameEntry struct{ id, norm string }

func recoLoadDB() *recoDB {
	raw, _ := recoAssets.ReadFile("reco_db.json")
	var db recoDB
	if err := json.Unmarshal(raw, &db); err != nil {
		logf("reco: 内嵌 DB 解析失败: %v", err)
		return nil
	}
	sanitizeDB(&db)
	db.from = "内置"
	// 外部库(更新写在数据目录): 正式库和 .prev 里同一生成规则版本、结构有效、最新的那份; 都不比内置新就用内置
	for _, ext := range []string{filepath.Join(dataDir(), "reco_db.json"), filepath.Join(dataDir(), "reco_db.json.prev")} {
		x := loadDBFile(ext)
		if x == nil {
			continue
		}
		if x.GenVer == dbgen.GenVersion && x.Generated > db.Generated {
			db = *x
			db.from = ext
			continue
		}
		logf("reco: 外部 DB %s(规则版本 %d, 生成 %s)不比当前选中的新或规则版本不符(需 %d), 忽略", ext, x.GenVer, x.Generated, dbgen.GenVersion)
	}
	if db.from != "内置" {
		logf("reco: 使用外部 DB %s(生成 %s)", db.from, db.Generated)
	}
	finishDB(&db, db.from)
	logf("reco: DB 载入 %d 英雄 %d 装备 %d 强化 (统计 %s / %s, 生成 %s)",
		len(db.Champions), len(db.Items), len(db.Augments), db.Patch, db.StatsDate, db.Generated)
	return &db
}

// finishDB 建这份库的索引(OCR 名字表、按 id/名字查英雄); 建好后整份只读
func finishDB(db *recoDB, from string) {
	db.from = from
	db.augNames = nil
	for id, a := range db.Augments {
		db.augNames = append(db.augNames, augNameEntry{id, normName(a.Name)})
	}
	sort.Slice(db.augNames, func(a, b int) bool { return db.augNames[a].id < db.augNames[b].id })
	db.byID = map[int]*dbChamp{}
	db.byName = map[string]*dbChamp{}
	for sid, c := range db.Champions {
		c.ID, _ = strconv.Atoi(sid)
		db.byID[c.ID] = c
		for _, n := range []string{c.Key, c.Name, c.Title} {
			if n != "" {
				db.byName[strings.ToLower(n)] = c
			}
		}
	}
}

// loadDBFile 读一个外部库文件; 解析失败或结构无效返回 nil
func loadDBFile(path string) *recoDB {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var x recoDB
	if err := json.Unmarshal(b, &x); err != nil {
		logf("reco: 外部 DB %s 解析失败: %v", path, err)
		return nil
	}
	if x.Version != 2 || sanitizeDB(&x) < 100 {
		logf("reco: 外部 DB %s 结构无效", path)
		return nil
	}
	return &x
}

func recoInit() {
	setDB(recoLoadDB())
	session.InitVariants()
	if curDB() != nil {
		go lcuWatchLoop()
	}
}

// ---------- 小工具 ----------

func champByID(id int) *dbChamp {
	if curDB() == nil {
		return nil
	}
	return curDB().byID[id]
}

func champDisplay(id int) string {
	if c := champByID(id); c != nil {
		return c.Title
	}
	return ""
}

func resolveChamp(s string) *dbChamp {
	s = strings.TrimSpace(s)
	if s == "" || curDB() == nil {
		return nil
	}
	if n, err := strconv.Atoi(s); err == nil {
		return curDB().byID[n]
	}
	return curDB().byName[strings.ToLower(s)]
}

func parseIDList(s string) []int {
	out := []int{}
	for _, p := range strings.Split(s, ",") {
		if n, err := strconv.Atoi(strings.TrimSpace(p)); err == nil && n > 0 {
			out = append(out, n)
		}
	}
	return out
}

func ddURL(path string) string { return "/img/dd/" + path }

func champIcon(c *dbChamp) string {
	return ddURL(curDB().DDragon + "/img/champion/" + c.Key + ".png")
}

func itemIcon(id string) string {
	return ddURL(curDB().DDragon + "/img/item/" + id + ".png")
}

func runeIcon(r *dbRune) string {
	switch {
	case strings.HasPrefix(r.Icon, "img:"):
		return ddURL("img/" + strings.TrimPrefix(r.Icon, "img:"))
	case strings.HasPrefix(r.Icon, "cd:"):
		return "/img/cd/plugins/rcp-be-lol-game-data/global/default/v1/perk-images/statmods/" + strings.TrimPrefix(r.Icon, "cd:")
	}
	return ""
}

func champBrief(id int) map[string]any {
	c := champByID(id)
	if c == nil {
		return map[string]any{"id": id}
	}
	return map[string]any{"id": id, "name": c.Name, "title": c.Title, "key": c.Key, "icon": champIcon(c),
		"tier": c.Tier, "class": c.Class, "dmg": c.Dmg,
		"heal": c.Feat.Heal >= healCut, "cc": c.Feat.CC >= ccCut, "tank": c.Feat.Tank >= tankCut}
}

func briefList(ids []int) []map[string]any {
	out := []map[string]any{}
	for _, id := range ids {
		if id > 0 {
			out = append(out, champBrief(id))
		}
	}
	return out
}
