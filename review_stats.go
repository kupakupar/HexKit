// review_stats.go — 本机复盘与运行健康聚合(纯统计逻辑, 零 net/http、syscall、unsafe)
//
// 读取本机 dataDir() 下的 decisions.jsonl(含轮转备份 decisions.jsonl.1) 与 style_profile.json,
// 合并运行期观测健康快照, 自动对账 offer × picks × result(即使局内未读到鼠标点击, 也可用战绩交集补齐实际选卡),
// 产出结构化 reviewSummary 供第二波原生面板「本机复盘与诊断」页直接渲染。
package main

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type reviewChampStat struct {
	ChampID int     `json:"champId"`
	Name    string  `json:"name"`
	Games   int     `json:"games"`
	Wins    int     `json:"wins"`
	WinRate float64 `json:"winRate"`
}

type reviewAugStat struct {
	AugID   string  `json:"augId"`
	Name    string  `json:"name"`
	Picks   int     `json:"picks"`
	Wins    int     `json:"wins"`
	WinRate float64 `json:"winRate"`
}

type reviewRecByStat struct {
	RecBy         string  `json:"recBy"` // data / combo / trap / situ / needs / think
	Offers        int     `json:"offers"`
	Follows       int     `json:"follows"`
	FollowWins    int     `json:"followWins"`
	FollowGames   int     `json:"followGames"`
	FollowWinRate float64 `json:"followWinRate"`
}

type runtimeHealth struct {
	OCRReady        bool   `json:"ocrReady"`
	OCRNote         string `json:"ocrNote,omitempty"`
	LastScanMs      int64  `json:"lastScanMs"`
	TotalScans      int    `json:"totalScans"`
	OfferHits       int    `json:"offerHits"`
	BlackFrames     int    `json:"blackFrames"`
	TabReads        int    `json:"tabReads"`
	TabSelfPicks    int    `json:"tabSelfPicks"`
	RelicSpots      int    `json:"relicSpots"`
	RelicCached     int    `json:"relicCached"`
	RelicTabCalibs  int64  `json:"relicTabCalibs"`
	RelicOnLeft     bool   `json:"relicOnLeft"`
	DeathRecapHits  int    `json:"deathRecapHits"`
	DeathRecapTotal int    `json:"deathRecapTotal"`
	Headliner       string `json:"headliner,omitempty"`
}

type reviewSummary struct {
	// 对局与个人战绩概览
	TotalGames int     `json:"totalGames"`
	Wins       int     `json:"wins"`
	WinRate    float64 `json:"winRate"`
	StyleGames int     `json:"styleGames"`
	StyleRho   float64 `json:"styleRho"`
	StyleLabel string  `json:"styleLabel"`
	StyleWhy   string  `json:"styleWhy"`

	// 海克斯三选一决策复盘
	TotalOffers     int     `json:"totalOffers"`
	ResolvedOffers  int     `json:"resolvedOffers"`
	FollowedOffers  int     `json:"followedOffers"`
	FollowRate      float64 `json:"followRate"`
	FollowWins      int     `json:"followWins"`
	FollowTotal     int     `json:"followTotal"`
	FollowWinRate   float64 `json:"followWinRate"`
	OverrideWins    int     `json:"overrideWins"`
	OverrideTotal   int     `json:"overrideTotal"`
	OverrideWinRate float64 `json:"overrideWinRate"`
	ComboHits       int     `json:"comboHits"`
	RerollCount     int     `json:"rerollCount"`
	RerollFollowed  int     `json:"rerollFollowed"`

	// 历局计分板识别对账汇总(来自 kind=picks 的 TabStats)
	ReconciledGames int     `json:"reconciledGames"`
	SelfTabFound    int     `json:"selfTabFound"`
	SelfTabRight    int     `json:"selfTabRight"`
	SelfTabTotal    int     `json:"selfTabTotal"`
	SelfTabPrec     float64 `json:"selfTabPrec"`
	OtherTabFound   int     `json:"otherTabFound"`
	OtherTabRight   int     `json:"otherTabRight"`
	OtherTabTotal   int     `json:"otherTabTotal"`
	OtherTabPrec    float64 `json:"otherTabPrec"`

	// 榜单与细分
	TopChamps []reviewChampStat `json:"topChamps,omitempty"`
	TopAugs   []reviewAugStat   `json:"topAugs,omitempty"`
	ByRecKind []reviewRecByStat `json:"byRecKind,omitempty"`

	// 运行期诊断快照与文件容错统计
	Health   runtimeHealth `json:"health"`
	BadLines int           `json:"badLines,omitempty"`
}

