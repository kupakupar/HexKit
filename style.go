// style.go — 出装风格: 激进 / 均衡 / 稳健
//
// 用户 10-18: 「我自信可以躲多个技能, 出装就可以激进一点; 操作不太好, 就需要装备来弥补」。
// 同一局面下, 操作好的人前几件堆输出、少出保命装; 常被抓死的人早点补生命/抗性/保命装更划算。
//
// 风格 rho ∈ [-1, 1](负 = 稳健, 正 = 激进):
//   - 玩家在托盘里选了激进/均衡/稳健 → 固定 +0.7 / 0 / -0.7
//   - 自动(默认): 按自己最近的海克斯大乱斗(本机客户端战绩, 只读自己的对局): 你每 10 分钟阵亡数 ÷ 同局同职业英雄的平均
//     (前排本来就死得多, 按职业比才公平), ≥6 局才算; 比平均多死 → 稳健, 少死 → 激进。本局死得明显比别人多时再往稳健拉一点。
//
// 用在出装上(itemplan.go): 没有已买装备带方向时按风格挑核心(稳健挑偏坦的那套、激进挑偏输出的, 局数不能差太多);
// 情境装按「防御属性占比」加减分; 局势带来的抗性/保命加权按风格放大或减弱; 稳健时前三件里没有保命/防御装就插一件。
package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"sync"
	"time"

	"hexkit/internal/atomicfile"
)

type styleOther struct {
	Class  string `json:"c"`
	Deaths int    `json:"d"`
}

type styleGame struct {
	ID      int64        `json:"id"`
	At      int64        `json:"at"` // 对局创建时间(毫秒)
	Champ   int          `json:"champ"`
	Class   string       `json:"class"`
	Deaths  int          `json:"deaths"`
	Minutes float64      `json:"min"`
	Others  []styleOther `json:"others"`
}

var styleState struct {
	sync.Mutex
	puuid    string // 这份战绩画像是哪个账号的(换号就清掉)
	games    []styleGame
	loaded   bool
	lastTry  time.Time
	dirty    bool // 刚打完一局: 尽快刷新(没读到新对局时有限重试)
	dirtyTry int
	running  bool
}

type styleFileData struct {
	Puuid string      `json:"puuid"`
	Games []styleGame `json:"games"`
}

func styleFile() string { return filepath.Join(dataDir(), "style_profile.json") }

func styleLoad() {
	styleState.Lock()
	defer styleState.Unlock()
	if styleState.loaded {
		return
	}
	styleState.loaded = true
	if b, err := os.ReadFile(styleFile()); err == nil {
		var d styleFileData
		if json.Unmarshal(b, &d) == nil {
			styleState.puuid, styleState.games = d.Puuid, d.Games
		}
	}
}

func styleSave(puuid string, games []styleGame) {
	_ = atomicfile.WriteJSON(styleFile(), styleFileData{puuid, games}, "")
}

// styleLoop 客户端在、不在对局里时, 每 30 分钟(或刚打完一局)读一次自己最近的海克斯大乱斗战绩
func styleLoop() {
	time.Sleep(20 * time.Second)
	for {
		styleState.Lock()
		due := (styleState.dirty && time.Since(styleState.lastTry) > 50*time.Second) || time.Since(styleState.lastTry) > 30*time.Minute
		styleState.Unlock()
		if !styleBusy() && due {
			styleRefresh()
		}
		time.Sleep(time.Minute)
	}
}

func styleMarkDirty() {
	styleState.Lock()
	styleState.dirty, styleState.dirtyTry = true, 0
	styleState.Unlock()
}

func styleBusy() bool {
	return session.IsBusyInStyle()
}

