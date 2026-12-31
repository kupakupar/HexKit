// decisions.go — 本机记录每次三选一(只存本机, 不上传): 当时的三张卡、估计胜率、推荐了哪张/为什么、实际点了哪张、
// 之前已选的海克斯和身上的成装、乐队/贴纸/卡底信号/同屏刷新序列与计分板对账; 对局结束再补一行输赢与全场海克斯。
//
// 文件: 数据目录 decisions.jsonl, 每行一个 JSON; 超过 4MB 改名 decisions.jsonl.1 重新开始。
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// decisionReroll 记录同一屏三选一里发生的一次刷新跳转。
type decisionReroll struct {
	Slot     int     `json:"slot"`
	From     string  `json:"from"`
	To       string  `json:"to"`
	FromEst  float64 `json:"fromEst,omitempty"`
	ToEst    float64 `json:"toEst,omitempty"`
	Followed bool    `json:"followed,omitempty"` // 刷掉的是当时建议刷的那张卡
}

// decisionTabStats 赛后与战绩 playerAugment1..6 对账的局内识别准确率统计。
type decisionTabStats struct {
	SelfFound  int `json:"selfFound,omitempty"`
	SelfRight  int `json:"selfRight,omitempty"`
	SelfTotal  int `json:"selfTotal,omitempty"`
	OtherFound int `json:"otherFound,omitempty"`
	OtherRight int `json:"otherRight,omitempty"`
	OtherTotal int `json:"otherTotal,omitempty"`
}

type decisionRec struct {
	T      string    `json:"t"`
	Kind   string    `json:"kind"` // offer / result / picks
	Game   int64     `json:"game,omitempty"`
	Champ  int       `json:"champ,omitempty"`
	Round  int       `json:"round,omitempty"` // 本局第几屏(卡片重叠判断; 0 = 不确定)
	Cards  []string  `json:"cards,omitempty"`
	Est    []float64 `json:"est,omitempty"`
	Rec    string    `json:"rec,omitempty"`   // 推荐的卡
	RecBy  string    `json:"recBy,omitempty"` // data(胜率最高) / combo / trap / situ / needs / think(没有胜率数据时按推理)
	Top    string    `json:"top,omitempty"`   // 胜率最高的卡(和推荐不同时看改推规则)
	Picked string    `json:"picked,omitempty"`
	Prior  []string  `json:"prior,omitempty"`
	Items  []string  `json:"items,omitempty"`
	DB     string    `json:"db,omitempty"`
	Ver    string    `json:"ver,omitempty"`
	Win    *bool     `json:"win,omitempty"`
	// 赛后(kind=picks): 战绩里自己最终的海克斯, 以及全场 10 人 [英雄, 队伍, 海克斯...]
	Augs     []string       `json:"augs,omitempty"`
	All      [][]string     `json:"all,omitempty"`
	Adj      []float64      `json:"adj,omitempty"`      // 每张卡的分轮修正(已含在 est 里)
	CAdj     []float64      `json:"cadj,omitempty"`     // 每张卡的情境修正(统一估值 V = est + cadj; 攒够后用来检验各项修正的数值)
	AdjParts []augAdjDetail `json:"adjParts,omitempty"` // 每张卡的情境修正分项(needs/item/soft/combo/sticker; 全零时省略)
	// 向后兼容扩展字段(旧记录缺失时均为零值)
	Band       string            `json:"band,omitempty"`       // 本局乐队
	Stickers   []string          `json:"stickers,omitempty"`   // 每张卡的心之钢贴纸(全部为空时省略)
	Badges     [][]string        `json:"badges,omitempty"`     // 每张卡的卡底官方信号(全部为空时省略)
	RerollRec  string            `json:"rerollRec,omitempty"`  // 当时最建议刷的卡 id
	RerollGain float64           `json:"rerollGain,omitempty"` // 建议刷卡的期望收益
	Rerolls    []decisionReroll  `json:"rerolls,omitempty"`    // 本屏内记录到的刷新序列
	OtherFacts *tabOtherFacts    `json:"otherFacts,omitempty"` // Tab 识别到的其他 9 人保守海克斯快照
	TabStats   *decisionTabStats `json:"tabStats,omitempty"`   // 赛后对账准确率(kind=picks)
}

// augShown 覆盖层最近一次显示的推荐(三选一收起时和点击一起记下来, 同时追踪同屏刷新序列)
var augShown struct {
	sync.Mutex
	at         time.Time
	game       int64
	cards      []string
	est        []float64
	adj        []float64
	cadj       []float64
	adjParts   []augAdjDetail
	rec        string
	by         string
	top        string
	round      int
	band       string
	stickers   []string
	badges     [][]string
	rerollRec  string
	rerollGain float64
	rerolls    []decisionReroll
	slotID     [3]string
	slotEst    [3]float64
}

