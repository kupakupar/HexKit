// reco.go — 推荐引擎: 本地 DB(v2) + 阵容分析 + LCU 选人状态
//
// 数据流:
//
//	LCU(选人/板凳/摇骰) + liveclientdata(局内阵容/出装) → reco 状态
//	reco_db.json(cmd/gendb 生成: 流派/核心/情境/符文/技能/海克斯 tier)
//	→ 阵容规则加权 → /reco/build → 前端
package main

import (
	"sync/atomic"

	"embed"
	"encoding/json"
	"fmt"
	"hexkit/internal/dbgen"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"hexkit/internal/atomicfile"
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

// ---------- 运行时状态 ----------

type benchChamp struct {
	ID       int  `json:"id"`
	Priority bool `json:"priority,omitempty"`
}

var reco struct {
	sync.Mutex
	phase     string // "" / Lobby / ChampSelect / InProgress / EndOfGame ...
	queueID   int
	gameMode  string // KIWI = 海克斯大乱斗
	myChamp   int
	ally      []int
	enemy     []int
	bench     []benchChamp
	benchOn   bool
	rerolls   int            // 剩余摇骰次数
	rerollOK  bool           // 当前模式可摇
	inGame    bool           // 在局内 = 客户端显示对局中 或 liveclientdata 可达
	liveOK    bool           // liveclientdata(2999) 可达
	lcuInGame bool           // LCU gameflow 处于 InProgress
	gameID    int64          // 当前对局 id(LCU)
	variant   map[int]string // 手动选的流派, key = variantKey(英雄, 是否海克斯大乱斗)
	lcuErr    string
	devHold   bool // -dev 注入的状态, 轮询不覆盖
	// 局内实时加权(live.go)
	liveBoost   map[string]float64
	liveReasons []recoReason
	liveDmg     bool        // 局内已按各人发育加权算了对面伤害类型(阵容分析里按英雄平均的那条不再用)
	myDeaths    int         // 本局自己的阵亡(出装风格用)
	liveThreat  *liveThreat // 局内威胁(live.go analyzeLive)
	avgDeaths   float64     // 本局全场平均阵亡
	// 自己的局内状态(liveclientdata): 装备、金币、等级 → 实时出装
	myItems   []int
	myItemsOK bool // 局内数据里认出了自己(否则 myItems 为空不代表没买装备)
	myGold    float64
	myLevel   int
	myAbil    [4]string // Q/W/E/R 的技能名(局内接口, 游戏语言)
	myDead    bool      // 自己阵亡中(局内接口 isDead)
	gameTime  float64
	mapNumber int // 局内接口给的地图编号(血包位置按 分辨率+地图 记)
	liveAt    time.Time
	augPicked []string // 本局已选的海克斯(按点击推断)
}

type recoReason struct {
	Text string   `json:"text"`
	Kind string   `json:"kind"` // comp / ally / live
	Tags []string `json:"tags"`
}

// isMayhemQueue 海克斯大乱斗队列: 外服 2400, 国服 3270
func isMayhemQueue(q int) bool { return q == 2400 || q == 3270 }

// recoMayhemLocked 当前对局/房间是不是海克斯大乱斗(调用方持 reco 锁)
func recoMayhemLocked() bool { return reco.gameMode == "KIWI" || isMayhemQueue(reco.queueID) }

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
	reco.variant = map[int]string{}
	if b, err := os.ReadFile(recoVariantFile()); err == nil {
		_ = json.Unmarshal(b, &reco.variant)
	}
	if reco.variant == nil { // 文件内容是 null 时 Unmarshal 会把 map 置空
		reco.variant = map[int]string{}
	}
	if curDB() != nil {
		go lcuWatchLoop()
	}
}

