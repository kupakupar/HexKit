package main

import (
	"image"
	"image/color"
	"math"
	"slices"
	"strings"
	"testing"
	"time"
)

func setAutoFlagsForTest(t *testing.T, fn func(*lcuAutoFlags)) {
	t.Helper()
	lcuAuto.Lock()
	prev := lcuAuto.lcuAutoFlags
	fn(&lcuAuto.lcuAutoFlags)
	normalizeAutoFlags(&lcuAuto.lcuAutoFlags)
	lcuAuto.Unlock()
	t.Cleanup(func() {
		lcuAuto.Lock()
		lcuAuto.lcuAutoFlags = prev
		lcuAuto.Unlock()
	})
}

func resetOverlayTestGlobals(t *testing.T) {
	t.Helper()
	prevDev := *flagDev
	prevHidden := overlayUserHidden.Load()
	augToast.Lock()
	prevToastMsg, prevToastUntil := augToast.msg, augToast.until
	augToast.Unlock()
	headliner.Lock()
	prevHLGame, prevHLBand := headliner.game, headliner.band
	headliner.Unlock()
	t.Cleanup(func() {
		*flagDev = prevDev
		overlayUserHidden.Store(prevHidden)
		augToast.Lock()
		augToast.msg, augToast.until = prevToastMsg, prevToastUntil
		augToast.Unlock()
		augClearOffer()
		augFrozen.Lock()
		augFrozen.key, augFrozen.c = "", nil
		augFrozen.Unlock()
		headliner.Lock()
		headliner.game, headliner.band = prevHLGame, prevHLBand
		headliner.Unlock()
		itemsLookMemo.Lock()
		itemsLookMemo.key, itemsLookMemo.idx = "", 0
		itemsLookMemo.Unlock()
		session.setForTest(func(s *sessionState) {
			s.gameID, s.myChamp, s.gameMode, s.augPicked = 0, 0, "", nil
			s.ally, s.enemy, s.myItems, s.myItemsOK = nil, nil, nil, false
			s.liveOK, s.myDead = false, false
		})
	})
}

func sampleAugOfferForTest(t *testing.T, champID int, ids []string) []augChoice {
	t.Helper()
	setDB(recoLoadDB())
	db := curDB()
	if db == nil || champByID(champID) == nil {
		t.Skip("推荐库不可用")
	}
	var cs []augChoice
	for i, id := range ids {
		if db.Augments[id] == nil {
			t.Skipf("推荐库缺少海克斯 %s", id)
		}
		c := augChoiceOf(id, champID)
		c.Slot = i
		c.By = "ocr"
		c.Reroll = 1
		c.CardL, c.CardT = 360+420*i, 240
		c.CardR, c.CardB = 680+420*i, 780
		c.TextB = 580
		cs = append(cs, c)
	}
	return cs
}

func assertNoWinRateLeak(t *testing.T, where, txt string) {
	t.Helper()
	if strings.Contains(txt, "%") {
		t.Errorf("HideWinRate=true 时 %s 不得残留 %% 文案: %q", where, txt)
	}
	if strings.Contains(txt, "胜率") {
		t.Errorf("HideWinRate=true 时 %s 不得残留「胜率」字样: %q", where, txt)
	}
}

