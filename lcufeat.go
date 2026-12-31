// lcufeat.go — LCU 功能层: 战绩 / 战利品 / 自动化 / 选人操作
//
// 端点(全部挂 /feat/ 前缀, 返回 JSON):
//
//	GET  /feat/summoner      当前召唤师
//	GET  /feat/history       近期战绩 (?beg=0&end=20)
//	GET  /feat/loot          战利品(只列宝箱/钥匙/胶囊等可处理的)
//	POST /feat/loot/open     一键开箱(白名单: 钥匙碎片合成 + 宝箱开启, 绝不消耗精粹/宝石)
//	GET  /feat/auto          自动化开关
//	POST /feat/auto          设置开关 (?accept=1&reroll=0&autoOpen=1), 持久化
//	POST /feat/reroll        手动摇骰子(大乱斗)
//	POST /feat/bench/swap    从板凳换英雄 (?champ=id)
//	POST /feat/runes         把推荐符文写成「HexKit」符文页 (?champ=&variant=)
//	POST /feat/spells        设置推荐召唤师技能 (?champ=&variant=&idx=0)
//	GET  /feat/status        LCU 连接 / phase / WSS
//	POST /feat/opendir       打开数据目录
//
// LCU 路径依据 mingweisamuel/lcu-schema 核对。
package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"hexkit/internal/atomicfile"
)

// ---------- 自动化开关状态(持久化) ----------

type lcuAutoFlags struct {
	Accept       bool `json:"accept"`       // 自动接受对局
	Reroll       bool `json:"reroll"`       // 自动摇骰(仅当前英雄 T4/T5 时, 每场最多一次)
	AutoOpen     bool `json:"autoOpen"`     // 对局结束后自动开箱
	NoOverlay    bool `json:"noOverlay"`    // 关闭三选一标注(默认开)
	NoItems      bool `json:"noItems"`      // 关闭局内左侧装备推荐(默认开)
	NoRelic      bool `json:"noRelic"`      // 关闭小地图血包计时(默认开)
	NoAutoUpdate bool `json:"noAutoUpdate"` // 关闭推荐数据自动更新(默认开)
	NoAppUpdate  bool `json:"noAppUpdate"`  // 关闭程序自动更新(默认开)
	// 出装风格: "" 自动(按自己最近的对局) / aggr 激进 / bal 均衡 / safe 稳健(style.go)
	BuildStyle string `json:"buildStyle"`
	// 对局结束自动回房间并开始下一局(单排、海克斯大乱斗; autorequeue.go)
	AutoRequeue bool `json:"autoRequeue"`
	// 对局结束自动回房间并开始下一局(单排、普通极地大乱斗 450; autorequeue.go)
	AutoRequeueARAM bool `json:"autoRequeueARAM"`
	// 强制无边框: 游戏设为窗口模式, HexKit 去边框铺满; PrevWindowMode 记录开启前的显示模式, 关闭时恢复
	ForceBorderless bool `json:"forceBorderless"`
	PrevWindowMode  int  `json:"prevWindowMode"`
	HavePrevMode    bool `json:"havePrevMode"`
	// 界面与合规显示偏好(全部默认零值 = 保持原默认体验)
	HideWinRate    bool `json:"hideWinRate"`    // 合规仅显示档位(隐藏胜率), 默认关
	OverlayAlpha   int  `json:"overlayAlpha"`   // 0 标准 / 1 淡 / 2 深
	OverlayScale   int  `json:"overlayScale"`   // 0=100% / 1=90% / 2=110%
	HideThinkPanel bool `json:"hideThinkPanel"` // 隐藏三选一右侧「三张对比」面板, 默认关
}

func normalizeAutoFlags(f *lcuAutoFlags) {
	if f.OverlayAlpha < 0 || f.OverlayAlpha > 2 {
		f.OverlayAlpha = 0
	}
	if f.OverlayScale < 0 || f.OverlayScale > 2 {
		f.OverlayScale = 0
	}
	switch f.BuildStyle {
	case "", "aggr", "bal", "safe":
	default:
		f.BuildStyle = ""
	}
}

var lcuAuto = struct {
	sync.Mutex
	lcuAutoFlags
}{}

func lcuAutoFile() string { return filepath.Join(dataDir(), "lcu_auto.json") }