// currentRuntimeHealth 采集当前运行期的观测健康快照(不碰私有状态, 均走各模块导出读接口)。
func currentRuntimeHealth() runtimeHealth {
	ah := augHealthSnap()
	tabReads, tabPicks := tabSummary()
	nSpots, cached := relicSpotCounts()
	drSamples, drHits := deathRecapHealth()
	ocrNote := ocrStatus()
	ocrReady := ocrNote == "就绪" || ocrNote == "未启动"
	hlTitle := ""
	if b := headlinerInfo(headlinerNow()); b != nil {
		hlTitle = b.Title
	}
	return runtimeHealth{
		OCRReady:        ocrReady,
		OCRNote:         ocrNote,
		LastScanMs:      ah.LastScanMs,
		TotalScans:      ah.TotalScans,
		OfferHits:       ah.OfferHits,
		BlackFrames:     ah.BlackFrames,
		TabReads:        tabReads,
		TabSelfPicks:    tabPicks,
		RelicSpots:      nSpots,
		RelicCached:     cached,
		RelicTabCalibs:  tabRelicCalib.Load(),
		RelicOnLeft:     relicMinimapOnLeft(),
		DeathRecapHits:  drHits,
		DeathRecapTotal: drSamples,
		Headliner:       hlTitle,
	}
}

// currentReviewSummary 读取当前数据目录的复盘统计并附带实时健康快照(供 UI 直接调用)。
func currentReviewSummary() reviewSummary {
	return buildReviewSummary(dataDir(), currentRuntimeHealth())
}