// 合规「仅显示档位(隐藏胜率)」: 底层估值 V 与推荐排序完全不变; 卡片标签、理由横幅与右侧「三张对比」面板零 % / 零「胜率」残留;
// 切换 HideWinRate/HideThinkPanel/OverlayAlpha/OverlayScale 时缓存键和渲染签名立即失效。
func TestHideWinRateZeroPercentAndSameOrder(t *testing.T) {
	resetOverlayTestGlobals(t)
	cs := sampleAugOfferForTest(t, 147, []string{"1318", "1415", "2144"})
	// 叠加心之钢永恩贴纸(+40% 攻速) + 凯隐贴纸(+5% 全能吸血) + 已选海克斯 + 敌方 AP 阵容, 全面覆盖所有文案分支
	cs[0].Sticker = "yone"
	cs[1].Sticker = "kayn"
	cs[2].Badges = []string{"潜力组合"}

	session.setForTest(func(s *sessionState) {
		s.gameID, s.myChamp, s.gameMode = 8801, 147, "KIWI"
		s.augPicked = []string{"1030"}
		s.ally = []int{81, 22, 53, 25}
		s.enemy = []int{99, 63, 101, 161, 115} // 高法伤敌方阵容, 触发「法伤占 XX%」文案
		s.liveOK, s.liveAt = true, time.Now()
	})
	headliner.Lock()
	headliner.game, headliner.band = 8801, "Heartsteel"
	headliner.Unlock()

	fShow := lcuAutoFlags{}
	fHide := lcuAutoFlags{HideWinRate: true}
	ctShow := buildAugContentWithFlags(cs, 1, 147, fShow)
	ctHide := buildAugContentWithFlags(cs, 1, 147, fHide)

	// 1. 底层排序与统一估值 V 完全一致
	for i := range cs {
		if ctShow.cs[i].Best != ctHide.cs[i].Best {
			t.Fatalf("HideWinRate 改变了卡 %d 推荐结果: show=%v hide=%v", i, ctShow.cs[i].Best, ctHide.cs[i].Best)
		}
	}
	if ctShow.tv == nil || ctHide.tv == nil {
		t.Fatalf("期望生成推理视图 tv, 实际 show=%v hide=%v", ctShow.tv != nil, ctHide.tv != nil)
	}
	if ctShow.tv.res.Best != ctHide.tv.res.Best || len(ctShow.tv.res.V) != len(ctHide.tv.res.V) {
		t.Fatalf("HideWinRate 改变了推理 Best/V: show=(%d,%v) hide=(%d,%v)",
			ctShow.tv.res.Best, ctShow.tv.res.V, ctHide.tv.res.Best, ctHide.tv.res.V)
	}
	for i := range ctShow.tv.res.V {
		if math.Abs(ctShow.tv.res.V[i]-ctHide.tv.res.V[i]) > 1e-9 {
			t.Errorf("V[%d] 不一致: show=%.6f hide=%.6f", i, ctShow.tv.res.V[i], ctHide.tv.res.V[i])
		}
	}

	// 2. 卡片顶部胶囊、推荐横幅、右侧对比面板零 % 与零「胜率」残留, 且推荐卡改用「值得考虑」+ 档位
	sawBest := false
	for i, cd := range ctHide.cards {
		assertNoWinRateLeak(t, "card.label", cd.label)
		if cd.best {
			sawBest = true
			if !strings.Contains(cd.label, "值得考虑") {
				t.Errorf("HideWinRate=true 推荐卡胶囊应使用「值得考虑」措辞, 实际: %q", cd.label)
			}
			if !strings.Contains(cd.label, "档") {
				t.Errorf("HideWinRate=true 推荐卡胶囊应显示 S/A/B/C/D 档位, 实际: %q", cd.label)
			}
		} else if !strings.Contains(cd.label, "档") && cd.label != "无数据" && cd.label != "无法确定" {
			t.Errorf("HideWinRate=true 卡 %d 胶囊应显示档位, 实际: %q", i, cd.label)
		}
		for _, ln := range cd.reason {
			assertNoWinRateLeak(t, "card.reason", ln.text)
		}
	}
	if !sawBest {
		t.Fatal("未找到推荐卡")
	}
	for _, txt := range thinkPanelTexts(ctHide.tv) {
		assertNoWinRateLeak(t, "thinkPanel", txt)
	}

	// 额外覆盖 sanitizeHideWRText 的冲突/三件套/高低点差/贴纸分支
	for _, raw := range []string{
		"看机制「某卡」吃不到收益(远程), 但本英雄拿它的胜率高 3.2 个点, 以数据为准",
		"机制上「某卡」更顺, 但本英雄拿这张的胜率更高",
		"(仅供参考) 和已选(推测)是历史高胜率三件套 62%",
		"克制: 对面法伤占 78%",
		"克制: 对面物伤占 72%",
		"带心之钢贴纸「永恩」: +40% 攻速和 +20 技能急速",
		"带心之钢贴纸「凯隐」: +5% 全能吸血",
	} {
		got := sanitizeHideWRText(raw)
		assertNoWinRateLeak(t, "sanitizeHideWRText("+raw+")", got)
		if got == "" {
			t.Errorf("sanitizeHideWRText(%q) 不应返回空串", raw)
		}
	}

	// 3. 偏好开关变更必须立即使 augContentKey 与 augOverlayCards 签名失效
	kBase := augContentKeyWithFlags(cs, 1, 147, lcuAutoFlags{})
	for name, fl := range map[string]lcuAutoFlags{
		"HideWinRate":    {HideWinRate: true},
		"HideThinkPanel": {HideThinkPanel: true},
		"OverlayAlpha":   {OverlayAlpha: 2},
		"OverlayScale":   {OverlayScale: 2},
	} {
		if k := augContentKeyWithFlags(cs, 1, 147, fl); k == kBase {
			t.Errorf("切换 %s 后 augContentKey 未刷新: %s", name, k)
		}
	}

	// 4. 实时通过 augOverlayCards() 验证切换即刻生效且渲染不 panic
	*flagDev = true
	augSetTestOffer(cs, 1920, 1080, 147)
	setAutoFlagsForTest(t, func(f *lcuAutoFlags) {
		f.HideWinRate = false
		f.HideThinkPanel = false
		f.OverlayAlpha = 0
		f.OverlayScale = 0
	})
	cards1, tv1, gw1, gh1, sig1 := augOverlayCards()
	if len(cards1) != 3 || tv1 == nil || sig1 == "" {
		t.Fatalf("默认态 augOverlayCards 异常: len=%d tv=%v sig=%q", len(cards1), tv1 != nil, sig1)
	}
	setAutoFlagsForTest(t, func(f *lcuAutoFlags) {
		f.HideWinRate = true
		f.OverlayAlpha = 1
		f.OverlayScale = 2
	})
	cards2, tv2, gw2, gh2, sig2 := augOverlayCards()
	if sig2 == sig1 {
		t.Fatalf("切换 HideWinRate 后 augOverlayCards 签名未刷新: %q", sig2)
	}
	for _, cd := range cards2 {
		assertNoWinRateLeak(t, "live card.label", cd.label)
		for _, ln := range cd.reason {
			assertNoWinRateLeak(t, "live card.reason", ln.text)
		}
	}
	for _, txt := range thinkPanelTexts(tv2) {
		assertNoWinRateLeak(t, "live thinkPanel", txt)
	}
	if cv, _, _ := renderAugLabels(cards1, tv1, gw1, gh1); cv == nil {
		t.Fatal("默认态 renderAugLabels 返回 nil")
	}
	if cv, _, _ := renderAugLabels(cards2, tv2, gw2, gh2); cv == nil {
		t.Fatal("HideWinRate+Scale110+AlphaLight 渲染返回 nil")
	}
}