// styleRefresh 最近 30 场里没记过的海克斯大乱斗, 逐场读详情(同局 10 人的阵亡和职业)
func styleRefresh() {
	styleLoad()
	styleState.Lock()
	if styleState.running {
		styleState.Unlock()
		return
	}
	styleState.running, styleState.lastTry = true, time.Now()
	if styleState.dirty { // 赛后: 战绩可能还没入库, 最多重试 5 次(约 5 分钟)
		styleState.dirtyTry++
		if styleState.dirtyTry >= 5 {
			styleState.dirty = false
		}
	}
	styleState.Unlock()
	defer func() {
		styleState.Lock()
		styleState.running = false
		styleState.Unlock()
	}()
	cli, port, token, err := lcuClient()
	if err != nil {
		return
	}
	me, err := getCurrentSummoner(cli, port, token)
	if err != nil || me.Puuid == "" {
		return
	}
	styleState.Lock()
	if styleState.puuid != me.Puuid { // 换了账号: 别把上一个号的表现算到这个号头上
		styleState.puuid, styleState.games = me.Puuid, nil
	}
	have := map[int64]bool{}
	for _, g := range styleState.games {
		have[g.ID] = true
	}
	styleState.Unlock()
	b, err := lcuGet(cli, port, token, "/lol-match-history/v1/products/lol/current-summoner/matches?begIndex=0&endIndex=29")
	if err != nil {
		return
	}
	var list struct {
		Games struct {
			Games []mhGame `json:"games"`
		} `json:"games"`
	}
	if json.Unmarshal(b, &list) != nil {
		return
	}
	var add []styleGame
	for _, g := range list.Games.Games {
		if have[g.GameID] || !(isMayhemQueue(g.QueueID) || g.GameMode == "KIWI") || g.GameDuration < 300 {
			continue
		}
		if styleBusy() { // 进了选人/对局: 停下, 下次接着读
			break
		}
		db, err := lcuGet(cli, port, token, "/lol-match-history/v1/games/"+strconv.FormatInt(g.GameID, 10))
		if err != nil {
			continue
		}
		var full mhGame
		if json.Unmarshal(db, &full) != nil || len(full.Participants) < 6 {
			continue
		}
		myPID := 0
		for _, pi := range full.ParticipantIdentities {
			if (me.Puuid != "" && pi.Player.Puuid == me.Puuid) || (me.SummonerID != 0 && pi.Player.SummonerID == me.SummonerID) {
				myPID = pi.ParticipantID
			}
		}
		if myPID == 0 {
			continue
		}
		sg := styleGame{ID: g.GameID, At: g.GameCreation, Minutes: float64(full.GameDuration) / 60}
		for _, p := range full.Participants {
			c := champByID(p.ChampionID)
			cls := ""
			if c != nil {
				cls = c.Class
			}
			if p.ParticipantID == myPID {
				sg.Champ, sg.Class, sg.Deaths = p.ChampionID, cls, p.Stats.Deaths
			} else {
				sg.Others = append(sg.Others, styleOther{cls, p.Stats.Deaths})
			}
		}
		add = append(add, sg)
		time.Sleep(200 * time.Millisecond) // 本机接口, 也别连发
	}
	if len(add) == 0 {
		return
	}
	styleState.Lock()
	if styleState.puuid != me.Puuid {
		styleState.Unlock()
		return
	}
	styleState.dirty = false
	for _, g := range add {
		if !have[g.ID] {
			styleState.games = append(styleState.games, g)
		}
	}
	sort.Slice(styleState.games, func(a, b int) bool { return styleState.games[a].At > styleState.games[b].At })
	if len(styleState.games) > 40 {
		styleState.games = styleState.games[:40]
	}
	games := append([]styleGame(nil), styleState.games...)
	puuid := styleState.puuid
	styleState.Unlock()
	styleSave(puuid, games)
	rho, why := styleFromHistory(games)
	logf("style: 读了 %d 场新的海克斯大乱斗战绩(共 %d 场), 自动风格 %.2f(%s)", len(add), len(games), rho, why)
}

// styleFromHistory 最近 20 场的「历史生存表现」: 每一局先算同局同职业(没有就用同局其他 9 人)的每 10 分钟平均阵亡,
// 再跨局汇总成你的阵亡 ÷ 预期。这只说明你在这类局里死得多还是少(可能是操作、站位, 也可能是英雄职责), 所以:
// 不到 6 场返回 0; 按场数向均衡收缩(6 场时只算一半); 最多 ±0.6
func styleFromHistory(games []styleGame) (float64, string) {
	if len(games) > 20 {
		games = games[:20]
	}
	if len(games) < 6 {
		return 0, fmt.Sprintf("战绩只有 %d 场, 先按均衡", len(games))
	}
	var mine, expect float64
	for _, g := range games {
		var same, all [2]float64 // [Σ阵亡, 人数]
		for _, o := range g.Others {
			all[0] += float64(o.Deaths)
			all[1]++
			if o.Class == g.Class && g.Class != "" {
				same[0] += float64(o.Deaths)
				same[1]++
			}
		}
		if all[1] == 0 {
			continue
		}
		per := all[0] / all[1]
		if same[1] > 0 {
			per = same[0] / same[1]
		}
		// 按每 10 分钟归一化, 避免单场 30 分钟长局在汇总里占据 3 倍权重
		scale := 1.0
		if g.Minutes > 0 {
			scale = 10.0 / math.Max(g.Minutes, 5.0)
		}
		mine += float64(g.Deaths) * scale
		expect += per * scale
	}
	if expect <= 0 {
		return 0, "算不出"
	}
	ratio := mine / expect
	n := float64(len(games))
	rho := -(ratio - 1) * 1.5 * n / (n + 6)
	rho = math.Max(-0.6, math.Min(0.6, rho))
	return rho, fmt.Sprintf("近 %d 场你的阵亡是同局同职业的 %.2f 倍", len(games), ratio)
}

