package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHotkeyDispatchAndToast(t *testing.T) {
	fired := 0
	handlers := map[int]func(){
		1: func() { fired += 1 },
		2: func() { fired += 10 },
	}
	if !dispatchHotkey(handlers, 1) || !dispatchHotkey(handlers, 2) || dispatchHotkey(handlers, 99) {
		t.Fatalf("dispatchHotkey 返回值异常")
	}
	if fired != 11 {
		t.Fatalf("dispatchHotkey 应触发 1+10=11, 得到 %d", fired)
	}

	// F9 覆层显隐原子翻转
	overlayUserHidden.Store(false)
	if !toggleOverlayHidden() || !isOverlayUserHidden() {
		t.Fatalf("第一次按 F9 应隐藏覆层")
	}
	if toggleOverlayHidden() || isOverlayUserHidden() {
		t.Fatalf("第二次按 F9 应恢复覆层")
	}

	// 2 秒轻反馈超时失效
	now := time.Now()
	setAugHotkeyToast("F8: 识别成功", 2*time.Second)
	if msg, ok := augHotkeyToastAt(now.Add(500 * time.Millisecond)); !ok || msg != "F8: 识别成功" {
		t.Fatalf("有效期内应返回文案: %q %v", msg, ok)
	}
	if _, ok := augHotkeyToastAt(now.Add(3 * time.Second)); ok {
		t.Fatalf("超过 2 秒应自动失效")
	}
	if got := formatF8Toast(false, "截图是黑屏(游戏可能是独占全屏)"); got != "F8: 黑屏请改无边框" {
		t.Errorf("黑屏提示文案错: %q", got)
	}
}

func TestAutoFlagsAndRequeueARAM(t *testing.T) {
	t.Setenv("HEXKIT_DATADIR", t.TempDir())
	prev := lcuAutoGet()
	defer lcuAutoUpdate(func(f *lcuAutoFlags) { *f = prev })
	// 重置为默认零值: 所有自动化写开关默认关闭
	lcuAutoUpdate(func(f *lcuAutoFlags) { *f = lcuAutoFlags{} })
	def := lcuAutoGet()
	if def.Accept || def.Reroll || def.AutoOpen || def.AutoRequeue || def.AutoRequeueARAM || def.HideWinRate || def.HideThinkPanel {
		t.Fatalf("所有自动化/隐藏开关默认必须关闭: %+v", def)
	}

	// /feat/auto POST 更新新字段 + 越界值钳位
	req := httptest.NewRequest(http.MethodPost, "/feat/auto?hideWinRate=1&overlayAlpha=2&overlayScale=1&hideThinkPanel=1&autoRequeueARAM=1&buildStyle=safe", nil)
	rw := httptest.NewRecorder()
	featAuto(rw, req)
	if rw.Code != 200 {
		t.Fatalf("POST /feat/auto 失败: %d %s", rw.Code, rw.Body.String())
	}
	got := lcuAutoGet()
	if !got.HideWinRate || got.OverlayAlpha != 2 || got.OverlayScale != 1 || !got.HideThinkPanel || !got.AutoRequeueARAM || got.BuildStyle != "safe" {
		t.Fatalf("新配置字段未生效: %+v", got)
	}
	// 坏值钳位
	bad := lcuAutoFlags{OverlayAlpha: 9, OverlayScale: -1, BuildStyle: "invalid"}
	normalizeAutoFlags(&bad)
	if bad.OverlayAlpha != 0 || bad.OverlayScale != 0 || bad.BuildStyle != "" {
		t.Fatalf("越界值未钳位: %+v", bad)
	}

	// 450 续局资格校验(保留单排、非自定义、活跃操作保护)
	now := time.Now()
	at := now.Add(-10 * time.Minute)
	fARAM := lcuAutoFlags{AutoRequeueARAM: true}
	if ok, _ := requeueEligible(true, false, 450, at, now, time.Minute, fARAM); !ok {
		t.Errorf("开启 AutoRequeueARAM 时单排 450 应允许续局")
	}
	if ok, _ := requeueEligible(true, false, 3270, at, now, time.Minute, fARAM); ok {
		t.Errorf("只开 AutoRequeueARAM 时不应续海克斯 3270")
	}
	if ok, _ := requeueEligible(false, false, 450, at, now, time.Minute, fARAM); ok {
		t.Errorf("组排 450 绝不允许续局")
	}
	if ok, _ := requeueEligible(true, true, 450, at, now, time.Minute, fARAM); ok {
		t.Errorf("自定义房间绝不允许续局")
	}
	if ok, _ := requeueEligible(true, false, 450, at, now, 6*time.Minute, fARAM); ok {
		t.Errorf("超过 5 分钟无操作绝不允许续局")
	}
}

