package main

import (
	"testing"
	"time"
)

// 三选一开着时局势/金币/装备在变(对手买装备、自己涨钱), 同一组卡的推荐和文字不能跟着变(用户反馈「信息乱跳」)
func TestAugOverlayFrozen(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	c := champByID(240)
	if db == nil || c == nil {
		t.Skip("没有推荐库")
	}
	var cs []augChoice
	for _, id := range []string{"2141", "1048", "2115"} {
		a := db.Augments[id]
		if a == nil {
			t.Skip("库里没有这几张卡")
		}
		ch := augChoice{Slot: len(cs), ID: id, Name: a.Name, Rarity: a.Rarity, By: "ocr", Reroll: 1,
			CardL: 400 + 600*len(cs), CardT: 260, CardR: 760 + 600*len(cs), CardB: 950, TextB: 700}
		if e, ok := c.AEst[id]; ok {
			ch.Est, ch.SD = e[0], e[1]
		}
		cs = append(cs, ch)
	}
	*flagDev = true
	defer func() { *flagDev = false }()
	set := func(gold float64, enemy []int, items []int) {
		reco.Lock()
		reco.gameID, reco.myChamp, reco.gameMode, reco.augPicked = 9191, 240, "KIWI", nil
		reco.myGold, reco.enemy, reco.myItems, reco.myItemsOK = gold, enemy, items, true
		reco.liveOK, reco.liveAt, reco.gameTime, reco.myLevel = true, time.Now(), 20, 3
		reco.Unlock()
		augState.Lock()
		augState.Active, augState.Source, augState.Choices, augState.At = true, "test", append([]augChoice(nil), cs...), time.Now()
		augState.orgX, augState.orgY, augState.orgW, augState.orgH, augState.hwnd, augState.champ = 0, 0, 2560, 1440, 0, 240
		augState.Unlock()
	}
	set(1400, []int{1, 2, 3, 4, 5}, nil)
	_, _, _, _, sig1 := augOverlayCards()
	if sig1 == "" {
		t.Fatal("没有标注")
	}
	set(2600, []int{6, 7, 8, 9, 10}, nil) // 钱、对手是谁都变了(对手买装备同理)
	_, _, _, _, sig2 := augOverlayCards()
	if sig1 != sig2 {
		t.Errorf("同一组卡的标注跟着局势变了:\n%s\n%s", sig1, sig2)
	}
	cs[0].Reroll = -1 // 刷新按钮用掉了: 刷新建议可以变
	set(2600, []int{6, 7, 8, 9, 10}, nil)
	_, _, _, _, sig3 := augOverlayCards()
	t.Logf("刷新状态变了之后标注有变化: %v", sig3 != sig2)
	reco.Lock()
	reco.enemy, reco.ally, reco.myItems = nil, nil, nil
	reco.Unlock()
}