// buildStyle 当前出装风格: rho 和一句说明。live 局内: 本局自己的阵亡 / 全场平均阵亡 / 对局秒数
func buildStyle(myDeaths int, avgDeaths, gameTime float64) (float64, string) {
	return buildStyleFor(nil, myDeaths, avgDeaths, gameTime)
}

// buildStyleFor 结合己方英雄职责调整局内实时阵亡门槛(前排坦克/战士天然阵亡多, 放宽实时拉稳健的门槛)
func buildStyleFor(champ *dbChamp, myDeaths int, avgDeaths, gameTime float64) (float64, string) {
	switch lcuAutoGet().BuildStyle {
	case "aggr":
		return 0.7, "激进(你选的)"
	case "bal":
		return 0, "均衡(你选的)"
	case "safe":
		return -0.7, "稳健(你选的)"
	}
	styleLoad()
	styleState.Lock()
	games := append([]styleGame(nil), styleState.games...)
	styleState.Unlock()
	rho, why := styleFromHistory(games)
	minDeaths, deathMult := 3, 1.5
	if champ != nil && (champ.Class == "tank" || champ.Class == "fighter") {
		minDeaths, deathMult = 5, 1.85
	}
	if gameTime >= 360 && myDeaths >= minDeaths && avgDeaths > 0 && float64(myDeaths) >= deathMult*avgDeaths {
		rho -= 0.3
		why += fmt.Sprintf("; 本局已阵亡 %d 次(全场平均 %.1f)", myDeaths, avgDeaths)
	}
	rho = math.Max(-1, math.Min(1, rho))
	return rho, styleName(rho) + " · " + why
}

func styleName(rho float64) string {
	switch {
	case rho >= 0.3:
		return "激进"
	case rho <= -0.3:
		return "稳健"
	}
	return "均衡"
}

// itemDefShare 装备的防御投入占比(生命/护甲/魔抗/保命机制/韧性 vs 输出属性), 0~1; 没有相关属性返回 0.5(软排序里当中性)。
// 护盾/法术护盾/金身算同一种「保命机制」, 不重复计; 剔除破盾/软辅误标 shield
func itemDefShare(id string) float64 {
	it := curDB().Items[id]
	if it == nil {
		return 0.5
	}
	def, off := map[string]bool{}, 0
	for _, t := range it.Tags {
		switch t {
		case "hp", "armor", "mr", "tenacity":
			def[t] = true
		case "spellshield", "stasis":
			def["protect"] = true
		case "shield":
			if itemHasRealShield(id, it) {
				def["protect"] = true
			}
		case "ad", "ap", "crit", "onhit", "aspd", "armpen", "mpen", "pctdmg":
			off++
		}
	}
	if itemIsSelfProtect(id, it) {
		def["protect"] = true
	}
	if len(def)+off == 0 {
		return 0.5
	}
	return float64(len(def)) / float64(len(def)+off)
}

// survivalItem 后排/稳健时能提前的保命/防御装打分(0 = 不算):
//   - 必须具备真正的自保机制(豁免 itemDefShare < 0.5, 如不朽盾弓 6673)或护甲/魔抗且防御投入 >= 0.5;
//   - 剔除破盾(巨蛇之牙 6695)/纯肉误标护盾(振奋 3065)/软辅装;
//   - 必须兼容己方伤害类型, 且对后排优先带伤害属性的自保核心装(高于纯肉装兰顿/贾修/振奋/败魔)
func survivalItem(id, myDmg, threat string) float64 {
	it := curDB().Items[id]
	if it == nil || it.Boots || !itemMatchesDmg(it, myDmg) {
		return 0
	}
	has := map[string]bool{}
	for _, t := range it.Tags {
		has[t] = true
	}
	protect := itemIsSelfProtect(id, it)
	if !protect && !((has["armor"] || has["mr"]) && itemDefShare(id) >= 0.5) {
		return 0
	}
	// 非核心自保装仍需防御投入 >= 0.5
	if !selfProtectCore[id] && itemDefShare(id) < 0.5 {
		return 0
	}
	v := 1.0
	if protect {
		v += 1.0
	}
	if threat != "" && has[threat] {
		v += 0.8
	}
	// 带己方输出属性的自保装(中娅/女妖/饮魔刀/饮血/盾弓/死亡之舞/夜之锋刃)对后排显著优于纯肉装
	if (myDmg == "ad" && has["ad"]) || (myDmg == "ap" && has["ap"]) {
		v += 0.7
	}
	return v
}