func recoSaveVariants() {
	_ = atomicfile.WriteJSON(recoVariantFile(), reco.variant, "")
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

// ---------- HTTP ----------

func handleReco(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	path := strings.TrimPrefix(r.URL.Path, "/reco/")
	q := r.URL.Query()
	db := curDB()
	if db == nil {
		w.WriteHeader(503)
		w.Write([]byte(`{"error":"推荐库未载入"}`))
		return
	}
	enc := json.NewEncoder(w)

	switch path {
	case "health":
		enc.Encode(map[string]any{"ok": true, "patch": db.Patch, "ddragon": db.DDragon,
			"generated": db.Generated, "statsDate": db.StatsDate, "sources": db.Sources,
			"champions": len(db.Champions), "augments": len(db.Augments), "dev": *flagDev})

	case "state":
		enc.Encode(recoStateJSON())

	case "build":
		champ := resolveChamp(q.Get("champ"))
		if champ == nil {
			w.WriteHeader(404)
			enc.Encode(map[string]any{"error": "没找到这个英雄"})
			return
		}
		vid := q.Get("variant")
		reco.Lock()
		mayhem := recoMayhemLocked()
		if vid == "" {
			vid = reco.variant[variantKey(champ.ID, mayhem)]
		}
		enemy, ally := parseIDList(q.Get("enemy")), parseIDList(q.Get("ally"))
		if !q.Has("enemy") && reco.myChamp == champ.ID {
			enemy = append([]int(nil), reco.enemy...)
		}
		if !q.Has("ally") && reco.myChamp == champ.ID {
			ally = append([]int(nil), reco.ally...)
		}
		live := reco.myChamp == champ.ID && reco.inGame
		reco.Unlock()
		enc.Encode(buildResponse(champ, vid, ally, enemy, live, mayhem))

	case "select": // 记住流派选择
		champ := resolveChamp(q.Get("champ"))
		if v := q.Get("variant"); champ != nil && v != "" {
			func() {
				reco.Lock()
				defer reco.Unlock()
				reco.variant[variantKey(champ.ID, recoMayhemLocked())] = v
				recoSaveVariants()
			}()
		}
		enc.Encode(map[string]any{"ok": true})

	case "champs": // 搜索/板凳用的英雄清单
		out := []map[string]any{}
		for _, c := range db.Champions {
			out = append(out, map[string]any{"id": c.ID, "name": c.Name, "title": c.Title, "key": c.Key,
				"icon": champIcon(c), "tier": c.Tier, "class": c.Class, "wr": c.ARAMWR})
		}
		sort.Slice(out, func(a, b int) bool { return out[a]["id"].(int) < out[b]["id"].(int) })
		enc.Encode(map[string]any{"champs": out})

	case "augs": // 海克斯图鉴(全部启用的强化)
		out := []map[string]any{}
		for id, a := range db.Augments {
			out = append(out, augJSON(id, a, 0))
		}
		sort.Slice(out, func(x, y int) bool { return out[x]["id"].(string) < out[y]["id"].(string) })
		enc.Encode(map[string]any{"augs": out})

	case "dev": // 仅 -dev: 注入选人/局内状态, 用于无客户端时调界面
		if !*flagDev {
			w.WriteHeader(403)
			enc.Encode(map[string]any{"error": "需要 -dev 启动"})
			return
		}
		reco.Lock()
		reco.devHold = q.Get("off") == ""
		reco.phase = q.Get("phase")
		reco.gameMode = q.Get("mode")
		reco.myChamp, _ = strconv.Atoi(q.Get("me"))
		reco.ally = parseIDList(q.Get("ally"))
		reco.enemy = parseIDList(q.Get("enemy"))
		reco.bench = nil
		for _, id := range parseIDList(q.Get("bench")) {
			reco.bench = append(reco.bench, benchChamp{ID: id})
		}
		reco.benchOn = len(reco.bench) > 0
		reco.rerolls, _ = strconv.Atoi(q.Get("rerolls"))
		reco.rerollOK = reco.rerolls > 0
		reco.inGame = reco.phase == "InProgress"
		reco.lcuErr = ""
		devFakeGame = q.Get("fakegame") != ""
		reco.myItems = parseIDList(q.Get("items"))
		reco.myGold, _ = strconv.ParseFloat(q.Get("gold"), 64)
		reco.liveOK = q.Get("live") != ""
		reco.myItemsOK = reco.liveOK
		reco.liveAt = time.Now().Add(time.Hour) // 开发注入的局内数据不过期
		reco.augPicked = nil
		if p := q.Get("picked"); p != "" {
			reco.augPicked = strings.Split(p, ",")
		}
		reco.liveBoost, reco.liveReasons, reco.liveDmg, reco.liveThreat = nil, nil, false, nil
		reco.Unlock()
		enc.Encode(map[string]any{"ok": true})

	default:
		w.WriteHeader(404)
		enc.Encode(map[string]any{"error": "unknown endpoint"})
	}
}

func recoStateJSON() map[string]any {
	reco.Lock()
	defer reco.Unlock()
	out := map[string]any{
		"phase": reco.phase, "queueId": reco.queueID, "gameMode": reco.gameMode,
		"mayhem": recoMayhemLocked(), "liveOK": reco.liveOK,
		"myChamp": reco.myChamp, "ally": briefList(reco.ally), "enemy": briefList(reco.enemy),
		"inGame": reco.inGame, "lcuErr": reco.lcuErr,
		"rerolls": reco.rerolls, "rerollOK": reco.rerollOK, "benchOn": reco.benchOn,
	}
	if c := champByID(reco.myChamp); c != nil {
		out["me"] = champBrief(reco.myChamp)
		out["variant"] = reco.variant[variantKey(c.ID, recoMayhemLocked())]
	}
	bench := []map[string]any{}
	meChamp := champByID(reco.myChamp)
	myTier := 9
	if meChamp != nil && meChamp.Tier > 0 {
		myTier = meChamp.Tier
	}
	gapTag, _ := benchCompGap(meChamp, reco.ally)
	for _, b := range reco.bench {
		m := champBrief(b.ID)
		if t, ok := m["tier"].(int); ok && t > 0 && t < myTier {
			m["better"] = true
		}
		if bc := champByID(b.ID); benchCompFit(meChamp, bc, gapTag, reco.ally) {
			m["compFit"] = champFillsGap(bc, gapTag)
		}
		m["priority"] = b.Priority
		bench = append(bench, m)
	}
	out["bench"] = bench
	return out
}

// benchCompGap 选人阶段本队阵容短板(队友至少亮出 3 人、全队 ≥4 人已知时才判定)
func benchCompGap(me *dbChamp, ally []int) (string, string) {
	if me == nil {
		return "", ""
	}
	team := []*dbChamp{me}
	knownAlly := 0
	for _, id := range ally {
		if id == me.ID {
			continue
		}
		if c := champByID(id); c != nil {
			team = append(team, c)
			knownAlly++
		}
	}
	if knownAlly < 3 || len(team) < 4 {
		return "", ""
	}
	tanks, hasAD, hasAP := 0, false, false
	var sumAP, sumAD float64
	for _, c := range team {
		if c.Class == "tank" || c.Feat.Tank >= 0.7 {
			tanks++
		}
		if c.Feat.AD >= 0.6 {
			hasAD = true
		}
		if c.Feat.AP >= 0.6 {
			hasAP = true
		}
		sumAP += c.Feat.AP
		sumAD += c.Feat.AD
	}
	if tanks == 0 {
		return "tank", "阵容缺前排"
	}
	n := float64(len(team))
	if sumAP/n >= 0.68 && !hasAD {
		return "ad", "阵容偏法伤、缺物理"
	}
	if sumAD/n >= 0.68 && !hasAP {
		return "ap", "阵容偏物理、缺法伤"
	}
	return "", ""
}

// champFillsGap 判断英雄 bc 能否补上对应的阵容短板
func champFillsGap(c *dbChamp, gapTag string) string {
	if c == nil || gapTag == "" {
		return ""
	}
	switch gapTag {
	case "tank":
		if c.Class == "tank" || c.Feat.Tank >= 0.7 {
			return "补前排"
		}
	case "ad":
		if c.Feat.AD >= 0.65 {
			return "补物理"
		}
	case "ap":
		if c.Feat.AP >= 0.65 {
			return "补法伤"
		}
	}
	return ""
}

func compGapRank(tag string) int {
	switch tag {
	case "tank":
		return 3
	case "ad", "ap":
		return 2
	}
	return 0
}

// benchCompFit 板凳英雄强度不比手里的低 0.5 个点以上、且换人后能改善阵容短板(不把唯一前排换掉, LOGIC.md 第 2 节)
func benchCompFit(me, bc *dbChamp, gapTag string, ally []int) bool {
	if me == nil || bc == nil || champFillsGap(bc, gapTag) == "" || champFillsGap(me, gapTag) != "" {
		return false
	}
	rest := make([]int, 0, len(ally))
	for _, id := range ally {
		if id != me.ID {
			rest = append(rest, id)
		}
	}
	afterGap, _ := benchCompGap(bc, rest)
	if compGapRank(afterGap) >= compGapRank(gapTag) {
		return false
	}
	if me.CNWR > 0 && bc.CNWR > 0 {
		return bc.CNWR+0.005 >= me.CNWR
	}
	return bc.Tier > 0 && me.Tier > 0 && bc.Tier <= me.Tier
}

func augJSON(id string, a *dbAug, champTier int) map[string]any {
	m := map[string]any{"id": id, "name": a.Name, "rarity": a.Rarity, "gtier": a.Tier, "desc": a.Desc,
		"icon": "/aug/icon?id=" + id, "iconKey": a.IconKey}
	if champTier > 0 {
		m["tier"] = champTier
	}
	return m
}

// ---------- 阵容分析(规则引擎) ----------

// 特征百分位门槛(gendb 里 heal/cc/tank 是 0..1 的英雄间百分位)
const (
	healCut = 0.82
	ccCut   = 0.80
	tankCut = 0.80
)

type compResult struct {
	boost   map[string]float64
	reasons []recoReason
	summary map[string]any
}

func analyzeComp(me *dbChamp, ally, enemy []int) compResult {
	return analyzeCompOpt(me, ally, enemy, false)
}

// analyzeCompOpt skipDmg: 局内已按发育加权算过伤害类型时, 这里不再按英雄平均算一遍
func analyzeCompOpt(me *dbChamp, ally, enemy []int, skipDmg bool) compResult {
	res := compResult{boost: map[string]float64{}, summary: map[string]any{}}
	add := func(kind, text string, w map[string]float64) {
		tags := []string{}
		for t, v := range w {
			res.boost[t] += v
			tags = append(tags, t)
		}
		sort.Strings(tags)
		res.reasons = append(res.reasons, recoReason{Text: text, Kind: kind, Tags: tags})
	}
	var ap, ad, tr float64
	var heal, cc, tank []string
	known := 0
	for _, id := range enemy {
		c := champByID(id)
		if c == nil {
			continue
		}
		known++
		ap += c.Feat.AP
		ad += c.Feat.AD
		tr += c.Feat.True
		if c.Feat.Heal >= healCut {
			heal = append(heal, c.Title)
		}
		if c.Feat.CC >= ccCut {
			cc = append(cc, c.Title)
		}
		if c.Feat.Tank >= tankCut {
			tank = append(tank, c.Title)
		}
	}
	res.summary["known"] = known
	if known > 0 {
		ap, ad, tr = ap/float64(known), ad/float64(known), tr/float64(known)
		res.summary["ap"], res.summary["ad"], res.summary["true"] = round2(ap), round2(ad), round2(tr)
	}
	res.summary["heal"], res.summary["cc"], res.summary["tank"] = heal, cc, tank

	if known >= 2 && !skipDmg {
		if ap >= 0.6 {
			w := math.Min(3, 1.5+(ap-0.6)*6)
			add("comp", fmt.Sprintf("敌方约 %d%% 伤害是法术伤害 → 魔抗收益高", int(ap*100)), map[string]float64{"mr": w, "spellshield": w / 2})
		} else if ad >= 0.6 {
			w := math.Min(3, 1.5+(ad-0.6)*6)
			add("comp", fmt.Sprintf("敌方约 %d%% 伤害是物理伤害 → 护甲收益高", int(ad*100)), map[string]float64{"armor": w})
		}
	}
	if len(heal) > 0 {
		w := 2.0 + 0.8*float64(len(heal)-1)
		add("comp", "敌方 "+strings.Join(heal, "、")+" 回复能力强 → 带一件重伤", map[string]float64{"grievous": w})
	}
	if len(tank) >= 2 {
		add("comp", "敌方 "+strings.Join(tank, "、")+" 很肉 → 穿透/百分比伤害", map[string]float64{"armpen": 1.4, "mpen": 1.4, "pctdmg": 1.8, "onhit": 0.5})
	}
	if len(cc) >= 2 {
		add("comp", "敌方 "+strings.Join(cc, "、")+" 控制多 → 韧性/水银", map[string]float64{"tenacity": 1.6, "spellshield": 0.8})
	}
	if known >= 4 && len(tank) == 0 {
		add("comp", "敌方没有坦克、普遍脆皮 → 穿透/爆发收益高", map[string]float64{"mpen": 0.8, "armpen": 0.8, "crit": 0.4})
	}
	// 我方阵容
	allyTank, allyKnown := 0, 0
	for _, id := range ally {
		if c := champByID(id); c != nil {
			allyKnown++
			if c.Feat.Tank >= 0.7 {
				allyTank++
			}
		}
	}
	res.summary["allyTank"] = allyTank
	if me != nil && allyKnown >= 3 && allyTank == 0 && (me.Class == "fighter" || me.Class == "tank") {
		add("ally", "我方没有前排 → 你得多扛一点(生命/双抗)", map[string]float64{"hp": 1.0, "armor": 0.6, "mr": 0.6})
	}
	return res
}

func round2(f float64) float64 { return math.Round(f*100) / 100 }

// ---------- 出装组装 ----------

func tierBonus(t int) float64 {
	switch t {
	case 1:
		return 1.2
	case 2:
		return 0.8
	case 3:
		return 0.4
	case 5:
		return -0.4
	}
	return 0
}

// pickVariant 选流派: 手动选过的优先; 海克斯大乱斗默认用海克斯队列统计的「海克斯实战」,
// 其他模式不用它(除非这个英雄只有它)
func (c *dbChamp) pickVariant(vid string, mayhem bool) *dbVariant {
	vs := c.variantsFor(mayhem)
	for _, v := range vs {
		if v.ID == vid {
			return v
		}
	}
	if len(vs) > 0 {
		return vs[0]
	}
	if len(c.Variants) > 0 {
		return c.Variants[0]
	}
	return nil
}

// variantsFor 当前模式能选的流派(海克斯大乱斗: 海克斯实战排最前; 其他模式: 不含海克斯实战)
func (c *dbChamp) variantsFor(mayhem bool) []*dbVariant {
	var out []*dbVariant
	for _, v := range c.Variants {
		if mayhem && v.Mode == "mayhem" {
			out = append([]*dbVariant{v}, out...)
		} else if v.Mode != "mayhem" {
			out = append(out, v)
		}
	}
	return out
}

func buildResponse(c *dbChamp, vid string, ally, enemy []int, live, mayhem bool) map[string]any {
	db := curDB()
	comp := analyzeComp(c, ally, enemy)
	boost := comp.boost
	reasons := comp.reasons
	if live {
		reco.Lock()
		for t, w := range reco.liveBoost {
			boost[t] += w
		}
		reasons = append(reasons, reco.liveReasons...)
		reco.Unlock()
	}

	item := func(id string) map[string]any {
		it := db.Items[id]
		if it == nil {
			return map[string]any{"id": id, "name": "#" + id, "icon": itemIcon(id)}
		}
		m := map[string]any{"id": id, "name": it.Name, "gold": it.Gold, "desc": it.Desc,
			"icon": itemIcon(id), "tags": it.Tags}
		if t := c.ITier[id]; t > 0 {
			m["tier"] = t
		}
		return m
	}
	// 某件装备因为哪条阵容理由被加权
	why := func(id string) (float64, string) {
		it := db.Items[id]
		if it == nil {
			return 0, ""
		}
		best, txt := 0.0, ""
		sum := 0.0
		for _, t := range it.Tags {
			sum += boost[t]
			if boost[t] > best {
				best = boost[t]
				for _, r := range reasons {
					for _, rt := range r.Tags {
						if rt == t {
							txt = r.Text
						}
					}
				}
			}
		}
		return sum, txt
	}

	v := c.pickVariant(vid, mayhem)
	out := map[string]any{
		"champ": map[string]any{"id": c.ID, "name": c.Name, "title": c.Title, "key": c.Key,
			"class": c.Class, "dmg": c.Dmg, "tier": c.Tier, "aramWr": c.ARAMWR, "aramGames": c.ARAMGames,
			"icon": champIcon(c), "feat": c.Feat},
		"reasons": reasons,
		"comp":    comp.summary,
		"enemy":   briefList(enemy),
		"ally":    briefList(ally),
		"meta": map[string]any{"patch": db.Patch, "ddragon": db.DDragon, "generated": db.Generated,
			"statsDate": db.StatsDate},
	}
	vs := []map[string]any{}
	for _, x := range c.variantsFor(mayhem) {
		vs = append(vs, map[string]any{"id": x.ID, "name": x.Name, "tags": x.Tags, "mode": x.Mode, "games": x.Games,
			"pr": x.PR, "wr": x.WR})
	}
	out["variants"] = vs
	out["augs"] = champAugs(c)
	if v == nil {
		return out
	}
	out["variant"] = v.ID

	// 核心三件(最多 3 套)
	core := []map[string]any{}
	coreSet := map[string]bool{}
	for i, row := range v.Core {
		items := []map[string]any{}
		for _, id := range row.IDs {
			items = append(items, item(id))
			if i == 0 {
				coreSet[id] = true
			}
		}
		core = append(core, map[string]any{"items": items, "games": row.Games, "wr": row.WR, "pr": row.PR})
	}
	out["core"] = core
	next := []map[string]any{}
	for _, row := range v.Next {
		m := item(row.IDs[0])
		m["games"], m["wr"] = row.Games, row.WR
		next = append(next, m)
	}
	out["next"] = next

	// 情境装: 出场率 + 本英雄海克斯大乱斗装备 tier + 阵容加权
	coreOwned := make(map[string]int, len(coreSet))
	for id := range coreSet {
		coreOwned[id] = 1
	}
	coreExcl := activeExclGroups(nil, coreOwned)
	maxPR := 0.0
	for _, row := range v.Situ {
		maxPR = math.Max(maxPR, row.PR)
	}
	type scored struct {
		m     map[string]any
		score float64
	}
	var situ []scored
	seen := map[string]bool{}
	for _, row := range v.Situ {
		id := row.IDs[0]
		if coreSet[id] || seen[id] || exclBlockedByOwned(id, coreOwned, coreExcl) {
			continue
		}
		seen[id] = true
		m := item(id)
		b, txt := why(id)
		s := 0.0
		if maxPR > 0 {
			s = 2.5 * row.PR / maxPR
		}
		s += tierBonus(c.ITier[id]) + b
		m["pr"] = row.PR
		if b >= 1 && txt != "" {
			m["why"] = txt
		}
		situ = append(situ, scored{m, s})
	}
	// 反制装: 某条阵容理由很强但榜单里没有对应装备 → 从本英雄的海克斯大乱斗装备池里补一件
	btags := make([]string, 0, len(boost))
	for t := range boost {
		btags = append(btags, t)
	}
	sort.Strings(btags)
	for _, t := range btags {
		if boost[t] < 1.5 || t == "hp" {
			continue
		}
		has := false
		for _, s := range situ {
			tags, _ := s.m["tags"].([]string)
			for _, tg := range tags {
				if tg == t {
					has = true
				}
			}
		}
		for id := range coreSet {
			if it := db.Items[id]; it != nil {
				for _, tg := range it.Tags {
					if tg == t {
						has = true
					}
				}
			}
		}
		if has {
			continue
		}
		bestID, bestT := "", 9
		for id, tier := range c.ITier {
			it := db.Items[id]
			if it == nil || !it.Final || it.Boots || seen[id] || coreSet[id] || exclBlockedByOwned(id, coreOwned, coreExcl) {
				continue
			}
			for _, tg := range it.Tags {
				if tg == t && (tier < bestT || (tier == bestT && id < bestID)) {
					bestID, bestT = id, tier
				}
			}
		}
		if bestID != "" {
			seen[bestID] = true
			m := item(bestID)
			b, txt := why(bestID)
			m["why"] = txt
			m["counter"] = true
			situ = append(situ, scored{m, 1.0 + tierBonus(bestT) + b})
		}
	}
	sort.SliceStable(situ, func(a, b int) bool { return situ[a].score > situ[b].score })
	situOut := []map[string]any{}
	for i, s := range situ {
		if i >= 12 {
			break
		}
		situOut = append(situOut, s.m)
	}
	out["situ"] = situOut

	// 鞋: 数据里的鞋 + 阵容加权(水银/铁板)
	type bootS struct {
		m map[string]any
		s float64
	}
	var boots []bootS
	bseen := map[string]bool{}
	for _, row := range v.Boots {
		id := row.IDs[0]
		m := item(id)
		b, txt := why(id)
		m["pr"] = row.PR
		if b >= 1.2 && txt != "" {
			m["why"] = txt
		}
		bseen[id] = true
		boots = append(boots, bootS{m, row.PR*3 + b*0.5})
	}
	for _, id := range []string{"3111", "3047"} { // 水银 / 铁板: 阵容需要时补进来
		if bseen[id] || db.Items[id] == nil {
			continue
		}
		if b, txt := why(id); b >= 1.5 {
			m := item(id)
			m["why"], m["counter"] = txt, true
			boots = append(boots, bootS{m, b * 0.5})
		}
	}
	sort.SliceStable(boots, func(a, b int) bool { return boots[a].s > boots[b].s })
	bootsOut := []map[string]any{}
	for _, b := range boots {
		bootsOut = append(bootsOut, b.m)
	}
	out["boots"] = bootsOut

	// 出门装
	start := []map[string]any{}
	for _, row := range v.Start {
		items := []map[string]any{}
		for _, id := range row.IDs {
			items = append(items, item(id))
		}
		start = append(start, map[string]any{"items": items, "pr": row.PR, "wr": row.WR})
	}
	out["start"] = start

	// 召唤师技能
	spells := []map[string]any{}
	for _, row := range v.Spells {
		sp := []map[string]any{}
		for _, sid := range row.IDs {
			s := db.Spells[sid]
			if s == nil {
				continue
			}
			sp = append(sp, map[string]any{"id": sid, "name": s.Name,
				"icon": ddURL(db.DDragon + "/img/spell/" + s.Image)})
		}
		spells = append(spells, map[string]any{"spells": sp, "pr": row.PR, "wr": row.WR, "games": row.Games})
	}
	out["spells"] = spells

	// 技能加点
	if v.Skills != nil && len(v.Skills.Order) > 0 {
		out["skills"] = map[string]any{"order": v.Skills.Order, "priority": skillPriority(v.Skills.Order),
			"games": v.Skills.Games, "wr": v.Skills.WR}
	}

	// 符文
	if rn := v.Runes; rn != nil {
		rj := func(id int) map[string]any {
			r := db.Runes[strconv.Itoa(id)]
			if r == nil {
				return map[string]any{"id": id, "name": "#" + strconv.Itoa(id)}
			}
			return map[string]any{"id": id, "name": r.Name, "icon": runeIcon(r), "desc": r.Desc}
		}
		sj := func(id int) map[string]any {
			s := db.Styles[strconv.Itoa(id)]
			if s == nil {
				return map[string]any{"id": id}
			}
			return map[string]any{"id": id, "name": s.Name, "icon": runeIcon(s)}
		}
		list := func(ids []int) []map[string]any {
			o := []map[string]any{}
			for _, id := range ids {
				o = append(o, rj(id))
			}
			return o
		}
		out["runes"] = map[string]any{"primary": sj(rn.Primary), "keystone": rj(rn.Keystone),
			"perks": list(rn.Perks), "secondary": sj(rn.Secondary), "sperks": list(rn.SPerks),
			"shards": list(rn.Shards), "pr": rn.PR, "wr": rn.WR}
	}
	return out
}

// skillPriority 由加点顺序推出主升顺序, 如 "Q > E > W"
func skillPriority(order []int) string {
	var s []string
	for _, k := range skillRank(order) {
		s = append(s, []string{"Q", "W", "E", "R"}[k])
	}
	return strings.Join(s, " > ")
}

// skillRank 加点顺序里基础技能的主次(0=Q 1=W 2=E; R 点了 3 次以上 = 没有大招的英雄(乌迪尔), R 也算基础技能 3):
// 先点满(5 级)的排前; 顺序不到 18 级、还没点满的按点数多少, 再按谁先点
func skillRank(order []int) []int {
	var cnt, full [4]int // full: 点满时是第几个技能点(没点满 = 0)
	first := [4]int{99, 99, 99, 99}
	for i, k := range order {
		if k < 1 || k > 4 {
			continue
		}
		cnt[k-1]++
		if first[k-1] == 99 {
			first[k-1] = i
		}
		if cnt[k-1] == 5 {
			full[k-1] = i + 1
		}
	}
	ks := []int{0, 1, 2}
	if cnt[3] > 3 {
		ks = append(ks, 3)
	}
	sort.SliceStable(ks, func(a, b int) bool {
		x, y := ks[a], ks[b]
		switch {
		case full[x] > 0 && full[y] > 0:
			return full[x] < full[y]
		case full[x] > 0 || full[y] > 0:
			return full[x] > 0
		case cnt[x] != cnt[y]:
			return cnt[x] > cnt[y]
		}
		return first[x] < first[y]
	})
	return ks
}

// champAugs 本英雄的海克斯 tier 表(按稀有度分组, tier 升序, 同 tier 按全局 tier)
func champAugs(c *dbChamp) map[string]any {
	db := curDB()
	groups := map[string][]map[string]any{"prismatic": {}, "gold": {}, "silver": {}}
	for id, t := range c.Aug {
		a := db.Augments[id]
		if a == nil {
			continue
		}
		groups[a.Rarity] = append(groups[a.Rarity], augJSON(id, a, t))
	}
	for _, g := range groups {
		sort.Slice(g, func(x, y int) bool {
			tx, ty := g[x]["tier"].(int), g[y]["tier"].(int)
			if tx != ty {
				return tx < ty
			}
			gx, gy := g[x]["gtier"].(int), g[y]["gtier"].(int)
			if gx == 0 {
				gx = 9
			}
			if gy == 0 {
				gy = 9
			}
			if gx != gy {
				return gx < gy
			}
			return g[x]["id"].(string) < g[y]["id"].(string)
		})
	}
	out := map[string]any{}
	for k, v := range groups {
		out[k] = v
	}
	return out
}