// HideThinkPanel=true 时跳过右侧「三张对比」面板绘制, 保留三张卡面标注并立即可逆切换。
func TestHideThinkPanelToggle(t *testing.T) {
	resetOverlayTestGlobals(t)
	cs := sampleAugOfferForTest(t, 147, []string{"1318", "1415", "2144"})
	session.setForTest(func(s *sessionState) {
		s.gameID, s.myChamp, s.gameMode = 8802, 147, "KIWI"
	})
	*flagDev = true
	augSetTestOffer(cs, 1920, 1080, 147)

	setAutoFlagsForTest(t, func(f *lcuAutoFlags) { f.HideThinkPanel = false })
	cardsShow, tvShow, gw, gh, sigShow := augOverlayCards()
	if len(cardsShow) != 3 || tvShow == nil || tvShow.w <= 0 {
		t.Fatalf("HideThinkPanel=false 应展示右侧对比面板: len=%d tv=%v", len(cardsShow), tvShow)
	}
	cvShow, _, _ := renderAugLabels(cardsShow, tvShow, gw, gh)
	if cvShow == nil {
		t.Fatal("带对比面板渲染失败")
	}

	setAutoFlagsForTest(t, func(f *lcuAutoFlags) { f.HideThinkPanel = true })
	cardsHide, tvHide, gw2, gh2, sigHide := augOverlayCards()
	if len(cardsHide) != 3 {
		t.Fatalf("HideThinkPanel=true 仍应保留 3 张卡面标注, 实际 %d", len(cardsHide))
	}
	if tvHide != nil {
		t.Errorf("HideThinkPanel=true 时 tv 应为 nil, 实际 %+v", tvHide)
	}
	if sigHide == sigShow {
		t.Error("切换 HideThinkPanel 后签名未变化")
	}
	cvHide, _, _ := renderAugLabels(cardsHide, tvHide, gw2, gh2)
	if cvHide == nil {
		t.Fatal("隐藏对比面板后卡面渲染失败")
	}
	if !(cvHide.w < cvShow.w) {
		t.Errorf("隐藏对比面板后画布宽应缩小: hide=%d show=%d", cvHide.w, cvShow.w)
	}
}