func lcuAutoLoad() {
	b, err := os.ReadFile(lcuAutoFile())
	if err != nil {
		return
	}
	lcuAuto.Lock()
	_ = json.Unmarshal(b, &lcuAuto.lcuAutoFlags)
	normalizeAutoFlags(&lcuAuto.lcuAutoFlags)
	lcuAuto.Unlock()
}

func lcuAutoGet() lcuAutoFlags {
	lcuAuto.Lock()
	defer lcuAuto.Unlock()
	return lcuAuto.lcuAutoFlags
}

// lcuAutoUpdate 原子更新自动化配置并在锁外持久化落盘。
func lcuAutoUpdate(fn func(*lcuAutoFlags)) lcuAutoFlags {
	lcuAuto.Lock()
	fn(&lcuAuto.lcuAutoFlags)
	normalizeAutoFlags(&lcuAuto.lcuAutoFlags)
	cp := lcuAuto.lcuAutoFlags
	lcuAuto.Unlock()
	lcuAutoSave()
	return cp
}

// setBuildStyleForTest 仅用于单元测试切换内存中的出装风格，不触发写盘。
func setBuildStyleForTest(style string) {
	lcuAuto.Lock()
	lcuAuto.BuildStyle = style
	lcuAuto.Unlock()
}

var lcuAutoSaveMu sync.Mutex

func lcuAutoSave() {
	lcuAutoSaveMu.Lock()
	defer lcuAutoSaveMu.Unlock()
	_ = atomicfile.WriteJSON(lcuAutoFile(), lcuAutoGet(), "  ")
}

// ---------- 公共小工具 ----------

func featJSON(w http.ResponseWriter, code int, v any) { writeJSON(w, code, v) }

// featClient 拿 LCU 连接, 失败时直接写 503 并返回 nil
func featClient(w http.ResponseWriter) (*http.Client, string, string) {
	cli, port, token, err := lcuClient()
	if err != nil {
		featJSON(w, 503, map[string]any{"error": "客户端未连接", "detail": err.Error()})
		return nil, "", ""
	}
	return cli, port, token
}

func postOnly(w http.ResponseWriter, r *http.Request) bool {
	if r.Method != http.MethodPost {
		featJSON(w, 405, map[string]any{"error": "POST only"})
		return false
	}
	return true
}

var queueCN = map[int]string{
	2400: "海克斯大乱斗", 3270: "海克斯大乱斗", 450: "极地大乱斗", 420: "单双排", 440: "灵活排位", 430: "匹配模式",
	490: "快速匹配", 480: "快速模式", 400: "征召模式", 1700: "斗魂竞技场", 1710: "斗魂竞技场",
	900: "无限火力", 1010: "无限火力", 1900: "无限火力", 1300: "极限闪击", 1020: "克隆大作战",
	830: "人机", 840: "人机", 850: "人机", 870: "人机", 880: "人机", 890: "人机", 0: "自定义",
}

var gameModeCN = map[string]string{
	"KIWI": "海克斯大乱斗", "ARAM": "极地大乱斗", "CLASSIC": "召唤师峡谷", "URF": "无限火力",
	"ONEFORALL": "克隆大作战", "NEXUSBLITZ": "极限闪击", "PRACTICETOOL": "训练模式",
	"TUTORIAL": "新手教程", "CHERRY": "斗魂竞技场", "SWIFTPLAY": "快速模式", "STRAWBERRY": "无尽狂潮",
}

func modeCN(queue int, mode string) string {
	if cn, ok := queueCN[queue]; ok && queue != 0 {
		return cn
	}
	if cn, ok := gameModeCN[strings.ToUpper(mode)]; ok {
		return cn
	}
	if mode == "" {
		return "未知模式"
	}
	return mode
}

// ---------- 注册 ----------

// registerLCUEvents 读开关 + 订阅 WSS 事件(自动接受/自动摇骰/结算开箱)
func registerLCUEvents() {
	lcuAutoLoad()
	lcuSubscribe("/lol-matchmaking/v1/ready-check", onReadyCheck)
	lcuSubscribe("/lol-champ-select/v1/session", onChampSelect)
	lcuSubscribe("/lol-gameflow/v1/gameflow-phase", onGameflowEvent)
}