func cloneStringMatrix(src [][]string) [][]string {
	if len(src) == 0 {
		return nil
	}
	out := make([][]string, len(src))
	for i, row := range src {
		if len(row) > 0 {
			out[i] = slices.Clone(row)
		}
	}
	return out
}

func readRerollRecFor(cs []augChoice) (string, float64) {
	rerollCache.Lock()
	gain := slices.Clone(rerollCache.gain)
	rerollCache.Unlock()
	if len(gain) != len(cs) {
		return "", 0
	}
	top := -1
	for i, c := range cs {
		if c.Reroll == 1 && !c.Ambig && gain[i] >= 0.002 && (top < 0 || gain[i] > gain[top]) {
			top = i
		}
	}
	if top < 0 {
		return "", 0
	}
	return cs[top].ID, gain[top]
}

func noteAugShown(cs []augChoice, tv *thinkView, round int) {
	var ids []string
	var est, adj []float64
	rec, top, by := "", "", "data"
	topEst := 0.0
	var stickers []string
	hasSticker := false
	var badges [][]string
	hasBadge := false
	var curSlotID [3]string
	var curSlotEst [3]float64
	for _, c := range cs {
		ids = append(ids, c.ID)
		est = append(est, c.Est)
		adj = append(adj, c.StageAdj)
		stickers = append(stickers, c.Sticker)
		if c.Sticker != "" {
			hasSticker = true
		}
		if len(c.Badges) > 0 {
			badges = append(badges, slices.Clone(c.Badges))
			hasBadge = true
		} else {
			badges = append(badges, nil)
		}
		if c.Slot >= 0 && c.Slot < 3 {
			curSlotID[c.Slot] = c.ID
			curSlotEst[c.Slot] = c.Est
		}
		if c.Best {
			rec = c.ID
		}
		if c.Est > topEst {
			top, topEst = c.ID, c.Est
		}
	}
	if !hasSticker {
		stickers = nil
	}
	if !hasBadge {
		badges = nil
	}
	band := headlinerNow()
	if tv != nil {
		if tv.band != "" {
			band = tv.band
		}
		switch {
		case tv.res.SwitchBy != "":
			by = tv.res.SwitchBy
		case topEst == 0:
			by = "think"
		}
	}
	rerRec, rerGain := readRerollRecFor(cs)
	game := session.GameID()
	now := time.Now()

	augShown.Lock()
	defer augShown.Unlock()
	sameOffer := !augShown.at.IsZero() && augShown.game == game && now.Sub(augShown.at) <= 120*time.Second
	if sameOffer && len(augShown.cards) > 0 && len(ids) > 0 {
		overlap := 0
		prevSet := map[string]bool{}
		for _, id := range augShown.cards {
			prevSet[id] = true
		}
		for _, id := range ids {
			if prevSet[id] {
				overlap++
			}
		}
		if overlap == 0 && now.Sub(augShown.at) > 2*time.Second {
			sameOffer = false
		}
	}
	if !sameOffer {
		augShown.rerolls = nil
	} else {
		// 检测同一屏里某卡位换了新卡(且新卡不是之前别的卡位已有), 记录刷新序列
		prevAll := map[string]bool{}
		for _, id := range augShown.slotID {
			if id != "" {
				prevAll[id] = true
			}
		}
		for k := 0; k < 3; k++ {
			oldID, newID := augShown.slotID[k], curSlotID[k]
			if oldID == "" || newID == "" || oldID == newID || prevAll[newID] {
				continue
			}
			dup := false
			if n := len(augShown.rerolls); n > 0 {
				last := augShown.rerolls[n-1]
				dup = last.Slot == k && last.From == oldID && last.To == newID
			}
			if !dup {
				augShown.rerolls = append(augShown.rerolls, decisionReroll{
					Slot:     k,
					From:     oldID,
					To:       newID,
					FromEst:  augShown.slotEst[k],
					ToEst:    curSlotEst[k],
					Followed: augShown.rerollRec != "" && augShown.rerollRec == oldID,
				})
			}
		}
	}

	augShown.at, augShown.game = now, game
	augShown.cards, augShown.est, augShown.rec, augShown.by, augShown.top = ids, est, rec, by, top
	augShown.adj, augShown.round = adj, round
	augShown.band, augShown.stickers, augShown.badges = band, stickers, badges
	augShown.rerollRec, augShown.rerollGain = rerRec, rerGain
	augShown.slotID, augShown.slotEst = curSlotID, curSlotEst
	augShown.cadj = nil
	augShown.adjParts = nil
	if tv != nil && len(tv.res.Adj) == len(cs) {
		augShown.cadj = append([]float64(nil), tv.res.Adj...)
	}
	if tv != nil && len(tv.res.AdjParts) == len(cs) {
		for _, p := range tv.res.AdjParts {
			if p != (augAdjDetail{}) {
				augShown.adjParts = slices.Clone(tv.res.AdjParts)
				break
			}
		}
	}
}