func TestMatchCardBadges(t *testing.T) {
	got := matchCardBadges("【潜力组合】· 近期上新")
	if len(got) != 2 || got[0] != "潜力组合" || got[1] != "近期上新" {
		t.Fatalf("徽章匹配错: %v", got)
	}
	if got := matchCardBadges("额外强化效果"); len(got) != 1 || got[0] != "额外强化" {
		t.Fatalf("额外强化未匹配: %v", got)
	}
	if got := matchCardBadges("普通海克斯描述文字"); len(got) != 0 {
		t.Fatalf("普通描述不应误匹配徽章: %v", got)
	}
}

func TestDecisionOfferRerollsAndItems(t *testing.T) {
	t.Setenv("HEXKIT_DATADIR", t.TempDir())
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	// 找一件成装与一件真正的非成装小件(Canon 为空)
	finalID, compID := 0, 0
	for id, it := range db.Items {
		if it.Final && finalID == 0 {
			for _, r := range id {
				finalID = finalID*10 + int(r-'0')
			}
		} else if !it.Final && it.Canon == "" && compID == 0 {
			for _, r := range id {
				compID = compID*10 + int(r-'0')
			}
		}
		if finalID != 0 && compID != 0 {
			break
		}
	}

	session.setForTest(func(st *sessionState) {
		st.gameID, st.myChamp = 88801, 103
		st.myItems = []int{finalID, compID, finalID}
		st.myItemsOK = true
	})
	headlinerInferForGame(88801, "Heartsteel", "测试")

	// 设置刷新期望缓存: 建议刷卡位 2 ("1004")
	rerollCache.Lock()
	rerollCache.gain = []float64{0, 0, 0.015}
	rerollCache.Unlock()

	augShown.Lock()
	augShown.at, augShown.game, augShown.rerolls = time.Time{}, 0, nil
	augShown.Unlock()

	c1 := []augChoice{
		{Slot: 0, ID: "1001", Est: 0.54, Best: true, Reroll: 1, Sticker: "sett", Badges: []string{"潜力组合"}},
		{Slot: 1, ID: "1002", Est: 0.51, Reroll: 1},
		{Slot: 2, ID: "1004", Est: 0.46, Reroll: 1},
	}
	noteAugShown(c1, nil, 1)

	// 模拟刷掉卡位 2: "1004" → "1005"
	c2 := []augChoice{
		{Slot: 0, ID: "1001", Est: 0.54, Best: true, Reroll: 1, Sticker: "sett", Badges: []string{"潜力组合"}},
		{Slot: 1, ID: "1002", Est: 0.51, Reroll: 1},
		{Slot: 2, ID: "1005", Est: 0.53, Reroll: -1},
	}
	noteAugShown(c2, nil, 1)
	decisionOffer("1001", []string{"1011", "1011"})

	raw, err := os.ReadFile(filepath.Join(dataDir(), "decisions.jsonl"))
	if err != nil {
		t.Fatalf("未写入 decisions.jsonl: %v", err)
	}
	var rec decisionRec
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(raw))), &rec); err != nil {
		t.Fatalf("解析记录失败: %v", err)
	}
	if rec.Band != "Heartsteel" {
		t.Errorf("Band=%q, 应为 Heartsteel", rec.Band)
	}
	if len(rec.Stickers) != 3 || rec.Stickers[0] != "sett" {
		t.Errorf("Stickers 错: %v", rec.Stickers)
	}
	if len(rec.Badges) != 3 || len(rec.Badges[0]) != 1 || rec.Badges[0][0] != "潜力组合" {
		t.Errorf("Badges 错: %v", rec.Badges)
	}
	if len(rec.Rerolls) != 1 || rec.Rerolls[0].From != "1004" || rec.Rerolls[0].To != "1005" || !rec.Rerolls[0].Followed {
		t.Errorf("同屏刷新序列未正确记录: %+v", rec.Rerolls)
	}
	if len(rec.Items) != 1 || rec.Items[0] != itoa(finalID) {
		t.Errorf("Items 应只保留去重后的成装 %d, 得到 %v", finalID, rec.Items)
	}
	if len(rec.Prior) != 1 {
		t.Errorf("Prior 应去重: %v", rec.Prior)
	}
}

