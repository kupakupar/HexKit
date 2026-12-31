package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"testing"
)

func writeJSONL(t *testing.T, path string, lines []string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, l := range lines {
		_, _ = f.WriteString(l + "\n")
	}
}

func TestBuildReviewSummary(t *testing.T) {
	setDB(recoLoadDB())
	dir := t.TempDir()

	// 写 style_profile.json(6 场, 个人阵亡高于同职业 → 偏稳健)
	sf := styleFileData{Puuid: "test-puuid"}
	for i := 0; i < 6; i++ {
		sf.Games = append(sf.Games, styleGame{
			ID: int64(100 + i), At: int64(1000 + i), Champ: 103, Class: "mage", Deaths: 12, Minutes: 15,
			Others: []styleOther{{Class: "mage", Deaths: 8}, {Class: "tank", Deaths: 10}},
		})
	}
	sb, _ := json.Marshal(sf)
	if err := os.WriteFile(filepath.Join(dir, "style_profile.json"), sb, 0o644); err != nil {
		t.Fatal(err)
	}

	// 轮转旧档 decisions.jsonl.1: 1 局旧格式记录(赢, 听从 combo 推荐) + 1 行损坏 JSON
	writeJSONL(t, filepath.Join(dir, "decisions.jsonl.1"), []string{
		`{"t":"2026-12-01T10:00:00","kind":"offer","game":1001,"champ":103,"round":1,"cards":["1001","1002","1004"],"rec":"1001","recBy":"combo","picked":"1001"}`,
		`{corrupted json line`,
		`{"t":"2026-12-01T10:20:00","kind":"result","game":1001,"champ":103,"win":true}`,
	})

	// 当前档 decisions.jsonl:
	// - 第 1002 局(输): offer1 未记录鼠标点击(picked=""), 靠 picks 交集还原出 "1005"(改选, 非推荐 "1004"), 且含 1 次采纳刷新
	// - 第 1003 局(赢): offer2 听从 data 推荐 "1001", 含 TabStats 对账统计
	writeJSONL(t, filepath.Join(dir, "decisions.jsonl"), []string{
		`{"t":"2026-12-02T10:00:00","kind":"offer","game":1002,"champ":222,"round":1,"cards":["1004","1005","1006"],"rec":"1004","recBy":"data","picked":"","rerolls":[{"slot":2,"from":"1007","to":"1006","followed":true}]}`,
		`{"t":"2026-12-02T10:20:00","kind":"result","game":1002,"champ":222,"win":false}`,
		`{"t":"2026-12-02T10:21:00","kind":"picks","game":1002,"champ":222,"augs":["1005","1011"],"tabStats":{"selfFound":2,"selfRight":2,"selfTotal":2,"otherFound":5,"otherRight":4,"otherTotal":18}}`,
		`{"t":"2026-12-03T10:00:00","kind":"offer","game":1003,"champ":103,"round":1,"cards":["1001","1002","1006"],"rec":"1001","recBy":"data","picked":"1001","band":"Heartsteel"}`,
		`{"t":"2026-12-03T10:20:00","kind":"result","game":1003,"champ":103,"win":true}`,
		`{"t":"2026-12-03T10:21:00","kind":"picks","game":1003,"champ":103,"augs":["1001"],"tabStats":{"selfFound":1,"selfRight":1,"selfTotal":1,"otherFound":5,"otherRight":5,"otherTotal":16}}`,
	})

	health := runtimeHealth{OCRReady: true, OCRNote: "就绪", LastScanMs: 42, RelicOnLeft: true, Headliner: "心之钢"}
	s := buildReviewSummary(dir, health)

	if s.BadLines != 1 {
		t.Errorf("BadLines=%d, 应为 1", s.BadLines)
	}
	if s.TotalGames != 3 || s.Wins != 2 {
		t.Fatalf("对局统计错: games=%d wins=%d", s.TotalGames, s.Wins)
	}
	if s.StyleGames != 6 || s.StyleLabel != "稳健" {
		t.Errorf("风格聚合错: games=%d rho=%.2f label=%q", s.StyleGames, s.StyleRho, s.StyleLabel)
	}
	if s.TotalOffers != 3 || s.ResolvedOffers != 3 || s.FollowedOffers != 2 {
		t.Fatalf("决策对账错: total=%d resolved=%d followed=%d", s.TotalOffers, s.ResolvedOffers, s.FollowedOffers)
	}
	if s.FollowWins != 2 || s.FollowTotal != 2 || s.OverrideWins != 0 || s.OverrideTotal != 1 {
		t.Errorf("听从/改选胜率统计错: follow=%d/%d override=%d/%d", s.FollowWins, s.FollowTotal, s.OverrideWins, s.OverrideTotal)
	}
	if s.ComboHits != 1 || s.RerollCount != 1 || s.RerollFollowed != 1 {
		t.Errorf("组合/刷新统计错: combo=%d reroll=%d/%d", s.ComboHits, s.RerollFollowed, s.RerollCount)
	}
	if s.ReconciledGames != 2 || s.SelfTabRight != 3 || s.SelfTabFound != 3 || math.Abs(s.OtherTabPrec-0.9) > 1e-6 {
		t.Errorf("Tab 对账汇总错: games=%d self=%d/%d other=%d/%d(%.2f)", s.ReconciledGames, s.SelfTabRight, s.SelfTabFound, s.OtherTabRight, s.OtherTabFound, s.OtherTabPrec)
	}
	if len(s.TopChamps) == 0 || s.TopChamps[0].ChampID != 103 || s.TopChamps[0].Games != 2 {
		t.Errorf("TopChamps 排序错: %+v", s.TopChamps)
	}
	if len(s.TopAugs) == 0 || s.TopAugs[0].AugID != "1001" || s.TopAugs[0].Picks != 2 {
		t.Errorf("TopAugs 排序错: %+v", s.TopAugs)
	}
	if !s.Health.RelicOnLeft || s.Health.LastScanMs != 42 {
		t.Errorf("Health 透传错: %+v", s.Health)
	}
}

func TestInferPickedFromFinalAmbiguous(t *testing.T) {
	if got := inferPickedFromFinal([]string{"A", "B", "C"}, []string{"B", "X"}); got != "B" {
		t.Errorf("唯一交集应返回 B, 得到 %q", got)
	}
	if got := inferPickedFromFinal([]string{"A", "B", "C"}, []string{"A", "B"}); got != "" {
		t.Errorf("多张交集不应硬猜, 得到 %q", got)
	}
}