// F9 一键显隐覆层 + F8/F9 2 秒无焦点轻反馈渲染与自动过期。
func TestF9OverlayHiddenAndHotkeyToast(t *testing.T) {
	resetOverlayTestGlobals(t)
	if !itemsOverlayShouldShow(true, false, false) {
		t.Fatal("局内未关闭且未 F9 隐藏时应显示左侧出装")
	}
	if itemsOverlayShouldShow(true, false, true) {
		t.Fatal("F9 隐藏后 itemsOverlayShouldShow 应返回 false")
	}
	if itemsOverlayShouldShow(true, true, false) {
		t.Fatal("NoItems=true 时 itemsOverlayShouldShow 应返回 false")
	}
	if itemsOverlayShouldShow(false, false, false) {
		t.Fatal("非局内时 itemsOverlayShouldShow 应返回 false")
	}

	overlayUserHidden.Store(false)
	if !toggleOverlayHidden() || !isOverlayUserHidden() {
		t.Fatal("首次按 F9 应切换为隐藏状态")
	}
	if toggleOverlayHidden() || isOverlayUserHidden() {
		t.Fatal("再次按 F9 应恢复显示状态")
	}

	if renderHotkeyToast("", 1080, 0) != nil {
		t.Error("空提示应返回 nil")
	}
	for _, msg := range []string{
		"F8: 正在识别...",
		"F8: 识别成功",
		"F8: 未检测到三选一",
		"F8: 黑屏请改无边框",
		"F9: 已隐藏左侧出装(再按恢复)",
		"F9: 已恢复左侧出装",
	} {
		cv := renderHotkeyToast(msg, 1080, 0)
		if cv == nil || cv.w <= 0 || cv.h <= 0 {
			t.Errorf("renderHotkeyToast(%q) 应返回有效画布", msg)
		}
	}

	// 验证有卡片时热键轻反馈叠在卡片上方(且支持负坐标副屏)
	cs := sampleAugOfferForTest(t, 147, []string{"1318", "1415", "2144"})
	ct := buildAugContentWithFlags(cs, 1, 147, lcuAutoFlags{})
	cards := make([]augCard, len(cs))
	for i, c := range cs {
		cards[i] = ct.cards[i]
		cards[i].l, cards[i].t, cards[i].r, cards[i].b = c.CardL, c.CardT-500, c.CardR, c.CardB-500
	}
	cvPlain, _, oyPlain := renderAugLabelsWithToast(cards, nil, 1920, 1080, "")
	cvToast, _, oyToast := renderAugLabelsWithToast(cards, nil, 1920, 1080, "F8: 正在识别...")
	if cvPlain == nil || cvToast == nil {
		t.Fatal("renderAugLabelsWithToast 返回 nil")
	}
	if !(cvToast.h > cvPlain.h && oyToast < oyPlain) {
		t.Errorf("带轻反馈时画布应向上扩展: plain=(h=%d,oy=%d) toast=(h=%d,oy=%d)", cvPlain.h, oyPlain, cvToast.h, oyToast)
	}

	// 验证 devPreview 在 F9 隐藏左侧出装 + 无三选一卡片时仍会绘制独立轻反馈, 且过期后自动消失
	setDB(recoLoadDB())
	session.setForTest(func(s *sessionState) {
		s.gameID, s.myChamp, s.gameMode, s.liveOK, s.liveAt = 8803, 147, "KIWI", true, time.Now()
	})
	augClearOffer()
	bg := image.NewRGBA(image.Rect(0, 0, 1280, 720))
	for y := 0; y < 720; y++ {
		for x := 0; x < 1280; x++ {
			bg.SetRGBA(x, y, color.RGBA{20, 30, 40, 255})
		}
	}
	overlayUserHidden.Store(true)
	setAugHotkeyToast("F9: 已隐藏左侧出装(再按恢复)", 2*time.Second)
	outToast := devPreview(bg)

	// 顶部居中区域应出现轻反馈绘制像素, 左侧出装区保持底色
	topChanged := 0
	for y := 30; y < 90; y++ {
		for x := 480; x < 800; x++ {
			if outToast.RGBAAt(x, y) != (color.RGBA{20, 30, 40, 255}) {
				topChanged++
			}
		}
	}
	if topChanged == 0 {
		t.Error("F9 隐藏状态下顶部居中应渲染轻反馈提示条")
	}
	leftChanged := 0
	for y := 150; y < 400; y++ {
		for x := 10; x < 180; x++ {
			if outToast.RGBAAt(x, y) != (color.RGBA{20, 30, 40, 255}) {
				leftChanged++
			}
		}
	}
	if leftChanged != 0 {
		t.Errorf("F9 隐藏状态下左侧出装区不应有绘制像素, 实际变更 %d 个像素", leftChanged)
	}

	// 模拟 2 秒过期后提示自动消失
	augToast.Lock()
	augToast.until = time.Now().Add(-time.Second)
	augToast.Unlock()
	if _, ok := augHotkeyToast(); ok {
		t.Error("过期后的热键轻反馈应返回 ok=false")
	}
	outExpired := devPreview(bg)
	topAfter := 0
	for y := 30; y < 90; y++ {
		for x := 480; x < 800; x++ {
			if outExpired.RGBAAt(x, y) != (color.RGBA{20, 30, 40, 255}) {
				topAfter++
			}
		}
	}
	if topAfter != 0 {
		t.Errorf("热键轻反馈过期后顶部区域应恢复干净, 实际残留 %d 像素", topAfter)
	}
}