func TestReconcileTabPicks(t *testing.T) {
	all := [][]string{
		{"103", "100", "1001", "1002"}, // 自己
		{"222", "100", "1004", "1005"}, // 队友
		{"238", "200", "1006", "1007"}, // 对手 1
		{"157", "200", "1011"},         // 对手 2
	}
	other := tabOtherFacts{
		Game: 1,
		Players: []tabPlayerAugs{
			{Team: 0, Row: 1, ChampID: 222, Enemy: false, AugIDs: []string{"1004"}},
			{Team: 1, Row: 0, ChampID: 238, Enemy: true, AugIDs: []string{"1006", "9999"}}, // 1 对 1 错
			{Team: 1, Row: 1, ChampID: 0, Enemy: true, AugIDs: []string{"1011"}},           // 未认出英雄但敌方阵营命中
		},
	}
	st, wrong := reconcileTabPicks([]string{"1001", "1002"}, all, 103, "100", []string{"1001", "1001", "1099"}, other)
	if st.SelfFound != 2 || st.SelfRight != 1 || st.SelfTotal != 2 || len(wrong) != 1 {
		t.Errorf("自己对账异常: %+v wrong=%v", st, wrong)
	}
	if st.OtherFound != 4 || st.OtherRight != 3 || st.OtherTotal != 5 {
		t.Errorf("他人 Tab 对账异常: %+v", st)
	}
	if !isEndGamePhase("PreEndOfGame") || !isEndGamePhase("WaitingForStats") || !isEndGamePhase("EndOfGame") || isEndGamePhase("InProgress") {
		t.Errorf("isEndGamePhase 判断异常")
	}
}

func TestFinalOwnedItemsCanonAndNonKIWIIdempotent(t *testing.T) {
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	// 叠层变身装 3040(炽天使) 必须通过 Canon 归并为 3003(大天使之杖) 且与 3003 去重
	got := finalOwnedItems([]int{3040, 3003, 3042, 3121}, db)
	want := map[string]bool{"3003": true, "3004": true, "3119": true}
	if len(got) != 3 {
		t.Fatalf("变身装归并去重异常: got=%v", got)
	}
	for _, id := range got {
		if !want[id] {
			t.Errorf("期望规范 ID 在 %v 中, 得到 %q", want, id)
		}
	}

	// 非 KIWI 模式(如普通大乱斗 ARAM)在结算判定跳过时必须写入 decisionLastResult, 避免轮询重复唤醒
	decisionMu.Lock()
	decisionLastResult = 0
	decisionMu.Unlock()
	if markDecisionNonKIWIDone(99001, "KIWI") || isDecisionResultDone(99001) {
		t.Fatalf("KIWI 模式不应被跳过或提前标记完成")
	}
	if markDecisionNonKIWIDone(99002, "") || isDecisionResultDone(99002) {
		t.Fatalf("空模式不应被跳过")
	}
	if !markDecisionNonKIWIDone(99003, "ARAM") {
		t.Fatalf("ARAM 模式应返回 true 跳过写入")
	}
	if !isDecisionResultDone(99003) {
		t.Fatalf("ARAM 模式跳过后必须标记 isDecisionResultDone=true 防止重复轮询")
	}
}