var decisionMu sync.Mutex

func decisionWrite(r decisionRec) {
	r.T = time.Now().Format("2006-01-02T15:04:05")
	r.Ver = appVersion
	b, err := json.Marshal(r)
	if err != nil {
		return
	}
	decisionMu.Lock()
	defer decisionMu.Unlock()
	p := filepath.Join(dataDir(), "decisions.jsonl")
	if st, err := os.Stat(p); err == nil && st.Size() > 4<<20 {
		_ = os.Rename(p, p+".1")
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return
	}
	_, _ = f.Write(append(b, '\n'))
	f.Close()
}

func finalOwnedItems(myItems []int, db *recoDB) []string {
	if db == nil || len(myItems) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, itID := range myItems {
		sid := strconv.Itoa(itID)
		it := db.Items[sid]
		if it != nil && it.Canon != "" {
			if canon := db.Items[it.Canon]; canon != nil {
				sid, it = it.Canon, canon
			}
		}
		if it != nil && it.Final && !seen[sid] {
			seen[sid] = true
			out = append(out, sid)
		}
	}
	return out
}

func dedupStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

// decisionOffer 三选一收起、记下了点击的卡时调用(prior = 这次之前已选的)
func decisionOffer(picked string, prior []string) {
	sn := session.Snapshot()
	augShown.Lock()
	fresh := !augShown.at.IsZero() && time.Since(augShown.at) < 120*time.Second && (augShown.game == 0 || sn.GameID == 0 || augShown.game == sn.GameID)
	r := decisionRec{
		Kind:       "offer",
		Cards:      slices.Clone(augShown.cards),
		Est:        slices.Clone(augShown.est),
		Adj:        slices.Clone(augShown.adj),
		CAdj:       slices.Clone(augShown.cadj),
		AdjParts:   slices.Clone(augShown.adjParts),
		Rec:        augShown.rec,
		RecBy:      augShown.by,
		Top:        augShown.top,
		Picked:     picked,
		Round:      augShown.round,
		Band:       augShown.band,
		Stickers:   slices.Clone(augShown.stickers),
		Badges:     cloneStringMatrix(augShown.badges),
		RerollRec:  augShown.rerollRec,
		RerollGain: augShown.rerollGain,
		Rerolls:    slices.Clone(augShown.rerolls),
	}
	if fresh {
		augShown.rerolls = nil // 本屏已落盘, 下一屏从空开始记刷新
	}
	augShown.Unlock()
	in := picked == ""
	for _, c := range r.Cards {
		in = in || c == picked
	}
	if !fresh || len(r.Cards) == 0 || !in { // 点的卡不在这一轮显示的卡里: 快照不是这一轮的, 不记
		return
	}
	r.Game, r.Champ = sn.GameID, sn.MyChamp
	r.Prior = dedupStrings(prior)
	db := curDB()
	r.Items = finalOwnedItems(sn.MyItems, db)
	if db != nil {
		r.DB = db.Generated
	}
	if other := tabOtherAugFacts(r.Game); len(other.Players) > 0 {
		r.OtherFacts = &other
	}
	decisionWrite(r)
}

var (
	decisionLastResult int64
	decisionResultBusy atomic.Bool
)

func isEndGamePhase(phase string) bool {
	return phase == "PreEndOfGame" || phase == "WaitingForStats" || phase == "EndOfGame"
}

func isDecisionResultDone(game int64) bool {
	if game == 0 {
		return false
	}
	decisionMu.Lock()
	done := decisionLastResult == game
	decisionMu.Unlock()
	return done
}

// triggerDecisionResult 幂等触发赛后结算读取(WSS 与 lcuWatchLoop 轮询共用单飞防重入)。
func triggerDecisionResult() {
	if !decisionResultBusy.CompareAndSwap(false, true) {
		return
	}
	defer decisionResultBusy.Store(false)
	decisionResult()
}

// decisionResult 对局结束: 从结算数据读输赢, 补一行(同一局只记一次; 重试拉长到 ~36 秒覆盖 WaitingForStats)
func decisionResult() {
	for try := 0; try < 12; try++ {
		time.Sleep(3 * time.Second)
		if decisionResultOnce() {
			return
		}
	}
}