// 卡底官方徽章(潜力组合/额外强化/近期上新): 严格只读信号, 不影响推荐排序, 在卡面胶囊与右侧对比面板清晰展示。
func TestCardBadgesReadOnlyRender(t *testing.T) {
	resetOverlayTestGlobals(t)
	csPlain := sampleAugOfferForTest(t, 147, []string{"1318", "1415", "2144"})
	csBadged := slices.Clone(csPlain)
	csBadged[0].Badges = []string{"潜力组合", "额外强化"}
	csBadged[2].Badges = []string{"近期上新"}

	session.setForTest(func(s *sessionState) {
		s.gameID, s.myChamp, s.gameMode = 8804, 147, "KIWI"
	})
	ctPlain := buildAugContentWithFlags(csPlain, 1, 147, lcuAutoFlags{})
	ctBadged := buildAugContentWithFlags(csBadged, 1, 147, lcuAutoFlags{})

	// 不改变推荐排序与估值
	for i := range csPlain {
		if ctPlain.cs[i].Best != ctBadged.cs[i].Best {
			t.Fatalf("卡底徽章不应改变卡 %d 推荐结果", i)
		}
	}
	if ctPlain.tv != nil && ctBadged.tv != nil {
		for i := range ctPlain.tv.res.V {
			if math.Abs(ctPlain.tv.res.V[i]-ctBadged.tv.res.V[i]) > 1e-9 {
				t.Errorf("卡底徽章不应改变 V[%d]: plain=%.6f badged=%.6f", i, ctPlain.tv.res.V[i], ctBadged.tv.res.V[i])
			}
		}
	}
	if !slices.Equal(ctBadged.cards[0].badges, []string{"潜力组合", "额外强化"}) {
		t.Errorf("卡 0 badges 未透传: %v", ctBadged.cards[0].badges)
	}
	if k1, k2 := augContentKeyWithFlags(csPlain, 1, 147, lcuAutoFlags{}), augContentKeyWithFlags(csBadged, 1, 147, lcuAutoFlags{}); k1 == k2 {
		t.Error("Badges 变化应触发 augContentKey 刷新")
	}

	// 右侧对比面板文案应包含「信号: 潜力组合 · 额外强化」
	panelTxts := thinkPanelTexts(ctBadged.tv)
	foundBadgeLine := false
	for _, s := range panelTxts {
		if strings.Contains(s, "潜力组合") && strings.Contains(s, "额外强化") {
			foundBadgeLine = true
			break
		}
	}
	if !foundBadgeLine {
		t.Errorf("右侧对比面板未展示卡底徽章信号: %v", panelTxts)
	}

	// 卡面渲染应为顶上徽章胶囊留足高度且绘制有效像素
	mkCards := func(ct *augContent, cs []augChoice) []augCard {
		out := make([]augCard, len(cs))
		for i, c := range cs {
			out[i] = ct.cards[i]
			out[i].l, out[i].t, out[i].r, out[i].b = c.CardL, c.CardT, c.CardR, c.CardB
		}
		return out
	}
	cvPlain, _, oyPlain := renderAugLabels(mkCards(ctPlain, csPlain), ctPlain.placeThink(csPlain, 0, 0, 1920, 1080), 1920, 1080)
	cvBadged, _, oyBadged := renderAugLabels(mkCards(ctBadged, csBadged), ctBadged.placeThink(csBadged, 0, 0, 1920, 1080), 1920, 1080)
	if cvPlain == nil || cvBadged == nil {
		t.Fatal("renderAugLabels 返回 nil")
	}
	if !(oyBadged < oyPlain) {
		t.Errorf("带卡底徽章的画布顶边应向上留空: plain oy=%d badged oy=%d", oyPlain, oyBadged)
	}
}

