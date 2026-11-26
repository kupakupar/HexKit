// decisions.go — 本机记录每次三选一(只存本机, 不上传): 当时的三张卡、估计胜率、推荐了哪张/为什么、实际点了哪张、
// 之前已选的海克斯和身上的成装; 对局结束再补一行输赢。以后用来回头检验推荐(尤其社区组合、按本局情况改推那几条规则)。
//
// 文件: 数据目录 decisions.jsonl, 每行一个 JSON; 超过 4MB 改名 decisions.jsonl.1 重新开始。
package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"
)

type decisionRec struct {
	T      string    `json:"t"`
	Kind   string    `json:"kind"` // offer / result
	Game   int64     `json:"game,omitempty"`
	Champ  int       `json:"champ,omitempty"`
	Round  int       `json:"round,omitempty"` // 本局第几屏(卡片重叠判断; 0 = 不确定)
	Cards  []string  `json:"cards,omitempty"`
	Est    []float64 `json:"est,omitempty"`
	Rec    string    `json:"rec,omitempty"`   // 推荐的卡
	RecBy  string    `json:"recBy,omitempty"` // data(胜率最高) / combo / trap / situ / think(没有胜率数据时按推理)
	Top    string    `json:"top,omitempty"`   // 胜率最高的卡(和推荐不同时看改推规则)
	Picked string    `json:"picked,omitempty"`
	Prior  []string  `json:"prior,omitempty"`
	Items  []string  `json:"items,omitempty"`
	DB     string    `json:"db,omitempty"`
	Ver    string    `json:"ver,omitempty"`
	Win    *bool     `json:"win,omitempty"`
	// 赛后(kind=picks): 战绩里自己最终的海克斯, 以及全场 10 人 [英雄, 队伍, 海克斯...]
	Augs []string   `json:"augs,omitempty"`
	All  [][]string `json:"all,omitempty"`
	Adj  []float64  `json:"adj,omitempty"`  // 每张卡的分轮修正(已含在 est 里)
	CAdj []float64  `json:"cadj,omitempty"` // 每张卡的情境修正(统一估值 V = est + cadj; 攒够后用来检验各项修正的数值)
}

// augShown 覆盖层最近一次显示的推荐(三选一收起时和点击一起记下来)
var augShown struct {
	sync.Mutex
	at    time.Time
	cards []string
	est   []float64
	adj   []float64
	cadj  []float64
	rec   string
	by    string
	top   string
	round int
}