// markDecisionNonKIWIDone 对已确认的非海克斯对局记入 decisionLastResult, 防止停留在结算页时轮询反复唤醒 EOG 读取。
func markDecisionNonKIWIDone(gameID int64, gameMode string) bool {
	if gameMode == "" || gameMode == "KIWI" {
		return false
	}
	if gameID != 0 {
		decisionMu.Lock()
		decisionLastResult = gameID
		decisionMu.Unlock()
	}
	return true
}

// decisionResultOnce 读一次结算数据; 写进去了(或确定不用写)返回 true
func decisionResultOnce() bool {
	cli, port, token, err := lcuClient()
	if err != nil {
		return false
	}
	b, err := lcuGet(cli, port, token, "/lol-end-of-game/v1/eog-stats-block")
	if err != nil {
		return false
	}
	var eog struct {
		GameID   int64  `json:"gameId"`
		GameMode string `json:"gameMode"`
		Local    struct {
			ChampionID int            `json:"championId"`
			Stats      map[string]any `json:"stats"`
		} `json:"localPlayer"`
		Teams []struct {
			IsPlayerTeam  bool `json:"isPlayerTeam"`
			IsWinningTeam bool `json:"isWinningTeam"`
		} `json:"teams"`
	}
	if json.Unmarshal(b, &eog) != nil || eog.GameID == 0 {
		return false
	}
	if isDecisionResultDone(eog.GameID) || markDecisionNonKIWIDone(eog.GameID, eog.GameMode) { // 只记海克斯大乱斗(结算数据没写模式时照记)
		return true
	}
	var win *bool
	for _, t := range eog.Teams {
		if t.IsPlayerTeam {
			w := t.IsWinningTeam
			win = &w
		}
	}
	if win == nil {
		if v, ok := eog.Local.Stats["WIN"]; ok {
			w := v != nil && v != 0.0 && v != "0" && v != false
			win = &w
		}
	}
	if win == nil {
		return false
	}
	prior := dedupStrings(session.AugPicked())
	other := tabOtherAugFacts(eog.GameID)
	rec := decisionRec{
		Kind:  "result",
		Game:  eog.GameID,
		Champ: eog.Local.ChampionID,
		Prior: prior,
		Win:   win,
		Band:  headlinerNow(),
	}
	if len(other.Players) > 0 {
		rec.OtherFacts = &other
	}
	decisionWrite(rec)
	go decisionPicks(eog.GameID, eog.Local.ChampionID, prior, other)
	decisionMu.Lock()
	decisionLastResult = eog.GameID // 写进去了才算记过
	decisionMu.Unlock()
	logf("decisions: 对局 %s 结束(%s), 局内认出已选 %d 张", strconv.FormatInt(eog.GameID, 10), map[bool]string{true: "胜", false: "负"}[*win], len(prior))
	logGameSummary()
	return true
}

// reconcileTabPicks 纯逻辑核对局内已选(自己 + 其他 9 人 Tab 识别)与赛后战绩 playerAugment。
func reconcileTabPicks(myFinal []string, allRows [][]string, myChamp int, myTeam string, inGame []string, other tabOtherFacts) (decisionTabStats, []string) {
	inGame = dedupStrings(inGame)
	finalSelf := map[string]bool{}
	for _, id := range myFinal {
		finalSelf[id] = true
	}
	var stats decisionTabStats
	stats.SelfFound = len(inGame)
	stats.SelfTotal = len(myFinal)
	var wrong []string
	for _, id := range inGame {
		if finalSelf[id] {
			stats.SelfRight++
		} else {
			wrong = append(wrong, augName(id))
		}
	}

	// 汇总其他 9 人真实海克斯(按英雄 ID 与按敌我阵营分别建索引)
	byChamp := map[int]map[string]bool{}
	bySide := map[bool]map[string]bool{true: {}, false: {}}
	for _, row := range allRows {
		if len(row) < 2 {
			continue
		}
		cid, _ := strconv.Atoi(row[0])
		tid := row[1]
		if cid == myChamp && (myTeam == "" || tid == myTeam) {
			continue
		}
		augs := row[2:]
		stats.OtherTotal += len(augs)
		if byChamp[cid] == nil {
			byChamp[cid] = map[string]bool{}
		}
		isEnemy := myTeam != "" && tid != myTeam
		for _, a := range augs {
			byChamp[cid][a] = true
			if myTeam != "" {
				bySide[isEnemy][a] = true
			}
		}
	}
	for _, p := range other.Players {
		for _, a := range dedupStrings(p.AugIDs) {
			stats.OtherFound++
			if p.ChampID > 0 {
				if byChamp[p.ChampID][a] {
					stats.OtherRight++
				}
			} else if myTeam != "" && bySide[p.Enemy][a] {
				stats.OtherRight++
			}
		}
	}
	return stats, wrong
}