// 动态死亡回顾高度 + 左手小地图避让 + Tab 敌方海克斯提示端到端串联校验。
func TestDynamicDeathRecapAndLeftMinimapIntegration(t *testing.T) {
	resetOverlayTestGlobals(t)
	const gameID int64 = 8805

	// 备份并还原 deathRecap / relic / tabState
	deathRecap.Lock()
	prevDRGame, prevDRTop, prevDRAt := deathRecap.game, deathRecap.topY, deathRecap.at
	prevDRPendY, prevDRPendN := deathRecap.pendY, deathRecap.pendN
	deathRecap.Unlock()

	relic.Lock()
	prevRelicGame, prevRelicW, prevRelicH := relic.game, relic.w, relic.h
	prevRelicSpots := relic.spots
	relic.Unlock()

	tabState.Lock()
	prevTabGame, prevTabHaveMe := tabState.game, tabState.haveMe
	prevTabMeTeam, prevTabMeRow := tabState.meTeam, tabState.meRow
	prevTabOtherConf := tabState.otherConf
	tabState.Unlock()

	t.Cleanup(func() {
		deathRecap.Lock()
		deathRecap.game, deathRecap.topY, deathRecap.at = prevDRGame, prevDRTop, prevDRAt
		deathRecap.pendY, deathRecap.pendN = prevDRPendY, prevDRPendN
		deathRecap.Unlock()

		relic.Lock()
		relic.game, relic.w, relic.h, relic.spots = prevRelicGame, prevRelicW, prevRelicH, prevRelicSpots
		relic.Unlock()

		tabState.Lock()
		tabState.game, tabState.haveMe = prevTabGame, prevTabHaveMe
		tabState.meTeam, tabState.meRow = prevTabMeTeam, prevTabMeRow
		tabState.otherConf = prevTabOtherConf
		tabState.Unlock()
	})

	// 1. 构造 1080p 矮死亡回顾截图(面板仅覆盖 0.08H~0.27H, 下方为亮色战场), 连续两帧一致后上移
	const gh = 1080
	fh := float64(gh)
	img := image.NewRGBA(image.Rect(0, 0, 1920, gh))
	for y := 0; y < gh; y++ {
		for x := 0; x < 1920; x++ {
			img.SetRGBA(x, y, color.RGBA{135, 145, 155, 255})
		}
	}
	for y := int(0.08 * fh); y <= int(0.27*fh); y++ {
		for x := int(0.01 * fh); x <= int(0.23*fh); x++ {
			img.SetRGBA(x, y, color.RGBA{18, 22, 28, 255})
		}
	}
	// 画两条彩色伤害条提供 UI 对比度
	for y := int(0.14 * fh); y <= int(0.17*fh); y++ {
		for x := int(0.03 * fh); x <= int(0.18*fh); x++ {
			img.SetRGBA(x, y, color.RGBA{220, 90, 60, 255})
		}
	}
	now := time.Now()
	deathRecapUpdate(gameID, true, img, now)
	deathRecapUpdate(gameID, true, img, now.Add(500*time.Millisecond))

	// 2. 模拟左手小地图
	relic.Lock()
	relic.game, relic.w, relic.h = gameID, 1920, 1080
	relic.spots = relicFallbackSpots(1920, 1080, true)
	relic.Unlock()

	// 3. 模拟 Tab 计分板已确认的敌方 2 个治疗系海克斯
	tabState.Lock()
	tabState.game, tabState.haveMe, tabState.meTeam, tabState.meRow = gameID, true, 0, 0
	tabState.otherConf = [2][5][sbSlots]tabOtherSlot{}
	tabState.otherConf[1][0][0] = tabOtherSlot{key: "k1", augID: "heal1", tags: []string{"heal"}}
	tabState.otherConf[1][1][0] = tabOtherSlot{key: "k2", augID: "heal2", tags: []string{"heal"}}
	tabState.Unlock()

	setAutoFlagsForTest(t, func(f *lcuAutoFlags) {
		f.OverlayAlpha = 2
		f.OverlayScale = 1
	})

	cfg := currentItemsRenderCfg(gameID)
	if !(cfg.deadTopY >= deathRecapMinTopY && cfg.deadTopY < 0.36) {
		t.Errorf("动态死亡回顾高度应上移到 [0.26, 0.36), 实际 %.3f", cfg.deadTopY)
	}
	if !cfg.leftMinimap {
		t.Error("左手小地图应返回 leftMinimap=true")
	}
	if cfg.alphaMode != 2 || cfg.scaleMode != 1 {
		t.Errorf("透明度/缩放读取错误: alpha=%d scale=%d", cfg.alphaMode, cfg.scaleMode)
	}
	if len(cfg.tabHints) == 0 || !strings.Contains(cfg.tabHints[0], "治疗") {
		t.Errorf("应透传 Tab 敌方治疗海克斯提示, 实际: %v", cfg.tabHints)
	}

	// 无 Tab 敌方海克斯提示时不占任何额外高度
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	var itemID string
	for id, it := range db.Items {
		if it.Final && it.Gold >= 2500 {
			itemID = id
			break
		}
	}
	plan := &itemPlan{Src: "海克斯实战统计", Live: true, Gold: 1200, Rows: []planRow{{ID: itemID, State: "next", Cost: 3000, Short: 1800}}}
	lk := itemsLooksShop[0]
	_, _, hEmpty := drawItemsWithHints(plan, 1080, lk, 500, 0, nil)
	_, _, hWith := drawItemsWithHints(plan, 1080, lk, 500, 0, cfg.tabHints)
	if !(hWith > hEmpty) {
		t.Errorf("有 Tab 提示时应渲染提示并增加说明高度: empty=%d with=%d", hEmpty, hWith)
	}
}