// registerLCUFeatures 开发模式: 事件 + /feat/* HTTP 接口
func registerLCUFeatures(mux *http.ServeMux) {
	registerLCUEvents()
	mux.HandleFunc("/feat/summoner", featSummoner)
	mux.HandleFunc("/feat/history", featHistory)
	mux.HandleFunc("/feat/loot", featLoot)
	mux.HandleFunc("/feat/loot/open", featLootOpen)
	mux.HandleFunc("/feat/auto", featAuto)
	mux.HandleFunc("/feat/reroll", featReroll)
	mux.HandleFunc("/feat/bench/swap", featBenchSwap)
	mux.HandleFunc("/feat/runes", featRunes)
	mux.HandleFunc("/feat/spells", featSpells)
	mux.HandleFunc("/feat/status", featStatus)
	mux.HandleFunc("/feat/opendir", featOpenDir)
	logf("lcufeat: /feat/* 端点已注册")
}

// ---------- 当前召唤师 ----------

type lcuSummoner struct {
	DisplayName   string `json:"displayName"`
	GameName      string `json:"gameName"`
	TagLine       string `json:"tagLine"`
	ProfileIconID int    `json:"profileIconId"`
	Puuid         string `json:"puuid"`
	SummonerID    int64  `json:"summonerId"`
	SummonerLevel int    `json:"summonerLevel"`
}