// decisionPicks 赛后从客户端战绩读全场 10 人最终的海克斯(playerAugment1..6), 补一行 kind=picks:
// 优先按 PUUID/SummonerID 匹配本人, 对 inGame 去重, 并核对全场 9 人 Tab 识别精准率/召回率。
func decisionPicks(gameID int64, myChamp int, inGame []string, other tabOtherFacts) {
	for try := 0; try < 6; try++ { // 战绩要过一会儿才写好
		time.Sleep(10 * time.Second)
		cli, port, token, err := lcuClient()
		if err != nil {
			continue
		}
		b, err := lcuGet(cli, port, token, "/lol-match-history/v1/games/"+strconv.FormatInt(gameID, 10))
		if err != nil {
			continue
		}
		var g struct {
			Participants []struct {
				ParticipantID int            `json:"participantId"`
				ChampionID    int            `json:"championId"`
				TeamID        int            `json:"teamId"`
				Stats         map[string]any `json:"stats"`
			} `json:"participants"`
			ParticipantIdentities []struct {
				ParticipantID int `json:"participantId"`
				Player        struct {
					Puuid      string `json:"puuid"`
					SummonerID int64  `json:"summonerId"`
				} `json:"player"`
			} `json:"participantIdentities"`
		}
		if json.Unmarshal(b, &g) != nil || len(g.Participants) == 0 {
			continue
		}
		myPID := 0
		if me, err := getCurrentSummoner(cli, port, token); err == nil && me != nil {
			for _, pi := range g.ParticipantIdentities {
				if (me.Puuid != "" && pi.Player.Puuid == me.Puuid) || (me.SummonerID != 0 && pi.Player.SummonerID == me.SummonerID) {
					myPID = pi.ParticipantID
					break
				}
			}
		}
		r := decisionRec{Kind: "picks", Game: gameID, Champ: myChamp}
		myTeam := ""
		for _, p := range g.Participants {
			tidStr := strconv.Itoa(p.TeamID)
			row := []string{strconv.Itoa(p.ChampionID), tidStr}
			var augs []string
			for k := 1; k <= 6; k++ {
				if v, ok := p.Stats["playerAugment"+strconv.Itoa(k)].(float64); ok && v > 0 {
					augs = append(augs, strconv.Itoa(int(v)))
				}
			}
			row = append(row, augs...)
			r.All = append(r.All, row)
			isMe := (myPID > 0 && p.ParticipantID == myPID) || (myPID == 0 && p.ChampionID == myChamp)
			if isMe {
				r.Augs = augs
				r.Champ = p.ChampionID
				myTeam = tidStr
			}
		}
		stats, wrong := reconcileTabPicks(r.Augs, r.All, r.Champ, myTeam, inGame, other)
		r.TabStats = &stats
		if len(other.Players) > 0 {
			r.OtherFacts = &other
		}
		decisionWrite(r)
		logf("decisions: 对局 %d 战绩海克斯: 自己 %v(全场 %d 人); 自己认出 %d 对 %d 错 %v 漏 %d; 他人 Tab 认出 %d 对 %d(共 %d)",
			gameID, r.Augs, len(r.All), stats.SelfFound, stats.SelfRight, wrong, max(0, stats.SelfTotal-stats.SelfRight),
			stats.OtherFound, stats.OtherRight, stats.OtherTotal)
		return
	}
	logf("decisions: 对局 %d 一分钟内没读到战绩里的海克斯", gameID)
}

// logGameSummary 每局结束一行诊断汇总: 三选一/第几屏/计分板/血包/死亡回顾各自工作没有(别人电脑上出问题时先看这一行)
func logGameSummary() {
	screens, reliable, seen := screenCards()
	reads, picks := tabSummary()
	nSpots, cached := relicSpotCounts()
	drSamples, drHits := deathRecapHealth()
	logf("局末汇总: 三选一 %d 屏(见过 %d 张卡, 第几屏%s) | 计分板读到 %d 次, 认出已选 %d 张 | 血包位置 %d 个(上局存的 %d 个), 计分板校准 %d 次 | 死亡回顾检测 %d/%d",
		len(screens), len(seen), map[bool]string{true: "数得准", false: "数不准"}[reliable], reads, picks, nSpots, cached, tabRelicCalib.Load(), drHits, drSamples)
	tabRelicCalib.Store(0)
}