func noteAugShown(cs []augChoice, tv *thinkView, round int) {
	var ids []string
	var est, adj []float64
	rec, top, by := "", "", "data"
	topEst := 0.0
	for _, c := range cs {
		ids = append(ids, c.ID)
		est = append(est, c.Est)
		adj = append(adj, c.StageAdj)
		if c.Best {
			rec = c.ID
		}
		if c.Est > topEst {
			top, topEst = c.ID, c.Est
		}
	}
	if tv != nil {
		switch {
		case tv.res.SwitchBy != "":
			by = tv.res.SwitchBy
		case topEst == 0:
			by = "think"
		}
	}
	augShown.Lock()
	augShown.at, augShown.cards, augShown.est, augShown.rec, augShown.by, augShown.top = time.Now(), ids, est, rec, by, top
	augShown.adj, augShown.round = adj, round
	augShown.cadj = nil
	if tv != nil && len(tv.res.Adj) == len(cs) {
		augShown.cadj = append([]float64(nil), tv.res.Adj...)
	}
	augShown.Unlock()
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

// decisionOffer 三选一收起、记下了点击的卡时调用(prior = 这次之前已选的)
func decisionOffer(picked string, prior []string) {
	augShown.Lock()
	fresh := time.Since(augShown.at) < 15*time.Second
	r := decisionRec{Kind: "offer", Cards: augShown.cards, Est: augShown.est, Adj: augShown.adj, CAdj: augShown.cadj, Rec: augShown.rec, RecBy: augShown.by,
		Top: augShown.top, Picked: picked, Round: augShown.round}
	augShown.Unlock()
	in := picked == ""
	for _, c := range r.Cards {
		in = in || c == picked
	}
	if !fresh || len(r.Cards) == 0 || !in { // 点的卡不在这一轮显示的卡里: 快照不是这一轮的, 不记
		return
	}
	reco.Lock()
	r.Game, r.Champ, r.Prior = reco.gameID, reco.myChamp, prior
	reco.Unlock()
	if p := computeItemPlan(); p != nil {
		for _, row := range p.Rows {
			if row.State == "owned" {
				r.Items = append(r.Items, row.ID)
			}
		}
	}
	if db := curDB(); db != nil {
		r.DB = db.Generated
	}
	decisionWrite(r)
}

var decisionLastResult int64

// decisionResult 对局结束: 从结算数据读输赢, 补一行(同一局只记一次; 本局没有三选一记录也记, 方便算基线)
func decisionResult() {
	for try := 0; try < 3; try++ { // 结算数据可能还没齐: 有限重试
		time.Sleep(3 * time.Second)
		if decisionResultOnce() {
			return
		}
	}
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
	decisionMu.Lock()
	dup := decisionLastResult == eog.GameID
	decisionMu.Unlock()
	if dup || (eog.GameMode != "" && eog.GameMode != "KIWI") { // 只记海克斯大乱斗(结算数据没写模式时照记)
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
	reco.Lock()
	prior := append([]string(nil), reco.augPicked...)
	reco.Unlock()
	decisionWrite(decisionRec{Kind: "result", Game: eog.GameID, Champ: eog.Local.ChampionID, Prior: prior, Win: win})
	go decisionPicks(eog.GameID, eog.Local.ChampionID, prior)
	decisionMu.Lock()
	decisionLastResult = eog.GameID // 写进去了才算记过
	decisionMu.Unlock()
	logf("decisions: 对局 %s 结束(%s), 局内认出已选 %d 张", strconv.FormatInt(eog.GameID, 10), map[bool]string{true: "胜", false: "负"}[*win], len(prior))
	logGameSummary()
	return true
}

// decisionPicks 赛后从客户端战绩读全场 10 人最终的海克斯(playerAugment1..6), 补一行 kind=picks:
// 本机三选一记录里「选了哪张」大多记不到(读不到点击), 用「这一屏的卡 ∩ 最终海克斯」对账
func decisionPicks(gameID int64, myChamp int, inGame []string) {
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
				ChampionID int            `json:"championId"`
				TeamID     int            `json:"teamId"`
				Stats      map[string]any `json:"stats"`
			} `json:"participants"`
		}
		if json.Unmarshal(b, &g) != nil || len(g.Participants) == 0 {
			continue
		}
		r := decisionRec{Kind: "picks", Game: gameID, Champ: myChamp}
		for _, p := range g.Participants {
			row := []string{strconv.Itoa(p.ChampionID), strconv.Itoa(p.TeamID)}
			var augs []string
			for k := 1; k <= 6; k++ {
				if v, ok := p.Stats["playerAugment"+strconv.Itoa(k)].(float64); ok && v > 0 {
					augs = append(augs, strconv.Itoa(int(v)))
				}
			}
			row = append(row, augs...)
			r.All = append(r.All, row)
			if p.ChampionID == myChamp { // 大乱斗一局里不会有两个相同英雄
				r.Augs = augs
			}
		}
		decisionWrite(r)
		// 对账: 局内认出的已选(计分板/点击)和战绩里的最终海克斯对不对得上 —— 看计分板识别准不准
		final := map[string]bool{}
		for _, id := range r.Augs {
			final[id] = true
		}
		right, wrong := 0, []string{}
		for _, id := range inGame {
			if final[id] {
				right++
			} else {
				wrong = append(wrong, augName(id))
			}
		}
		logf("decisions: 对局 %d 战绩里的海克斯: 自己 %v(全场 %d 人); 局内认出 %d 张, 对 %d 张, 错 %v, 没认出 %d 张",
			gameID, r.Augs, len(r.All), len(inGame), right, wrong, len(r.Augs)-right)
		return
	}
	logf("decisions: 对局 %d 一分钟内没读到战绩里的海克斯", gameID)
}

// logGameSummary 每局结束一行诊断汇总: 三选一/第几屏/计分板/血包各自工作没有(别人电脑上出问题时先看这一行)
func logGameSummary() {
	screens, reliable, seen := screenCards()
	reads, picks := tabSummary()
	relic.Lock()
	nSpots, cached := len(relic.spots), 0
	for _, s := range relic.spots {
		if s.cached {
			cached++
		}
	}
	relic.Unlock()
	logf("局末汇总: 三选一 %d 屏(见过 %d 张卡, 第几屏%s) | 计分板读到 %d 次, 认出已选 %d 张 | 血包位置 %d 个(上局存的 %d 个), 计分板校准 %d 次",
		len(screens), len(seen), map[bool]string{true: "数得准", false: "数不准"}[reliable], reads, picks, nSpots, cached, tabRelicCalib.Load())
	tabRelicCalib.Store(0)
}