// 回归测试: augContentKeyWithFlags 必须纳入 BuildStyle 与本机 userprefs(LockVariant/PrefBoot/BanItems), 但不受金币波动影响
func TestAugContentKeyIncludesBuildStyleAndUserPrefs(t *testing.T) {
	t.Setenv("HEXKIT_DATADIR", t.TempDir())
	setDB(recoLoadDB())
	if curDB() == nil {
		t.Skip("没有推荐库")
	}
	userPrefs.saveMu.Lock()
	userPrefs.mu.Lock()
	userPrefs.loadedDir = ""
	userPrefs.champs = nil
	userPrefs.mu.Unlock()
	userPrefs.saveMu.Unlock()
	t.Cleanup(func() {
		userPrefs.saveMu.Lock()
		userPrefs.mu.Lock()
		userPrefs.loadedDir = ""
		userPrefs.champs = nil
		userPrefs.mu.Unlock()
		userPrefs.saveMu.Unlock()
	})

	const champ = 103
	session.setForTest(func(st *sessionState) {
		st.gameID, st.myChamp, st.gameMode, st.queueID = 93001, champ, "KIWI", 3270
		st.myItems, st.myItemsOK, st.myGold = []int{3020}, true, 1200
		st.ally, st.enemy = []int{103, 222}, []int{54, 89}
	})
	cards := []augChoice{
		{Slot: 0, ID: "1001", Reroll: 1},
		{Slot: 1, ID: "1002", Reroll: 1},
		{Slot: 2, ID: "1004", Reroll: 1},
	}

	baseFlags := lcuAutoFlags{}
	k0 := augContentKeyWithFlags(cards, 1, champ, baseFlags)

	// 1) 金币变化不得导致三选一重算(防信息乱跳)
	session.setForTest(func(st *sessionState) { st.myGold = 3500 })
	if kGold := augContentKeyWithFlags(cards, 1, champ, baseFlags); kGold != k0 {
		t.Fatalf("金币变化不应使缓存键失效: %q vs %q", kGold, k0)
	}

	// 2) 切换 BuildStyle 必须使缓存键失效
	safeFlags := lcuAutoFlags{BuildStyle: "safe"}
	kStyle := augContentKeyWithFlags(cards, 1, champ, safeFlags)
	if kStyle == k0 {
		t.Fatalf("切换 BuildStyle 未使 augContentKeyWithFlags 失效")
	}

	// 3) 修改 LockVariant / PrefBoot / BanItems 均必须使缓存键失效
	if err := setChampLockVariant(champ, "mayhem"); err != nil {
		t.Fatalf("setChampLockVariant 失败: %v", err)
	}
	kLock := augContentKeyWithFlags(cards, 1, champ, baseFlags)
	if kLock == k0 {
		t.Fatalf("修改 LockVariant 未使 augContentKeyWithFlags 失效")
	}

	if err := setChampPrefBoot(champ, "3020"); err != nil {
		t.Fatalf("setChampPrefBoot 失败: %v", err)
	}
	kBoot := augContentKeyWithFlags(cards, 1, champ, baseFlags)
	if kBoot == kLock {
		t.Fatalf("修改 PrefBoot 未使 augContentKeyWithFlags 失效")
	}

	if _, err := toggleChampBanItem(champ, "3157"); err != nil {
		t.Fatalf("toggleChampBanItem 失败: %v", err)
	}
	kBan := augContentKeyWithFlags(cards, 1, champ, baseFlags)
	if kBan == kBoot {
		t.Fatalf("修改 BanItems 未使 augContentKeyWithFlags 失效")
	}
}