// buildReviewSummary 从指定数据目录读取 decisions.jsonl(.1) 与 style_profile.json 并完成对账聚合。
func buildReviewSummary(dir string, health runtimeHealth) reviewSummary {
	out := reviewSummary{Health: health}

	// 1) 读取 style_profile.json(历史生存比/自动出装风格依据)
	if b, err := os.ReadFile(filepath.Join(dir, "style_profile.json")); err == nil {
		var sf styleFileData
		if json.Unmarshal(b, &sf) == nil && len(sf.Games) > 0 {
			out.StyleGames = len(sf.Games)
			out.StyleRho, out.StyleWhy = styleFromHistory(sf.Games)
			out.StyleLabel = styleName(out.StyleRho)
		}
	}
	if out.StyleLabel == "" {
		out.StyleLabel = "均衡"
		out.StyleWhy = "战绩样本不足, 暂按均衡"
	}

	// 2) 读取 decisions.jsonl.1(轮转旧档) + decisions.jsonl(当前档), 逐行容错
	var offers []decisionRec
	results := map[int64]decisionRec{}
	picks := map[int64]decisionRec{}
	for _, name := range []string{"decisions.jsonl.1", "decisions.jsonl"} {
		readDecisionFile(filepath.Join(dir, name), &offers, results, picks, &out.BadLines)
	}

	// 3) 汇总对局胜负与英雄胜率
	type cw struct{ games, wins int }
	champStats := map[int]*cw{}
	for _, res := range results {
		if res.Win == nil {
			continue
		}
		out.TotalGames++
		w := 0
		if *res.Win {
			out.Wins++
			w = 1
		}
		if res.Champ > 0 {
			cs := champStats[res.Champ]
			if cs == nil {
				cs = &cw{}
				champStats[res.Champ] = cs
			}
			cs.games++
			cs.wins += w
		}
	}
	if out.TotalGames > 0 {
		out.WinRate = float64(out.Wins) / float64(out.TotalGames)
	}

	// 4) 汇总赛后对账准确率(kind=picks)
	for _, pk := range picks {
		if pk.TabStats == nil {
			continue
		}
		out.ReconciledGames++
		out.SelfTabFound += pk.TabStats.SelfFound
		out.SelfTabRight += pk.TabStats.SelfRight
		out.SelfTabTotal += pk.TabStats.SelfTotal
		out.OtherTabFound += pk.TabStats.OtherFound
		out.OtherTabRight += pk.TabStats.OtherRight
		out.OtherTabTotal += pk.TabStats.OtherTotal
	}
	if out.SelfTabFound > 0 {
		out.SelfTabPrec = float64(out.SelfTabRight) / float64(out.SelfTabFound)
	}
	if out.OtherTabFound > 0 {
		out.OtherTabPrec = float64(out.OtherTabRight) / float64(out.OtherTabFound)
	}

	// 5) 对账每屏 offer × picks × result
	type aw struct{ picks, wins, withRes int }
	augStats := map[string]*aw{}
	byKind := map[string]*reviewRecByStat{}
	getKind := func(k string) *reviewRecByStat {
		if k == "" {
			k = "data"
		}
		st := byKind[k]
		if st == nil {
			st = &reviewRecByStat{RecBy: k}
			byKind[k] = st
		}
		return st
	}

	for _, of := range offers {
		out.TotalOffers++
		rk := getKind(of.RecBy)
		rk.Offers++
		if of.RecBy == "combo" {
			out.ComboHits++
		}
		for _, rr := range of.Rerolls {
			out.RerollCount++
			if rr.Followed {
				out.RerollFollowed++
			}
		}

		// 若局内未记到鼠标点击, 用赛后 picks(cards ∩ final_augs 唯一命中)补齐实际选卡
		picked := of.Picked
		if picked == "" && of.Game > 0 {
			if pk, ok := picks[of.Game]; ok && len(pk.Augs) > 0 {
				picked = inferPickedFromFinal(of.Cards, pk.Augs)
			}
		}
		if picked == "" {
			continue
		}
		out.ResolvedOffers++

		var hasWin, win bool
		if of.Game > 0 {
			if res, ok := results[of.Game]; ok && res.Win != nil {
				hasWin, win = true, *res.Win
			}
		}

		as := augStats[picked]
		if as == nil {
			as = &aw{}
			augStats[picked] = as
		}
		as.picks++
		if hasWin {
			as.withRes++
			if win {
				as.wins++
			}
		}

		if of.Rec == "" {
			continue
		}
		if picked == of.Rec {
			out.FollowedOffers++
			rk.Follows++
			if hasWin {
				out.FollowTotal++
				rk.FollowGames++
				if win {
					out.FollowWins++
					rk.FollowWins++
				}
			}
		} else if hasWin {
			out.OverrideTotal++
			if win {
				out.OverrideWins++
			}
		}
	}

	if out.ResolvedOffers > 0 {
		out.FollowRate = float64(out.FollowedOffers) / float64(out.ResolvedOffers)
	}
	if out.FollowTotal > 0 {
		out.FollowWinRate = float64(out.FollowWins) / float64(out.FollowTotal)
	}
	if out.OverrideTotal > 0 {
		out.OverrideWinRate = float64(out.OverrideWins) / float64(out.OverrideTotal)
	}

	// 6) 排序输出 Top 英雄 / Top 海克斯 / 各推荐分支
	for cid, cs := range champStats {
		name := champDisplay(cid)
		if name == "" {
			name = "#" + itoa(cid)
		}
		out.TopChamps = append(out.TopChamps, reviewChampStat{
			ChampID: cid, Name: name, Games: cs.games, Wins: cs.wins,
			WinRate: float64(cs.wins) / float64(cs.games),
		})
	}
	sort.Slice(out.TopChamps, func(i, j int) bool {
		if out.TopChamps[i].Games != out.TopChamps[j].Games {
			return out.TopChamps[i].Games > out.TopChamps[j].Games
		}
		if out.TopChamps[i].WinRate != out.TopChamps[j].WinRate {
			return out.TopChamps[i].WinRate > out.TopChamps[j].WinRate
		}
		return out.TopChamps[i].ChampID < out.TopChamps[j].ChampID
	})
	if len(out.TopChamps) > 8 {
		out.TopChamps = out.TopChamps[:8]
	}

	for aid, as := range augStats {
		wr := 0.0
		if as.withRes > 0 {
			wr = float64(as.wins) / float64(as.withRes)
		}
		out.TopAugs = append(out.TopAugs, reviewAugStat{
			AugID: aid, Name: augName(aid), Picks: as.picks, Wins: as.wins, WinRate: wr,
		})
	}
	sort.Slice(out.TopAugs, func(i, j int) bool {
		if out.TopAugs[i].Picks != out.TopAugs[j].Picks {
			return out.TopAugs[i].Picks > out.TopAugs[j].Picks
		}
		if out.TopAugs[i].WinRate != out.TopAugs[j].WinRate {
			return out.TopAugs[i].WinRate > out.TopAugs[j].WinRate
		}
		return out.TopAugs[i].AugID < out.TopAugs[j].AugID
	})
	if len(out.TopAugs) > 8 {
		out.TopAugs = out.TopAugs[:8]
	}

	for _, rk := range byKind {
		if rk.FollowGames > 0 {
			rk.FollowWinRate = float64(rk.FollowWins) / float64(rk.FollowGames)
		}
		out.ByRecKind = append(out.ByRecKind, *rk)
	}
	sort.Slice(out.ByRecKind, func(i, j int) bool {
		if out.ByRecKind[i].Offers != out.ByRecKind[j].Offers {
			return out.ByRecKind[i].Offers > out.ByRecKind[j].Offers
		}
		return out.ByRecKind[i].RecBy < out.ByRecKind[j].RecBy
	})
	return out
}

func inferPickedFromFinal(cards, finalAugs []string) string {
	finalSet := map[string]bool{}
	for _, a := range finalAugs {
		finalSet[a] = true
	}
	hit := ""
	for _, c := range cards {
		if finalSet[c] {
			if hit != "" && hit != c {
				return "" // 超过一张命中(异常): 不猜
			}
			hit = c
		}
	}
	return hit
}

func readDecisionFile(path string, offers *[]decisionRec, results, picks map[int64]decisionRec, badLines *int) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 2*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var r decisionRec
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			*badLines++
			continue
		}
		switch r.Kind {
		case "offer":
			*offers = append(*offers, r)
		case "result":
			if r.Game != 0 {
				results[r.Game] = r
			}
		case "picks":
			if r.Game != 0 {
				picks[r.Game] = r
			}
		}
	}
}
