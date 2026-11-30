package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"
)

func TestSessionDeepCopyLiveReasons(t *testing.T) {
	defer session.setForTest(func(st *sessionState) { *st = sessionState{} })

	inTags := []string{"heal", "armor"}
	inReasons := []recoReason{{Text: "对面治疗强", Kind: "live", Tags: inTags}}
	session.ApplyLive(liveSessionUpdate{
		reasons: inReasons,
	})
	inTags[0] = "mutated_input"

	sn := session.Snapshot()
	if len(sn.LiveReasons) != 1 || sn.LiveReasons[0].Tags[0] != "heal" {
		t.Fatalf("ApplyLive 未隔离输入 Tags 切片: %+v", sn.LiveReasons)
	}
	sn.LiveReasons[0].Tags[1] = "mutated_snap"

	_, reasons2 := session.LiveBonusCopy()
	if len(reasons2) != 1 || reasons2[0].Tags[1] != "armor" {
		t.Fatalf("Snapshot 修改穿透到内部状态: %+v", reasons2)
	}
	reasons2[0].Tags[0] = "mutated_copy"

	sn2 := session.Snapshot()
	if sn2.LiveReasons[0].Tags[0] != "heal" {
		t.Fatalf("LiveBonusCopy 修改穿透到内部状态: %+v", sn2.LiveReasons)
	}
}

func TestApplyLivePollReadsFreshChampAfterSleep(t *testing.T) {
	setDB(recoLoadDB())
	if curDB() == nil {
		t.Skip("没有推荐库")
	}
	defer session.setForTest(func(st *sessionState) { *st = sessionState{} })

	// 模拟轮询休眠前是 222（金克丝），休眠期间 LCU 切成了 103（阿狸），名字故意不可匹配以触发英雄兜底识别。
	session.setForTest(func(st *sessionState) {
		st.myChamp = 222
		st.gameMode = "KIWI"
	})
	preHold, preLCU, preLive := session.LivePollPrecheck()
	if preHold || preLCU || preLive {
		t.Fatalf("意外前置状态: %v %v %v", preHold, preLCU, preLive)
	}

	// 模拟休眠期间 LCU 将当前英雄切换为 103
	session.setForTest(func(st *sessionState) {
		st.myChamp = 103
	})

	g := &liveGameData{}
	g.GameData.GameMode = "KIWI"
	g.ActivePlayer.RiotID = "UnknownPlayer#0001"
	g.AllPlayers = []livePlayer{
		{RawChampionName: "game_character_displayname_Jinx", Team: "ORDER", RiotID: "Teammate#1"},
		{RawChampionName: "game_character_displayname_Ahri", Team: "CHAOS", RiotID: "RealMe#2"},
	}
	applyLivePollSample(g, nil, nil)

	sn := session.Snapshot()
	if sn.MyChamp != 103 || len(sn.Enemy) != 1 || sn.Enemy[0] != 222 {
		t.Fatalf("应读取实时切换后的英雄 103 并识别对方为 222, 实际 MyChamp=%d Enemy=%v", sn.MyChamp, sn.Enemy)
	}
}

func TestParseTrustedKeysToleratesBadEntry(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	ks := parseTrustedKeys("test", []string{"", "not-base64!", pubB64})
	if len(ks) != 1 || string(ks[0]) != string(pub) {
		t.Fatalf("客户端公钥解析遇到坏条目时应保留其余有效公钥: got=%d", len(ks))
	}
}

func TestDevFakeGameAndTestOfferChamp(t *testing.T) {
	defer func() {
		setDevFakeGame(false)
		augClearOffer()
	}()

	setDevFakeGame(true)
	if !gameIsForeground(0) {
		t.Fatal("开启 devFakeGame 后 gameIsForeground 应返回 true")
	}
	setDevFakeGame(false)
	if gameIsForeground(0) {
		t.Fatal("关闭 devFakeGame 后 hwnd=0 不应判为前台")
	}

	cs := []augChoice{{ID: "1205", Name: "全心全意", CardL: 100, CardT: 100, CardR: 300, CardB: 400}}
	augSetManualOffer(cs, 222)
	augSetTestOffer(cs, 1920, 1080, 103)
	ok, _, _, _, _, _, _, champ, got := augOverlaySnapshot(true)
	if !ok || champ != 103 || len(got) != 1 {
		t.Fatalf("augSetTestOffer 应更新当前英雄为 103，实际 ok=%v champ=%d len=%d", ok, champ, len(got))
	}
}