func getCurrentSummoner(cli *http.Client, port, token string) (*lcuSummoner, error) {
	b, err := lcuGet(cli, port, token, "/lol-summoner/v1/current-summoner")
	if err != nil {
		return nil, err
	}
	var s lcuSummoner
	if err := json.Unmarshal(b, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

func (s *lcuSummoner) Name() string {
	if s.GameName != "" {
		if s.TagLine != "" {
			return s.GameName + "#" + s.TagLine
		}
		return s.GameName
	}
	return s.DisplayName
}

func profileIconURL(id int) string {
	return "/img/cd/plugins/rcp-be-lol-game-data/global/default/v1/profile-icons/" + strconv.Itoa(id) + ".jpg"
}

func featSummoner(w http.ResponseWriter, r *http.Request) {
	cli, port, token := featClient(w)
	if cli == nil {
		return
	}
	s, err := getCurrentSummoner(cli, port, token)
	if err != nil {
		featJSON(w, 502, map[string]any{"error": err.Error()})
		return
	}
	featJSON(w, 200, map[string]any{
		"name": s.Name(), "gameName": s.GameName, "tagLine": s.TagLine, "level": s.SummonerLevel,
		"profileIconId": s.ProfileIconID, "iconUrl": profileIconURL(s.ProfileIconID),
	})
}

// ---------- 近期战绩 ----------

type mhStats struct {
	Kills                int  `json:"kills"`
	Deaths               int  `json:"deaths"`
	Assists              int  `json:"assists"`
	Win                  bool `json:"win"`
	TotalMinionsKilled   int  `json:"totalMinionsKilled"`
	NeutralMinionsKilled int  `json:"neutralMinionsKilled"`
	GoldEarned           int  `json:"goldEarned"`
	ChampLevel           int  `json:"champLevel"`
	Damage               int  `json:"totalDamageDealtToChampions"`
	Item0                int  `json:"item0"`
	Item1                int  `json:"item1"`
	Item2                int  `json:"item2"`
	Item3                int  `json:"item3"`
	Item4                int  `json:"item4"`
	Item5                int  `json:"item5"`
	Item6                int  `json:"item6"`
}

type mhGame struct {
	GameID       int64  `json:"gameId"`
	GameCreation int64  `json:"gameCreation"`
	GameDuration int    `json:"gameDuration"`
	GameMode     string `json:"gameMode"`
	QueueID      int    `json:"queueId"`
	Participants []struct {
		ParticipantID int     `json:"participantId"`
		ChampionID    int     `json:"championId"`
		Spell1ID      int     `json:"spell1Id"`
		Spell2ID      int     `json:"spell2Id"`
		Stats         mhStats `json:"stats"`
	} `json:"participants"`
	ParticipantIdentities []struct {
		ParticipantID int `json:"participantId"`
		Player        struct {
			SummonerID int64  `json:"summonerId"`
			Puuid      string `json:"puuid"`
		} `json:"player"`
	} `json:"participantIdentities"`
}

func featHistory(w http.ResponseWriter, r *http.Request) {
	cli, port, token := featClient(w)
	if cli == nil {
		return
	}
	q := r.URL.Query()
	beg, _ := strconv.Atoi(q.Get("beg"))
	end, err := strconv.Atoi(q.Get("end"))
	if beg < 0 {
		beg = 0
	}
	if err != nil || end <= beg {
		end = beg + 20
	}
	if end-beg > 50 {
		end = beg + 50
	}
	me, err := getCurrentSummoner(cli, port, token)
	if err != nil {
		featJSON(w, 502, map[string]any{"error": "summoner: " + err.Error()})
		return
	}
	// endIndex 为闭区间, 取 [beg, end-1]
	path := fmt.Sprintf("/lol-match-history/v1/products/lol/current-summoner/matches?begIndex=%d&endIndex=%d", beg, end-1)
	b, err := lcuGet(cli, port, token, path)
	if err != nil {
		featJSON(w, 502, map[string]any{"error": err.Error()})
		return
	}
	var list struct {
		Games struct {
			GameCount int64    `json:"gameCount"`
			Games     []mhGame `json:"games"`
		} `json:"games"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		featJSON(w, 502, map[string]any{"error": "解析失败: " + err.Error()})
		return
	}
	dd := ""
	if curDB() != nil {
		dd = curDB().DDragon
	}
	out := []map[string]any{}
	for _, g := range list.Games.Games {
		myPID := 0
		for _, pi := range g.ParticipantIdentities {
			if pi.Player.SummonerID == me.SummonerID || (me.Puuid != "" && pi.Player.Puuid == me.Puuid) {
				myPID = pi.ParticipantID
				break
			}
		}
		if myPID == 0 && len(g.Participants) == 1 { // 本人视角的精简战绩只有自己一条
			myPID = g.Participants[0].ParticipantID
		}
		entry := map[string]any{
			"gameId": g.GameID, "mode": g.GameMode, "queueId": g.QueueID, "modeCN": modeCN(g.QueueID, g.GameMode),
			"mayhem": isMayhemQueue(g.QueueID) || g.GameMode == "KIWI", "duration": g.GameDuration,
			"durationStr": fmt.Sprintf("%d:%02d", g.GameDuration/60, g.GameDuration%60),
			"timestamp":   g.GameCreation, "time": time.UnixMilli(g.GameCreation).Format("01-02 15:04"),
		}
		for _, p := range g.Participants {
			if p.ParticipantID != myPID {
				continue
			}
			s := p.Stats
			entry["championId"] = p.ChampionID
			if c := champByID(p.ChampionID); c != nil {
				entry["champion"], entry["champKey"] = c.Title, c.Key
				entry["champIcon"] = champIcon(c)
			}
			entry["kills"], entry["deaths"], entry["assists"] = s.Kills, s.Deaths, s.Assists
			entry["win"] = s.Win
			entry["cs"] = s.TotalMinionsKilled + s.NeutralMinionsKilled
			entry["gold"], entry["level"], entry["damage"] = s.GoldEarned, s.ChampLevel, s.Damage
			items := []string{}
			for _, it := range []int{s.Item0, s.Item1, s.Item2, s.Item3, s.Item4, s.Item5} {
				if it > 0 && dd != "" {
					items = append(items, itemIcon(strconv.Itoa(it)))
				}
			}
			entry["items"] = items
			break
		}
		out = append(out, entry)
	}
	featJSON(w, 200, map[string]any{"summoner": me.Name(), "iconUrl": profileIconURL(me.ProfileIconID),
		"level": me.SummonerLevel, "beg": beg, "end": end, "total": list.Games.GameCount, "games": out})
}

// ---------- 战利品 ----------

type lootItem struct {
	LootID            string `json:"lootId"`
	LootName          string `json:"lootName"`
	LocalizedName     string `json:"localizedName"`
	ItemDesc          string `json:"itemDesc"`
	Count             int    `json:"count"`
	Type              string `json:"type"`
	DisplayCategories string `json:"displayCategories"`
	Rarity            string `json:"rarity"`
	IsRental          bool   `json:"isRental"`
	TilePath          string `json:"tilePath"`
}

func (l *lootItem) id() string {
	if l.LootID != "" {
		return l.LootID
	}
	return l.LootName
}

func (l *lootItem) name() string {
	for _, s := range []string{l.LocalizedName, l.ItemDesc} {
		if s != "" {
			return s
		}
	}
	return l.id()
}

type lootRecipe struct {
	RecipeName string `json:"recipeName"`
	Type       string `json:"type"`
	Slots      []struct {
		LootIDs  []string `json:"lootIds"`
		Quantity int      `json:"quantity"`
	} `json:"slots"`
	Outputs []struct {
		LootName string `json:"lootName"`
		Quantity int    `json:"quantity"`
	} `json:"outputs"`
}

func getPlayerLoot(cli *http.Client, port, token string) ([]lootItem, error) {
	b, err := lcuGet(cli, port, token, "/lol-loot/v1/player-loot")
	if err != nil {
		return nil, err
	}
	var items []lootItem
	if err := json.Unmarshal(b, &items); err != nil {
		return nil, err
	}
	return items, nil
}

func getLootRecipes(cli *http.Client, port, token, lootID string) []lootRecipe {
	b, err := lcuGet(cli, port, token, "/lol-loot/v1/recipes/initial-item/"+url.PathEscape(lootID))
	if err != nil {
		return nil
	}
	var rs []lootRecipe
	if json.Unmarshal(b, &rs) != nil {
		return nil
	}
	return rs
}

const (
	lootKey     = "MATERIAL_key"
	lootKeyFrag = "MATERIAL_key_fragment"
)

// lootKind 战利品分组(只有 chest/key 参与一键开箱)
func lootKind(it *lootItem) string {
	id := it.id()
	switch {
	case id == lootKey || id == lootKeyFrag:
		return "key"
	case strings.HasPrefix(id, "CHEST_") || strings.EqualFold(it.DisplayCategories, "CHEST"):
		return "chest"
	case strings.HasPrefix(id, "CURRENCY_"):
		return "currency"
	}
	return "other"
}

// recipeSafe 白名单: 只允许「钥匙碎片合成钥匙」和「开宝箱(可用钥匙)」; 任何槽位出现精粹/宝石/其它材料都拒绝
func recipeSafe(itemID string, rc *lootRecipe) bool {
	n := strings.ToUpper(rc.RecipeName)
	if itemID == lootKeyFrag {
		if !strings.Contains(n, "KEY_FRAGMENT_FORGE") {
			return false
		}
	} else if !strings.HasPrefix(itemID, "CHEST_") || !strings.HasSuffix(n, "_OPEN") {
		return false
	}
	if len(rc.Slots) == 0 {
		return false
	}
	for _, s := range rc.Slots {
		if len(s.LootIDs) == 0 || len(s.LootIDs) > 2 {
			return false
		}
		for _, lid := range s.LootIDs {
			if lid != itemID && lid != lootKey {
				return false
			}
		}
	}
	return true
}

// recipeMats 按库存挑材料(跨槽位累计需求), 不够返回 false
func recipeMats(rc *lootRecipe, owned map[string]int) ([]string, bool) {
	need := map[string]int{}
	var mats []string
	for _, s := range rc.Slots {
		q := s.Quantity
		if q <= 0 {
			q = 1
		}
		found := ""
		for _, lid := range s.LootIDs {
			if owned[lid]-need[lid] >= q {
				found = lid
				break
			}
		}
		if found == "" {
			return nil, false
		}
		need[found] += q
		for i := 0; i < q; i++ {
			mats = append(mats, found)
		}
	}
	return mats, true
}

func featLoot(w http.ResponseWriter, r *http.Request) {
	cli, port, token := featClient(w)
	if cli == nil {
		return
	}
	if _, err := getCurrentSummoner(cli, port, token); err != nil { // 没登录时战利品接口会返回空列表
		featJSON(w, 502, map[string]any{"error": err.Error()})
		return
	}
	items, err := getPlayerLoot(cli, port, token)
	if err != nil {
		featJSON(w, 502, map[string]any{"error": err.Error()})
		return
	}
	out := []map[string]any{}
	stats := map[string]int{}
	for i := range items {
		it := &items[i]
		if it.Count <= 0 {
			continue
		}
		k := lootKind(it)
		stats[k] += it.Count
		if k == "other" && !strings.HasPrefix(it.id(), "CURRENCY_") {
			stats["shards"] += it.Count
		}
		e := map[string]any{"lootId": it.id(), "name": it.name(), "count": it.Count, "kind": k,
			"type": it.Type, "category": it.DisplayCategories, "rarity": it.Rarity}
		if it.TilePath != "" {
			e["icon"] = "/feat/asset?path=" + url.QueryEscape(it.TilePath)
		}
		out = append(out, e)
	}
	sort.SliceStable(out, func(a, b int) bool {
		ord := map[string]int{"key": 0, "chest": 1, "currency": 2, "other": 3}
		ka, kb := ord[out[a]["kind"].(string)], ord[out[b]["kind"].(string)]
		if ka != kb {
			return ka < kb
		}
		return out[a]["count"].(int) > out[b]["count"].(int)
	})
	featJSON(w, 200, map[string]any{"count": len(out), "loot": out, "stats": stats})
}

var lootMu sync.Mutex

// lootOpenAll 先合钥匙, 再开宝箱; 只执行白名单配方
func lootOpenAll(cli *http.Client, port, token string) []map[string]any {
	lootMu.Lock()
	defer lootMu.Unlock()
	items, err := getPlayerLoot(cli, port, token)
	if err != nil {
		return []map[string]any{{"error": err.Error()}}
	}
	owned := map[string]int{}
	meta := map[string]*lootItem{}
	for i := range items {
		it := &items[i]
		if it.Count > 0 && !it.IsRental {
			owned[it.id()] += it.Count
			meta[it.id()] = it
		}
	}
	queue := []string{}
	if owned[lootKeyFrag] > 0 {
		queue = append(queue, lootKeyFrag)
	}
	var chests []string
	for id, it := range meta {
		if lootKind(it) == "chest" {
			chests = append(chests, id)
		}
	}
	sort.Strings(chests)
	queue = append(queue, chests...)

	results := []map[string]any{}
	for _, id := range queue {
		it := meta[id]
		res := map[string]any{"lootId": id, "name": it.name(), "crafted": 0}
		var safe []lootRecipe
		for _, rc := range getLootRecipes(cli, port, token, id) {
			rc := rc
			if recipeSafe(id, &rc) {
				safe = append(safe, rc)
			}
		}
		if len(safe) == 0 {
			res["skipped"] = "需要手动处理(非标准配方)"
			results = append(results, res)
			continue
		}
		for guard := 0; guard < 200 && owned[id] > 0; guard++ {
			var mats []string
			var recipe *lootRecipe
			for i := range safe {
				if m, ok := recipeMats(&safe[i], owned); ok {
					mats, recipe = m, &safe[i]
					break
				}
			}
			if recipe == nil {
				if res["crafted"].(int) == 0 {
					res["skipped"] = "缺钥匙"
				}
				break
			}
			body, _ := json.Marshal(mats)
			path := "/lol-loot/v1/recipes/" + url.PathEscape(recipe.RecipeName) + "/craft?repeat=1"
			if _, err := lcuPost(cli, port, token, path, body); err != nil {
				res["error"] = err.Error()
				break
			}
			res["crafted"] = res["crafted"].(int) + 1
			for _, m := range mats {
				owned[m]--
			}
			for _, o := range recipe.Outputs {
				owned[o.LootName] += o.Quantity
			}
			time.Sleep(150 * time.Millisecond)
		}
		results = append(results, res)
	}
	return results
}

func featLootOpen(w http.ResponseWriter, r *http.Request) {
	if !postOnly(w, r) {
		return
	}
	cli, port, token := featClient(w)
	if cli == nil {
		return
	}
	results := lootOpenAll(cli, port, token)
	n := 0
	for _, res := range results {
		if c, ok := res["crafted"].(int); ok {
			n += c
		}
	}
	featJSON(w, 200, map[string]any{"opened": n, "results": results})
}

// ---------- 自动化开关 ----------

func featAuto(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		featJSON(w, 200, lcuAutoGet())
	case http.MethodPost:
		q := r.URL.Query()
		f := lcuAutoUpdate(func(a *lcuAutoFlags) {
			set := func(key string, p *bool) {
				if v := q.Get(key); v != "" {
					*p = v == "1" || v == "true" || v == "on"
				}
			}
			setInt := func(key string, p *int, lo, hi int) {
				if v := q.Get(key); v != "" {
					if n, err := strconv.Atoi(v); err == nil && n >= lo && n <= hi {
						*p = n
					}
				}
			}
			set("accept", &a.Accept)
			set("reroll", &a.Reroll)
			set("autoOpen", &a.AutoOpen)
			set("noOverlay", &a.NoOverlay)
			set("noItems", &a.NoItems)
			set("noRelic", &a.NoRelic)
			set("noAutoUpdate", &a.NoAutoUpdate)
			set("noAppUpdate", &a.NoAppUpdate)
			set("autoRequeue", &a.AutoRequeue)
			set("autoRequeueARAM", &a.AutoRequeueARAM)
			set("forceBorderless", &a.ForceBorderless)
			set("hideWinRate", &a.HideWinRate)
			set("hideThinkPanel", &a.HideThinkPanel)
			setInt("overlayAlpha", &a.OverlayAlpha, 0, 2)
			setInt("overlayScale", &a.OverlayScale, 0, 2)
			if q.Has("buildStyle") {
				a.BuildStyle = q.Get("buildStyle")
			}
		})
		featJSON(w, 200, map[string]any{
			"ok": true, "accept": f.Accept, "reroll": f.Reroll, "autoOpen": f.AutoOpen,
			"noOverlay": f.NoOverlay, "noItems": f.NoItems, "noRelic": f.NoRelic,
			"autoRequeue": f.AutoRequeue, "autoRequeueARAM": f.AutoRequeueARAM,
			"hideWinRate": f.HideWinRate, "overlayAlpha": f.OverlayAlpha,
			"overlayScale": f.OverlayScale, "hideThinkPanel": f.HideThinkPanel,
			"buildStyle": f.BuildStyle,
		})
	default:
		featJSON(w, 405, map[string]any{"error": "GET/POST only"})
	}
}

// ---------- 自动接受对局 ----------

func onReadyCheck(_ string, data json.RawMessage) {
	if f := lcuAutoGet(); f.AutoRequeue || f.AutoRequeueARAM {
		go requeueNoteLobby() // 自动续局要知道这局是不是单排(autorequeue.go)
	}
	if !lcuAutoGet().Accept {
		return
	}
	var rc struct {
		State          string `json:"state"`
		PlayerResponse string `json:"playerResponse"`
	}
	if json.Unmarshal(data, &rc) != nil {
		return
	}
	if rc.State != "InProgress" || (rc.PlayerResponse != "" && rc.PlayerResponse != "None") {
		return
	}
	cli, port, token, err := lcuClient()
	if err != nil {
		return
	}
	if _, err := lcuPost(cli, port, token, "/lol-matchmaking/v1/ready-check/accept", []byte("{}")); err != nil {
		logf("lcufeat: 自动接受失败: %v", err)
		return
	}
	logf("lcufeat: 已自动接受对局")
}

// ---------- 摇骰子 ----------

// 自动摇状态机: 每个选人 session 最多自动摇一次, 英雄稳定 3 秒后、且当前英雄 T4/T5 才动手
var rerollState = struct {
	sync.Mutex
	gameID     int64
	lastChamp  int
	lastChange time.Time
	autoRolled bool
}{}

func doReroll(cli *http.Client, port, token string) error {
	_, err := lcuPost(cli, port, token, "/lol-champ-select/v1/session/my-selection/reroll", []byte("{}"))
	return err
}

func onChampSelect(_ string, data json.RawMessage) {
	on := lcuAutoGet().Reroll
	var sess csSession
	if json.Unmarshal(data, &sess) != nil || len(sess.MyTeam) == 0 {
		return // 选人结束时会推一个空 session(状态更新已在 WSS 接收循环里按顺序做了)
	}
	champ := sess.myChampion()
	rerollState.Lock()
	if sess.GameID != rerollState.gameID {
		rerollState.gameID, rerollState.lastChamp, rerollState.autoRolled = sess.GameID, 0, false
	}
	if champ != rerollState.lastChamp {
		rerollState.lastChamp, rerollState.lastChange = champ, time.Now()
	}
	stable := time.Since(rerollState.lastChange) >= 3*time.Second
	tier := 0
	if c := champByID(champ); c != nil {
		tier = c.Tier
	}
	canTry := on && !rerollState.autoRolled && champ > 0 && stable && tier >= 4 &&
		sess.AllowRerolling && sess.RerollsRemaining > 0
	if canTry {
		rerollState.autoRolled = true // 先占位, 失败也不重试(防止事件风暴里连摇)
	}
	rerollState.Unlock()
	if !canTry {
		return
	}
	cli, port, token, err := lcuClient()
	if err != nil {
		return
	}
	rerollMu.Lock()
	defer rerollMu.Unlock()
	// 发送前用最新 session 复核: 开关仍开、同一局、英雄没变、还有骰子
	cur, err := getSession(cli, port, token)
	if err != nil || !lcuAutoGet().Reroll || cur.GameID != sess.GameID || cur.myChampion() != champ ||
		!cur.AllowRerolling || cur.RerollsRemaining <= 0 {
		return
	}
	if err := doReroll(cli, port, token); err != nil {
		logf("lcufeat: 自动摇骰失败: %v", err)
		return
	}
	logf("lcufeat: %s 是 T%d, 已自动摇骰(session %d)", champDisplay(champ), tier, sess.GameID)
}

var rerollMu sync.Mutex // 手动/自动摇骰串行

func getSession(cli *http.Client, port, token string) (*csSession, error) {
	b, err := lcuGet(cli, port, token, "/lol-champ-select/v1/session")
	if err != nil {
		return nil, fmt.Errorf("不在选人阶段")
	}
	var sess csSession
	if json.Unmarshal(b, &sess) != nil {
		return nil, fmt.Errorf("session 解析失败")
	}
	return &sess, nil
}

// ---------- 对局结束自动开箱 ----------

var lastAutoOpen time.Time
var lastAutoOpenMu sync.Mutex

func onGameflowEvent(_ string, data json.RawMessage) {
	var phase string
	if json.Unmarshal(data, &phase) != nil {
		return
	}
	if isEndGamePhase(phase) {
		go triggerDecisionResult() // 本机三选一记录补输赢(与轮询共用单飞防重入)
	}
	if phase != "EndOfGame" {
		return
	}
	styleMarkDirty() // 出装风格: 把这局战绩算进去
	go autoRequeue() // 托盘开了才动
	if !lcuAutoGet().AutoOpen {
		return
	}
	lastAutoOpenMu.Lock()
	if time.Since(lastAutoOpen) < 60*time.Second {
		lastAutoOpenMu.Unlock()
		return
	}
	lastAutoOpen = time.Now()
	lastAutoOpenMu.Unlock()
	go func() {
		time.Sleep(5 * time.Second) // 等结算把宝箱/碎片发下来
		if !lcuAutoGet().AutoOpen { // 等待期间玩家关掉了
			return
		}
		cli, port, token, err := lcuClient()
		if err != nil {
			return
		}
		n := 0
		for _, res := range lootOpenAll(cli, port, token) {
			if c, ok := res["crafted"].(int); ok {
				n += c
			}
		}
		if n > 0 {
			logf("lcufeat: 对局结束自动开箱 %d 次", n)
		}
	}()
}

// ---------- 状态 / 杂项 ----------

func featStatus(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"wss": lcuWssOK.Load(), "auto": lcuAutoGet(), "dataDir": dataDir()}
	cli, port, token, err := lcuClient()
	if err != nil {
		out["connected"] = false
		out["error"] = "客户端未连接"
		out["detail"] = err.Error()
		featJSON(w, 200, out)
		return
	}
	out["connected"] = true
	if b, err := lcuGet(cli, port, token, "/lol-gameflow/v1/gameflow-phase"); err == nil {
		out["phase"] = strings.Trim(string(b), `"`)
	}
	if s, err := getCurrentSummoner(cli, port, token); err == nil {
		out["summoner"] = s.Name()
		out["iconUrl"] = profileIconURL(s.ProfileIconID)
		out["level"] = s.SummonerLevel
	}
	featJSON(w, 200, out)
}

func featOpenDir(w http.ResponseWriter, r *http.Request) {
	if !postOnly(w, r) {
		return
	}
	_ = exec.Command("explorer.exe", dataDir()).Start()
	featJSON(w, 200, map[string]any{"ok": true})
}
