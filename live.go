// live.go — 局内实时数据: liveclientdata(127.0.0.1:2999, 无鉴权)
//
// 每 2.5s 拉一次 /liveclientdata/allgamedata:
//   - 判定是否在局内(端口可达)与模式(gameData.gameMode, KIWI=海克斯大乱斗)
//   - 阵容: rawChampionName(与客户端语言无关) → 英雄 id; 用 Riot ID 多字段匹配自己所在队伍
//   - 敌方实际出装/战绩 → 局内动态加权(liveBoost), 合并进推荐排序
package main

import (
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

var liveHTTPClient = &http.Client{Timeout: 1500 * time.Millisecond,
	Transport: &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}}

type livePlayer struct {
	ChampionName    string `json:"championName"`
	RawChampionName string `json:"rawChampionName"` // game_character_displayname_Neeko
	Team            string `json:"team"`            // ORDER / CHAOS
	SummonerName    string `json:"summonerName"`
	RiotID          string `json:"riotId"`
	RiotIDGameName  string `json:"riotIdGameName"`
	Level           int    `json:"level"`
	IsDead          bool   `json:"isDead"` // 阵亡中(海克斯大乱斗左上角会弹出死亡回顾 + 商店按钮, 左侧出装要让开)
	Items           []struct {
		ItemID int `json:"itemID"`
		Slot   int `json:"slot"` // 0..5 背包格, 6 饰品格
	} `json:"items"`
	Scores struct {
		Kills   int `json:"kills"`
		Deaths  int `json:"deaths"`
		Assists int `json:"assists"`
	} `json:"scores"`
}

type liveGameData struct {
	ActivePlayer struct {
		SummonerName   string  `json:"summonerName"`
		RiotID         string  `json:"riotId"`
		RiotIDGameName string  `json:"riotIdGameName"`
		CurrentGold    float64 `json:"currentGold"`
		Level          int     `json:"level"`
		ChampionStats  struct {
			MaxHealth   float64 `json:"maxHealth"`
			Armor       float64 `json:"armor"`
			MagicResist float64 `json:"magicResist"`
		} `json:"championStats"`
		Abilities map[string]struct { // Q/W/E/R(还有 Passive): 技能名是游戏语言的, 五杀乐队建议里用
			DisplayName string `json:"displayName"`
		} `json:"abilities"`
	} `json:"activePlayer"`
	AllPlayers []livePlayer `json:"allPlayers"`
	GameData   struct {
		GameMode  string  `json:"gameMode"`
		GameTime  float64 `json:"gameTime"`
		MapNumber int     `json:"mapNumber"`
	} `json:"gameData"`
}

var champAlias = map[string]int{"monkeyking": 62}

// liveChampID rawChampionName 优先(语言无关), 再退回 championName(可能是中文)
func liveChampID(p *livePlayer) int {
	if raw := p.RawChampionName; raw != "" {
		// 已见过的格式: game_character_displayname_Neeko / Character_Seraphine_Name
		k := strings.ToLower(raw)
		k = strings.TrimPrefix(k, "game_character_displayname_")
		k = strings.TrimPrefix(k, "character_")
		k = strings.TrimSuffix(k, "_name")
		if id, ok := champAlias[k]; ok {
			return id
		}
		if c := curDB().byName[k]; c != nil {
			return c.ID
		}
	}
	n := strings.ToLower(strings.TrimSpace(p.ChampionName))
	if c := curDB().byName[n]; c != nil {
		return c.ID
	}
	if c := curDB().byName[strings.ReplaceAll(n, " ", "")]; c != nil {
		return c.ID
	}
	if id, ok := champAlias[strings.ReplaceAll(n, " ", "")]; ok {
		return id
	}
	return 0
}