func TestDecisionOfferAdjPartsAndCompat(t *testing.T) {
	t.Setenv("HEXKIT_DATADIR", t.TempDir())
	setDB(recoLoadDB())
	session.setForTest(func(st *sessionState) {
		st.gameID, st.myChamp = 88901, 103
		st.myItems, st.myItemsOK = nil, false
	})
	augShown.Lock()
	augShown.at, augShown.game, augShown.rerolls = time.Time{}, 0, nil
	augShown.Unlock()

	cards := []augChoice{
		{Slot: 0, ID: "1001", Est: 0.54, Best: true},
		{Slot: 1, ID: "1002", Est: 0.52},
		{Slot: 2, ID: "1003", Est: 0.49},
	}
	tv := &thinkView{
		res: thinkResult{
			Adj: []float64{0.015, 0, -0.02},
			AdjParts: []augAdjDetail{
				{Item: 0.005, Sticker: 0.010},
				{},
				{Needs: -0.02},
			},
			SwitchBy: "situ",
		},
	}
	noteAugShown(cards, tv, 2)
	decisionOffer("1001", nil)

	// 再写入一条全零 AdjParts 的 offer, 验证 omitempty 省略不写噪音
	tvZero := &thinkView{
		res: thinkResult{
			Adj:      []float64{0, 0, 0},
			AdjParts: []augAdjDetail{{}, {}, {}},
		},
	}
	noteAugShown(cards, tvZero, 3)
	decisionOffer("1002", nil)

	raw, err := os.ReadFile(filepath.Join(dataDir(), "decisions.jsonl"))
	if err != nil {
		t.Fatalf("读取 decisions.jsonl 失败: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(lines) != 2 {
		t.Fatalf("应写入 2 条 offer 记录, 得到 %d: %s", len(lines), string(raw))
	}
	var r1, r2 decisionRec
	if err := json.Unmarshal([]byte(lines[0]), &r1); err != nil {
		t.Fatalf("解析第 1 条失败: %v", err)
	}
	if len(r1.AdjParts) != 3 {
		t.Fatalf("AdjParts 长度应为 3, 得到 %+v", r1.AdjParts)
	}
	if r1.AdjParts[0].Item != 0.005 || r1.AdjParts[0].Sticker != 0.010 || r1.AdjParts[1] != (augAdjDetail{}) || r1.AdjParts[2].Needs != -0.02 {
		t.Errorf("AdjParts 分项数值不符: %+v", r1.AdjParts)
	}
	if strings.Contains(lines[1], `"adjParts"`) {
		t.Errorf("全零 AdjParts 应省略 adjParts 字段: %s", lines[1])
	}
	if err := json.Unmarshal([]byte(lines[1]), &r2); err != nil || len(r2.AdjParts) != 0 {
		t.Errorf("第 2 条解析异常: err=%v adjParts=%+v", err, r2.AdjParts)
	}

	// 验证旧版 decisions.jsonl 行(不含 adjParts 字段)完全向后兼容
	legacy := `{"t":"2026-10-15T12:00:00","kind":"offer","game":100,"champ":103,"cards":["1001","1002","1003"],"est":[0.54,0.52,0.50],"cadj":[0.01,0,-0.02],"rec":"1001","picked":"1001"}`
	var oldRec decisionRec
	if err := json.Unmarshal([]byte(legacy), &oldRec); err != nil {
		t.Fatalf("旧版记录反序列化失败: %v", err)
	}
	if oldRec.AdjParts != nil || len(oldRec.CAdj) != 3 || oldRec.Rec != "1001" {
		t.Errorf("旧版记录解析结果异常: %+v", oldRec)
	}
}