func fetchLiveGame() (*liveGameData, error) {
	resp, err := liveHTTPClient.Get("https://127.0.0.1:2999/liveclientdata/allgamedata")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 { // 加载界面时会返回 404/503
		io.Copy(io.Discard, resp.Body)
		return nil, io.ErrUnexpectedEOF
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	var g liveGameData
	if err := json.Unmarshal(body, &g); err != nil {
		return nil, err
	}
	if len(g.AllPlayers) == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	liveLastBody = body
	return &g, nil
}

var liveLastBody []byte

// liveActiveKeys 诊断: activePlayer 有哪些字段(看国服/海克斯大乱斗有没有强化等额外数据)
func liveActiveKeys() string {
	var top map[string]json.RawMessage
	if json.Unmarshal(liveLastBody, &top) != nil {
		return ""
	}
	var ap map[string]json.RawMessage
	if json.Unmarshal(top["activePlayer"], &ap) != nil {
		return ""
	}
	keys := make([]string, 0, len(ap))
	for k, v := range ap {
		if lk := strings.ToLower(k); strings.Contains(lk, "augment") || lk == "fullrunes" {
			s := string(v)
			if len(s) > 600 {
				s = s[:600]
			}
			keys = append(keys, k+"="+s)
		} else {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

// myTeamOf 用 Riot ID / 召唤师名多字段匹配自己; 实在匹配不上就用选人阶段记下的英雄
func myTeamOf(g *liveGameData, lastChamp int) (string, int) {
	ap := g.ActivePlayer
	norm := func(s string) string { return strings.ToLower(strings.TrimSpace(s)) }
	short := func(s string) string {
		if i := strings.Index(s, "#"); i > 0 {
			return s[:i]
		}
		return s
	}
	// 1) 完整名字(含 #TAG)精确匹配
	full := map[string]bool{}
	for _, s := range []string{ap.RiotID, ap.SummonerName} {
		if s = norm(s); s != "" {
			full[s] = true
		}
	}
	for i := range g.AllPlayers {
		p := &g.AllPlayers[i]
		for _, s := range []string{p.RiotID, p.SummonerName} {
			if s = norm(s); s != "" && full[s] {
				return p.Team, liveChampID(p)
			}
		}
	}
	// 2) 去掉 #TAG 的短名, 只在唯一命中时采用(防同名不同 TAG)
	shorts := map[string]bool{}
	for _, s := range []string{ap.RiotID, ap.SummonerName, ap.RiotIDGameName} {
		if s = norm(short(s)); s != "" {
			shorts[s] = true
		}
	}
	var hit *livePlayer
	n := 0
	for i := range g.AllPlayers {
		p := &g.AllPlayers[i]
		for _, s := range []string{p.RiotID, p.SummonerName, p.RiotIDGameName} {
			if s = norm(short(s)); s != "" && shorts[s] {
				hit, n = p, n+1
				break
			}
		}
	}
	if n == 1 {
		return hit.Team, liveChampID(hit)
	}
	// 3) 选人阶段记下的英雄, 同样只在唯一时采用
	if lastChamp > 0 {
		n = 0
		for i := range g.AllPlayers {
			if liveChampID(&g.AllPlayers[i]) == lastChamp {
				hit, n = &g.AllPlayers[i], n+1
			}
		}
		if n == 1 {
			return hit.Team, lastChamp
		}
	}
	return "", 0
}

// liveWatchLoop 局内轮询
func liveWatchLoop() {
	miss := 0
	okLogged := false
	itemsLogged := "" // 上次记日志时的装备(变化才记)
	var failSince time.Time
	failLogged := false
	for {
		hold, lcuIn, liveOK := session.LivePollPrecheck()
		if liveOK { // 局内每秒一次(实时出装要跟上金币/装备变化)
			time.Sleep(time.Second)
		} else {
			time.Sleep(2500 * time.Millisecond)
		}
		if hold || curDB() == nil {
			continue
		}
		g, err := fetchLiveGame()
		if err != nil {
			miss++
			if miss == 2 { // 连续两次不可达 = 离开对局(若客户端仍显示对局中, 局内判定由 LCU 保持)
				session.ClearLive()
				okLogged, itemsLogged = false, ""
			}
			// 诊断: 客户端说在对局中, 但 2999 一直不通 → 记一次日志
			if lcuIn {
				if failSince.IsZero() {
					failSince = time.Now()
				}
				if !failLogged && time.Since(failSince) > 45*time.Second {
					failLogged = true
					logf("live: 客户端显示对局中, 但局内接口 127.0.0.1:2999 持续不可用: %v (阵容改用客户端数据, 局内出装加权不可用)", err)
				}
			} else {
				failSince, failLogged = time.Time{}, false
			}
			continue
		}
		miss = 0
		failSince, failLogged = time.Time{}, false
		applyLivePollSample(g, &okLogged, &itemsLogged)
	}
}

func applyLivePollSample(g *liveGameData, okLogged *bool, itemsLogged *string) {
	if g == nil || session.IsDevHold() {
		return
	}
	// 休眠完成后再读最新英雄 ID，避免在等响应期间 LCU 更新后用旧英雄误认自己。
	last := session.MyChamp()
	team, mine := myTeamOf(g, last)
	if okLogged != nil && !*okLogged {
		*okLogged = true
		sample := ""
		if len(g.AllPlayers) > 0 {
			p := g.AllPlayers[0]
			sample = fmt.Sprintf("championName=%q raw=%q riotId=%q summonerName=%q team=%q",
				p.ChampionName, p.RawChampionName, p.RiotID, p.SummonerName, p.Team)
		}
		ids := []int{}
		for i := range g.AllPlayers {
			ids = append(ids, liveChampID(&g.AllPlayers[i]))
		}
		logf("live: 局内接口可用 mode=%q 玩家=%d 我=%q/%q 我方队伍=%q 我的英雄=%d 识别英雄=%v 样本{%s}",
			g.GameData.GameMode, len(g.AllPlayers), g.ActivePlayer.RiotID, g.ActivePlayer.SummonerName, team, mine, ids, sample)
		logf("live: activePlayer 字段 [%s]", liveActiveKeys())
	}
	// 自己的装备: 同队且英雄对得上的那个玩家(认不出自己时不能当成「什么都没买」)
	var myItems []int
	meFound, myDead := false, false
	for i := range g.AllPlayers {
		p := &g.AllPlayers[i]
		if (team == "" || p.Team == team) && mine > 0 && liveChampID(p) == mine {
			meFound, myDead = true, p.IsDead
			for _, it := range p.Items {
				if it.ItemID > 0 && it.Slot < 6 { // 只要 6 个背包格(出装计划要算剩几格), 饰品格不算
					myItems = append(myItems, it.ItemID)
				}
			}
			break
		}
	}
	if itemsLogged != nil {
		if sig := fmt.Sprint(meFound, myItems); sig != *itemsLogged {
			*itemsLogged = sig
			if meFound {
				logf("live: 我的装备 %v 金币 %.0f", myItems, g.ActivePlayer.CurrentGold)
			} else {
				logf("live: 局内数据里没认出自己(英雄 %d, 队伍 %q), 暂停装备识别", mine, team)
			}
		}
	}
	var ally, enemy []int
	var allies, enemies []*livePlayer
	myDeaths, sumDeaths := 0, 0
	for i := range g.AllPlayers {
		p := &g.AllPlayers[i]
		sumDeaths += p.Scores.Deaths
		if (team == "" || p.Team == team) && mine > 0 && liveChampID(p) == mine {
			myDeaths = p.Scores.Deaths
		}
	}
	for i := range g.AllPlayers {
		p := &g.AllPlayers[i]
		id := liveChampID(p)
		if team != "" && p.Team == team {
			if id > 0 && id != mine {
				ally = append(ally, id)
				allies = append(allies, p)
			}
		} else if team != "" {
			if id > 0 {
				enemy = append(enemy, id)
			}
			enemies = append(enemies, p)
		}
	}
	st := g.ActivePlayer.ChampionStats
	boost, reasons, dmgDone, threat := analyzeLive(champByID(mine), allies, enemies, st.MaxHealth, st.Armor, st.MagicResist)
	var abil [4]string
	for k, key := range []string{"Q", "W", "E", "R"} {
		abil[k] = strings.TrimSpace(g.ActivePlayer.Abilities[key].DisplayName)
	}
	var avgDeaths float64
	hasAvg := len(g.AllPlayers) > 0
	if hasAvg {
		avgDeaths = float64(sumDeaths) / float64(len(g.AllPlayers))
	}
	session.ApplyLive(liveSessionUpdate{
		gameMode:    g.GameData.GameMode,
		teamOK:      team != "",
		mine:        mine,
		ally:        ally,
		enemy:       enemy,
		boost:       boost,
		reasons:     reasons,
		dmgDone:     dmgDone,
		threat:      threat,
		myDeaths:    myDeaths,
		avgDeaths:   avgDeaths,
		hasAvgDeath: hasAvg,
		myItems:     myItems,
		myItemsOK:   meFound,
		myDead:      myDead,
		myGold:      g.ActivePlayer.CurrentGold,
		myLevel:     g.ActivePlayer.Level,
		myAbil:      abil,
		gameTime:    g.GameData.GameTime,
		mapNumber:   g.GameData.MapNumber,
	})
}

// analyzeLive 局内实时情况 → 出装加权与理由。按玩家实际的买装思路(TASK.md 3l):
//  1. 防谁: 不是对面五个人平均, 而是谁的输出装多、人头多谁的伤害权重大; 伤害类型看英雄 + 他实际出的装
//     (AP 韦鲁斯、AD 卡莎这类按装备算) → 加权后的物理/法术占比决定护甲还是魔抗
//  2. 怎么防: 最肥的是刺客/法师、而你是后排 → 中娅/女妖/护盾这类保命装; 你是前排 → 持续抗性 + 生命;
//     最肥的是物理射手 → 护甲(反甲/冰心/兰顿这类)
//  3. 打得动吗: 对面已经出了好几件护甲/魔抗 → 穿透提前; 吸血/治疗装成型 → 重伤提前
//  4. 队友分工: 对面回复强、队友已经有重伤 → 重伤可以稍晚(只是略降, 他打不打得到关键目标看不出来)
//  5. 自己的数值: 战士/坦克在一种伤害明显为主时, 按「生命 ≈ 7.5×抗性 + 750」平衡生命和抗性
//
// 同一个威胁只加一种反制方向(保命装几个标签合计封顶、不叠抗性), 免得一件装备同时吃好几条规则的分被强插。
// dmgDone = 已经按加权算了对面的伤害类型(阵容分析里按英雄平均的那条就不用了, 免得算两遍)
func analyzeLive(me *dbChamp, allies, enemies []*livePlayer, hp, armor, mres float64) (map[string]float64, []recoReason, bool, *liveThreat) {
	boost := map[string]float64{}
	var reasons []recoReason
	if len(enemies) == 0 {
		return boost, reasons, false, nil
	}
	th := &liveThreat{}
	db := curDB()
	add := func(text string, w map[string]float64) {
		tags := []string{}
		for t, v := range w {
			boost[t] += v
			tags = append(tags, t)
		}
		sort.Strings(tags)
		reasons = append(reasons, recoReason{Text: text, Kind: "live", Tags: tags})
	}
	dmgTag := map[string]bool{"ad": true, "ap": true, "crit": true, "onhit": true, "aspd": true, "armpen": true, "mpen": true}
	// 每个人的装备快照: 输出装价值、其它装价值、带法强/攻击的件数、标签、规范 id
	type kit struct {
		dmgGold, otherGold int
		apN, adN           int
		tags               map[string]bool
		uniq               map[string]bool
	}
	kitOf := func(p *livePlayer) kit {
		k := kit{tags: map[string]bool{}, uniq: map[string]bool{}}
		for _, it := range p.Items {
			id := strconv.Itoa(it.ItemID)
			meta := db.Items[id]
			if meta == nil {
				continue
			}
			if meta.Canon != "" && db.Items[meta.Canon] != nil {
				id = meta.Canon
			}
			isDmg := false
			for _, t := range meta.Tags {
				k.tags[t] = true
				isDmg = isDmg || dmgTag[t]
				switch t {
				case "ap":
					k.apN++
				case "ad":
					k.adN++
				}
			}
			if isDmg {
				k.dmgGold += meta.Gold
			} else {
				k.otherGold += meta.Gold
			}
			k.uniq[id] = true
		}
		return k
	}
	type threat struct {
		p     *livePlayer
		c     *dbChamp
		w     float64
		magic bool
	}
	var ts []threat
	var sw, ap, ad float64
	var mr, armorN, heal float64
	for _, p := range enemies {
		k := kitOf(p)
		// 3. 对面已经出的防御/回复装(同一件只算一次; 成装计 1, >=800 金的中件折算 0.35, 鞋和廉价小件不触发穿透强插)
		for id := range k.uniq {
			meta := db.Items[id]
			if meta == nil || meta.Boots {
				continue
			}
			iw := 0.0
			switch {
			case meta.Final:
				iw = 1.0
			case meta.Gold >= 800:
				iw = 0.35
			default:
				continue
			}
			for _, t := range meta.Tags {
				switch t {
				case "mr":
					mr += iw
				case "armor":
					armorN += iw
				case "healshield", "vamp":
					heal += iw
				}
			}
		}
		c := db.byID[liveChampID(p)]
		if c == nil {
			continue
		}
		// 1. 威胁权重: 输出装为主, 防御/辅助装算三成, 击杀加一点(封顶 8 个)
		w := 600 + float64(k.dmgGold) + 0.3*float64(k.otherGold) + 250*float64(min(p.Scores.Kills, 8))
		fap, fad := c.Feat.AP, c.Feat.AD
		if k.apN+k.adN >= 2 { // 出了两件以上带伤害属性的装备: 按装备修正伤害类型(AP 韦鲁斯、AD 卡莎)
			ia := float64(k.apN) / float64(k.apN+k.adN)
			tot := fap + fad
			fap, fad = 0.5*fap+0.5*ia*tot, 0.5*fad+0.5*(1-ia)*tot
		}
		ts = append(ts, threat{p, c, w, fap > fad})
		sw += w
		ap += w * fap
		ad += w * fad
	}
	th.EnemyMR, th.EnemyArmor, th.EnemyHeal = int(math.Floor(mr+1e-9)), int(math.Floor(armorN+1e-9)), int(math.Floor(heal+1e-9))
	if mr >= 3 && (me == nil || me.Dmg != "ad") {
		add("对面已经出了 "+strconv.Itoa(int(math.Floor(mr+1e-9)))+" 件魔抗装 → 法穿提前", map[string]float64{"mpen": 2.0})
	}
	if armorN >= 3 && (me == nil || me.Dmg != "ap") {
		add("对面已经出了 "+strconv.Itoa(int(math.Floor(armorN+1e-9)))+" 件护甲装 → 穿甲提前", map[string]float64{"armpen": 2.0})
	}
	if heal >= 3 {
		add("对面吸血/治疗装成型("+strconv.Itoa(int(math.Floor(heal+1e-9)))+" 件) → 重伤提前", map[string]float64{"grievous": 1.5})
	}
	dmgDone := false
	if len(ts) >= 2 && sw > 0 {
		dmgDone = true
		ap, ad = ap/sw, ad/sw
		th.AP, th.AD = ap, ad
		switch {
		case ap >= 0.6:
			add(fmt.Sprintf("按对面各人的发育和出装算, 约 %d%% 伤害是法术 → 魔抗收益高", int(ap*100)), map[string]float64{"mr": math.Min(3, 1.5+(ap-0.6)*6)})
		case ad >= 0.6:
			add(fmt.Sprintf("按对面各人的发育和出装算, 约 %d%% 伤害是物理 → 护甲收益高", int(ad*100)), map[string]float64{"armor": math.Min(3, 1.5+(ad-0.6)*6)})
		}
	}
	// 2. 最肥的那个: 按权重从高到低找第一个够格的(权重是其余人平均的 1.5 倍以上, 4 杀以上且杀的不比死的少)
	front := me != nil && (me.Class == "fighter" || me.Class == "tank")
	if len(ts) >= 3 {
		sort.SliceStable(ts, func(a, b int) bool { return ts[a].w > ts[b].w })
		for i, top := range ts { // 记下最肥且「够格」(4 杀以上、杀的不比死的少)的那个, 出装按风格定门槛(itemplan_threat.go)
			if th.Name != "" || top.p.Scores.Kills < 4 || top.p.Scores.Kills < top.p.Scores.Deaths {
				continue
			}
			rest := 0.0
			for j, t := range ts {
				if j != i {
					rest += t.w
				}
			}
			th.ChampID = top.c.ID
			th.Name, th.Class, th.Magic = top.c.Title, top.c.Class, top.magic
			th.Ratio = top.w / math.Max(rest/float64(len(ts)-1), 1)
			th.Kills, th.Deaths = top.p.Scores.Kills, top.p.Scores.Deaths
			th.KDA = strconv.Itoa(top.p.Scores.Kills) + "/" + strconv.Itoa(top.p.Scores.Deaths) + "/" + strconv.Itoa(top.p.Scores.Assists)
		}
		for i, top := range ts {
			rest := 0.0
			for j, t := range ts {
				if j != i {
					rest += t.w
				}
			}
			rest /= float64(len(ts) - 1)
			k, d := top.p.Scores.Kills, top.p.Scores.Deaths
			if top.w < 1.5*rest || k < 4 || k < d {
				continue
			}
			kda := strconv.Itoa(k) + "/" + strconv.Itoa(d) + "/" + strconv.Itoa(top.p.Scores.Assists)
			res, resName := "armor", "护甲"
			if top.magic {
				res, resName = "mr", "魔抗"
			}
			name := top.c.Title
			switch {
			case !front && (top.c.Class == "assassin" || top.c.Class == "mage" || isDiverChamp(top.c) || (top.c.Class == "marksman" && top.magic)):
				// 后排对会切人的/爆发威胁: 保命装是互相替代的几种, 合计封顶(不叠抗性, 不单独触发强插)
				if me != nil && me.Dmg == "ap" {
					w := map[string]float64{"stasis": 1.0, "shield": 0.4}
					if top.magic {
						w["spellshield"] = 0.8
					}
					add("对面 "+name+"("+kda+")最肥、会切后排 → 防"+name+": 金身/女妖这类保命装", w)
				} else { // 物理输出没有金身: 护盾/吸血类(饮血剑、不朽盾弓、饮魔刀)
					w := map[string]float64{"shield": 0.8}
					w[res] = 0.4
					add("对面 "+name+"("+kda+")最肥、会切后排 → 防"+name+": 护盾类保命装(饮血剑/不朽盾弓/饮魔刀)", w)
				}
			case top.c.Class == "marksman" && !top.magic:
				add("对面 "+name+"("+kda+")最肥、靠普攻输出 → 防"+name+": 护甲(反甲/冰心/兰顿)", map[string]float64{"armor": 1.2})
			default:
				add("对面 "+name+"("+kda+")最肥 → 防"+name+": "+resName+"和生命", map[string]float64{res: 1.0, "hp": 0.4})
			}
			break
		}
	}
	// 4. 队友已经有重伤(只略降)
	healers := 0
	for _, t := range ts {
		if isHealerChamp(t.c) {
			healers++
		}
	}
	th.Healers = healers
	if healers > 0 || heal >= 3 {
		for _, p := range allies {
			if kitOf(p).tags["grievous"] {
				th.AllyGrievous = true
				name := p.ChampionName
				if c := db.byID[liveChampID(p)]; c != nil {
					name = c.Title
				}
				add("队友 "+name+" 已经有重伤 → 重伤可以稍晚", map[string]float64{"grievous": -0.5})
				break
			}
		}
	}
	// 5. 战士/坦克: 一种伤害明显为主时平衡生命和抗性(两种差不多时这个比例不准, 不用)
	if front && hp > 0 && dmgDone && (ap >= 0.6 || ad >= 0.6) {
		r, rt, rn := armor, "armor", "护甲"
		if ap > ad {
			r, rt, rn = mres, "mr", "魔抗"
		}
		target := 7.5*r + 750
		switch {
		case hp < target-150:
			add(fmt.Sprintf("你现在 %.0f 生命 / %.0f %s, 生命偏低 → 先补生命", hp, r, rn), map[string]float64{"hp": 0.8})
		case hp > target+400:
			add(fmt.Sprintf("你现在 %.0f 生命 / %.0f %s, 抗性偏低 → 先补%s", hp, r, rn, rn), map[string]float64{rt: 0.8})
		}
	}
	return boost, reasons, dmgDone, th
}

// liveThreat 局内威胁的结构化结果(出装决定「针对装要不要提前」用)
type liveThreat struct {
	AP, AD        float64 // 按发育和出装加权的对面伤害占比
	ChampID       int     // 最肥敌人的英雄 ID(用于突进战士判定)
	Name, Class   string  // 最肥且够格的敌人
	Magic         bool    // 他打的是法术伤害(看出装)
	Ratio         float64 // 他的威胁权重 ÷ 其余敌人平均
	Kills, Deaths int
	KDA           string
	Healers       int  // 对面强回复英雄数
	AllyGrievous  bool // 队友已经有重伤
	EnemyMR       int  // 对面魔抗成装折算件数
	EnemyArmor    int  // 对面护甲成装折算件数
	EnemyHeal     int  // 对面吸血/治疗成装折算件数
}
