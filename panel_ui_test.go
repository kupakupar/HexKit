package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func resetPanelUIForTest(t *testing.T) {
	t.Helper()
	t.Setenv("HEXKIT_DATADIR", t.TempDir())
	resetChampPrefsForTest()
	lcuAutoUpdate(func(f *lcuAutoFlags) { *f = lcuAutoFlags{} })
	panelStateUpdate(func(st *panelUIState) {
		*st = panelUIState{tab: panelTabSelect}
	})
	browseUpdate(func(b *panelBrowseState) {
		*b = panelBrowseState{detailMayhem: true}
	})
	panel.maxScroll = 0
	panel.hover, panel.pressed = -1, -1
	t.Cleanup(func() {
		lcuAutoUpdate(func(f *lcuAutoFlags) { *f = lcuAutoFlags{} })
		resetChampPrefsForTest()
		session.setForTest(func(st *sessionState) {
			st.devHold = false
		})
		panelStateUpdate(func(st *panelUIState) {
			*st = panelUIState{tab: panelTabSelect}
		})
		browseUpdate(func(b *panelBrowseState) {
			*b = panelBrowseState{detailMayhem: true}
		})
		panel.maxScroll = 0
		panel.hover, panel.pressed = -1, -1
	})
}

func TestPanelSkillOrderAnd450Calibration(t *testing.T) {
	resetPanelUIForTest(t)
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}

	prio, early, full := panelFormatSkills([]int{1, 3, 2, 1, 1, 4, 1, 1, 3, 3, 4, 3, 3, 2, 2})
	if prio != "Q > E > W" || early != "Q→E→W" || !strings.HasPrefix(full, "Q E W") {
		t.Fatalf("技能加点格式化异常: prio=%q early=%q full=%q", prio, early, full)
	}
	if aramTierOf(0.54) != 1 || aramTierOf(0.51) != 2 || aramTierOf(0.49) != 3 || aramTierOf(0.47) != 4 || aramTierOf(0.44) != 5 || aramTierOf(0) != 0 {
		t.Fatalf("aramTierOf 切点异常")
	}

	// 选一个有完整技能加点、且在 450 模式下有 ARAMWR 的英雄
	var champ450 *dbChamp
	for _, c := range db.Champions {
		if c.ARAMWR > 0 {
			if v := c.pickVariant("", false); v != nil && v.Skills != nil && len(v.Skills.Order) >= 6 {
				champ450 = c
				break
			}
		}
	}
	if champ450 == nil {
		t.Skip("无满足 450+加点的英雄")
	}

	// 450 普通大乱斗模式: 板凳提示绝不能写「海克斯 T」, 必须走极地大乱斗口径; 且渲染技能加点热点
	session.setForTest(func(st *sessionState) {
		st.phase, st.myChamp, st.gameMode, st.queueID = "ChampSelect", champ450.ID, "ARAM", 450
		st.bench, st.benchOn = []benchChamp{{ID: 103}, {ID: 222}}, true
	})
	cv, hits := drawPanel(takePanelSnap(), 1.0, "", false, "")
	if cv == nil || cv.w <= 0 || cv.h <= 0 {
		t.Fatalf("450 选人面板渲染失败")
	}
	foundSkill, foundARAMBench := false, false
	for _, h := range hits {
		if strings.Contains(h.tip, "推荐加点顺序") {
			foundSkill = true
		}
		if strings.Contains(h.tip, "极地大乱斗 T") {
			foundARAMBench = true
		}
		if strings.Contains(h.tip, "海克斯 T") {
			t.Errorf("450 模式下板凳提示不应出现海克斯档位口径: %q", h.tip)
		}
	}
	if !foundSkill {
		t.Errorf("选人面板未渲染技能加点热点")
	}
	if !foundARAMBench {
		t.Errorf("450 模式下板凳应使用极地大乱斗口径")
	}

	// 唯一前排警告: 我方 3 脆皮 + 自己唯一前排, 板凳上有显著高胜率脆皮 → 必须标出唯一前排保护提示
	var soleTank, strongSquishy *dbChamp
	var squishies []int
	for _, c := range db.Champions {
		if isFrontlineChamp(c) && c.CNWR > 0 && c.CNWR < 0.50 && soleTank == nil {
			soleTank = c
		}
		if !isFrontlineChamp(c) && c.CNWR > 0 {
			if len(squishies) < 3 {
				squishies = append(squishies, c.ID)
			}
			if strongSquishy == nil || c.CNWR > strongSquishy.CNWR {
				strongSquishy = c
			}
		}
	}
	if soleTank != nil && strongSquishy != nil && strongSquishy.CNWR-soleTank.CNWR >= 0.025 && len(squishies) == 3 {
		session.setForTest(func(st *sessionState) {
			st.phase, st.myChamp, st.gameMode, st.queueID = "ChampSelect", soleTank.ID, "KIWI", 3270
			st.ally = squishies
			st.bench, st.benchOn = []benchChamp{{ID: strongSquishy.ID}}, true
		})
		_, warnHits := drawPanel(takePanelSnap(), 1.0, "", false, "")
		foundWarn := false
		for _, h := range warnHits {
			if strings.Contains(h.tip, "会换掉队内唯一前排") {
				foundWarn = true
			}
		}
		if !foundWarn {
			t.Errorf("换掉唯一前排时板凳提示未显示 soleTankWarn")
		}
	}
}

func TestPanelHideWinRateCompliance(t *testing.T) {
	resetPanelUIForTest(t)
	setDB(recoLoadDB())
	if curDB() == nil {
		t.Skip("没有推荐库")
	}

	session.setForTest(func(st *sessionState) {
		st.phase, st.myChamp, st.gameMode, st.queueID = "ChampSelect", 103, "KIWI", 3270
		st.bench, st.benchOn = []benchChamp{{ID: 222}, {ID: 157}}, true
	})

	// 校验缓存键实时随 HideWinRate 切换刷新
	snap := takePanelSnap()
	sigOff := panelRenderSig(snap, 1.0, "", "")
	lcuAutoUpdate(func(f *lcuAutoFlags) { f.HideWinRate = true })
	sigOn := panelRenderSig(snap, 1.0, "", "")
	if sigOff == sigOn {
		t.Fatalf("切换 HideWinRate 后 panelRenderSig 缓存键未刷新")
	}

	// 1) 选人页(含板凳/流派/核心/海克斯区): 除顶栏设置按钮提示外, 不应残留第三方胜率数字
	panelStateUpdate(func(st *panelUIState) { st.compareVariants = true })
	_, hits := drawPanel(takePanelSnap(), 1.0, "", false, "")
	augTips := 0
	for _, h := range hits {
		if strings.Contains(h.tip, "快捷开关覆层") {
			continue // 设置按钮说明文
		}
		if strings.Contains(h.tip, "档位 ") {
			augTips++
			parts := strings.SplitN(h.tip, " · ", 3)
			head := strings.Join(parts[:min(2, len(parts))], " · ")
			if strings.Contains(head, "%") || strings.Contains(head, "胜率") {
				t.Errorf("HideWinRate=true 时海克斯评分前缀不应含 %% 或胜率: %q", head)
			}
			continue
		}
		if strings.Contains(h.tip, "胜率") {
			t.Errorf("HideWinRate=true 时选人页提示不应出现「胜率」: %q", h.tip)
		}
	}
	if augTips == 0 {
		t.Errorf("未检出任何海克斯档位提示")
	}
	if fn := dataFootnote(champByID(103)); strings.Contains(fn, "海克斯胜率") {
		t.Errorf("HideWinRate=true 时页脚不应出现「海克斯胜率」: %q", fn)
	}

	// 2) 图鉴海克斯详情页: 最适配英雄提示不得含 % 或胜率
	panelStateUpdate(func(st *panelUIState) { st.tab = panelTabBrowse })
	browseUpdate(func(b *panelBrowseState) {
		b.mode = 1
		b.selectedAug = "1001"
	})
	_, bHits := drawPanel(takePanelSnap(), 1.0, "", false, "")
	for _, h := range bHits {
		if strings.Contains(h.tip, "适配档位") && (strings.Contains(h.tip, "%") || strings.Contains(h.tip, "胜率")) {
			t.Errorf("HideWinRate=true 时图鉴海克斯详情不应含 %% 或胜率: %q", h.tip)
		}
	}
}

func TestPanelVariantComparePrefsAndSettings(t *testing.T) {
	resetPanelUIForTest(t)
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}
	// 找一个至少 2 个流派、有鞋和备选装的英雄
	var c *dbChamp
	for _, ch := range db.Champions {
		vs := ch.variantsFor(true)
		if len(vs) >= 2 && len(vs[0].Boots) > 0 && (len(vs[0].Next) > 0 || len(vs[0].Situ) > 0) {
			c = ch
			break
		}
	}
	if c == nil {
		t.Skip("无多流派英雄")
	}
	session.setForTest(func(st *sessionState) {
		st.phase, st.myChamp, st.gameMode, st.queueID = "ChampSelect", c.ID, "KIWI", 3270
	})

	// 触发「锁流派」「流派对比」「偏好鞋」「屏蔽情境装」交互
	_, hits := drawPanel(takePanelSnap(), 1.0, "", false, "")
	clickByTip := func(hits []panelHit, substr string) bool {
		for _, h := range hits {
			if strings.Contains(h.tip, substr) && h.act != nil {
				h.act()
				return true
			}
		}
		return false
	}
	if !clickByTip(hits, "锁定当前流派") {
		t.Fatalf("未找到「锁流派」交互按钮")
	}
	lockedID := getChampPrefs(c.ID).LockVariant
	if lockedID == "" {
		t.Fatalf("点击锁流派后 LockVariant 应非空")
	}
	if !clickByTip(hits, "并排对比当前英雄各流派") || !panelStateSnap().compareVariants {
		t.Fatalf("点击「流派对比」后应展开对比视图")
	}
	if !clickByTip(hits, "点击设为偏好鞋") {
		t.Fatalf("未找到偏好鞋交互按钮")
	}
	if p := getChampPrefs(c.ID); p.PrefBoot == "" {
		t.Fatalf("点击鞋子后 PrefBoot 应非空")
	}
	if !clickByTip(hits, "点击屏蔽该情境装") {
		t.Fatalf("未找到屏蔽情境装交互按钮")
	}
	if p := getChampPrefs(c.ID); len(p.BanItems) != 1 {
		t.Fatalf("点击屏蔽情境装后 BanItems 应为 1, 得到 %v", p.BanItems)
	}
	// 展开对比视图下重绘应包含切换流派行; 点击切到另一流派时应同步解除旧流派锁定(与 itemplan.go 对齐)
	_, cmpHits := drawPanel(takePanelSnap(), 1.0, "", false, "")
	switchedOther := false
	for _, h := range cmpHits {
		if strings.Contains(h.tip, "点击切换到流派") && h.act != nil {
			h.act()
			if getChampPrefs(c.ID).LockVariant == "" {
				switchedOther = true
				break
			}
		}
	}
	if !switchedOther {
		t.Errorf("在对比视图切换到其他流派时应解除原流派锁定(原锁=%q)", lockedID)
	}

	// 打开快捷设置抽屉并点击「合规仅显示档位」和「普通大乱斗(450)自动续局」
	if !clickByTip(cmpHits, "快捷开关覆层") || !panelStateSnap().settingsOpen {
		t.Fatalf("点击顶栏设置按钮应打开快捷设置抽屉")
	}
	_, setHits := drawPanel(takePanelSnap(), 1.0, "", false, "")
	if !clickByTip(setHits, "隐藏界面内胜率") || !lcuAutoGet().HideWinRate {
		t.Errorf("设置抽屉切换 HideWinRate 失败")
	}
	if !clickByTip(setHits, "单排普通极地大乱斗(450)") || !lcuAutoGet().AutoRequeueARAM {
		t.Errorf("设置抽屉切换 AutoRequeueARAM 失败")
	}
}

func TestPanelBrowseFiltersScrollAndReviewTab(t *testing.T) {
	resetPanelUIForTest(t)
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}

	// 图鉴筛选逻辑
	allCh := browseFilterChamps(db, 0, "", "", "")
	t1Ch := browseFilterChamps(db, 1, "", "", "")
	mageCh := browseFilterChamps(db, 0, "mage", "", "")
	agCh := browseFilterChamps(db, 0, "", "AG", "")
	if len(allCh) < 100 || len(t1Ch) == 0 || len(t1Ch) >= len(allCh) || len(mageCh) == 0 || len(agCh) == 0 {
		t.Fatalf("英雄图鉴筛选结果异常: all=%d t1=%d mage=%d ag=%d", len(allCh), len(t1Ch), len(mageCh), len(agCh))
	}
	allAug := browseFilterAugs(db, "", "")
	prisAug := browseFilterAugs(db, "prismatic", "")
	if len(allAug) < 150 || len(prisAug) == 0 || len(prisAug) >= len(allAug) {
		t.Fatalf("海克斯图鉴筛选异常: all=%d pris=%d", len(allAug), len(prisAug))
	}
	fits := browseTopChampsForAug(db, allAug[0].id, 8)
	if len(fits) == 0 {
		t.Errorf("反查海克斯适配英雄不应为空: aug=%s", allAug[0].id)
	}

	// 视口滚动与裁剪测试(图鉴列表页: 滚后列表热点严禁越界盖住顶栏页签或底栏)
	panelStateUpdate(func(st *panelUIState) { st.tab = panelTabBrowse })
	panel.scale = 1.0
	cv1, _ := drawPanel(takePanelSnap(), 1.0, "", false, "")
	if cv1 == nil || panel.maxScroll <= 0 {
		t.Fatalf("173 英雄列表应触发视口滚动(maxScroll=%d)", panel.maxScroll)
	}
	if !panelScrollBy(-240) || panelStateSnap().scrollY <= 0 {
		t.Fatalf("向下滚轮应推进 scrollY, 得到 %d", panelStateSnap().scrollY)
	}
	cv2, scrolledHits := drawPanel(takePanelSnap(), 1.0, "", false, "")
	if cv2 == nil || cv2.h != cv1.h {
		t.Fatalf("滚动前后窗口高度应稳定: %d vs %d", cv1.h, cv2.h)
	}
	bodyTop := 38 + 30 // 1.0x DPI 下 titleH + tabH
	for _, h := range scrolledHits {
		if strings.HasPrefix(h.tip, "查看 ") && h.y0 < bodyTop {
			t.Errorf("滚动后的图鉴列表项热点越界侵入顶栏页签: y0=%d < bodyTop=%d tip=%q", h.y0, bodyTop, h.tip)
		}
	}

	// 复盘诊断页(含合成数据与空态渲染)
	sum := reviewSummary{
		TotalGames: 12, Wins: 8, WinRate: 8.0 / 12.0,
		StyleGames: 10, StyleRho: -0.35, StyleLabel: "稳健", StyleWhy: "近 10 场你的阵亡是同局同职业的 1.18 倍",
		TotalOffers: 40, ResolvedOffers: 36, FollowedOffers: 28, FollowRate: 28.0 / 36.0,
		FollowWins: 20, FollowTotal: 28, FollowWinRate: 20.0 / 28.0,
		OverrideWins: 4, OverrideTotal: 8, OverrideWinRate: 0.5,
		ComboHits: 5, RerollCount: 14, RerollFollowed: 9,
		ReconciledGames: 10, SelfTabFound: 30, SelfTabRight: 29, SelfTabTotal: 32, SelfTabPrec: 29.0 / 30.0,
		OtherTabFound: 40, OtherTabRight: 37, OtherTabTotal: 180, OtherTabPrec: 37.0 / 40.0,
		TopChamps: []reviewChampStat{{ChampID: 103, Name: "阿狸", Games: 4, Wins: 3, WinRate: 0.75}},
		TopAugs:   []reviewAugStat{{AugID: "1001", Name: augName("1001"), Picks: 3, Wins: 2, WinRate: 0.67}},
		ByRecKind: []reviewRecByStat{{RecBy: "data", Offers: 30, Follows: 22, FollowWins: 16, FollowGames: 22, FollowWinRate: 16.0 / 22.0}},
		Health:    runtimeHealth{OCRReady: true, OCRNote: "就绪", LastScanMs: 38, TotalScans: 120, OfferHits: 4, RelicSpots: 4, Headliner: "心之钢"},
	}
	rv, rvHits, totalH := drawReviewWithSummary(sum, 356, 13, 680, 0, 68, 1.0, false)
	if rv == nil || totalH <= 200 || len(rvHits) == 0 {
		t.Fatalf("复盘页渲染异常: h=%d hits=%d", totalH, len(rvHits))
	}
	// 空态渲染不崩溃
	rvEmpty, _, _ := drawReviewWithSummary(reviewSummary{}, 356, 13, 680, 0, 68, 1.0, true)
	if rvEmpty == nil || rvEmpty.h <= 0 {
		t.Fatalf("空态复盘页渲染失败")
	}
}

func TestDevHTTPReviewAndPanelParams(t *testing.T) {
	resetPanelUIForTest(t)
	setDB(recoLoadDB())
	if curDB() == nil {
		t.Skip("没有推荐库")
	}

	// /reco/review 只读接口(非 dev 也应可用)
	req := httptest.NewRequest(http.MethodGet, "/reco/review", nil)
	rw := httptest.NewRecorder()
	handleReco(rw, req)
	if rw.Code != 200 {
		t.Fatalf("GET /reco/review 失败: %d %s", rw.Code, rw.Body.String())
	}
	var sum reviewSummary
	if err := json.Unmarshal(rw.Body.Bytes(), &sum); err != nil {
		t.Fatalf("/reco/review 返回非法 JSON: %v", err)
	}

	// /reco/dev 预览页签与偏好(需 -dev)
	oldDev := *flagDev
	*flagDev = true
	defer func() { *flagDev = oldDev }()
	reqDev := httptest.NewRequest(http.MethodGet, "/reco/dev?phase=ChampSelect&mode=KIWI&me=103&tab=browse&browseMode=aug&browseAug=1001&lockVariant=mayhem&prefBoot=3020", nil)
	rwDev := httptest.NewRecorder()
	handleReco(rwDev, reqDev)
	uiSt := panelStateSnap()
	bs := browseSnap()
	if rwDev.Code != 200 || uiSt.tab != panelTabBrowse || bs.mode != 1 || bs.selectedAug != "1001" {
		t.Fatalf("/reco/dev 面板参数未生效: code=%d tab=%d mode=%d aug=%q", rwDev.Code, uiSt.tab, bs.mode, bs.selectedAug)
	}
	if p := getChampPrefs(103); p.LockVariant != "mayhem" || p.PrefBoot != "3020" {
		t.Fatalf("/reco/dev 偏好参数未写入: %+v", p)
	}

	// /reco/state 携带 panelTab 与 prefs
	reqSt := httptest.NewRequest(http.MethodGet, "/reco/state", nil)
	rwSt := httptest.NewRecorder()
	handleReco(rwSt, reqSt)
	var st map[string]any
	if err := json.Unmarshal(rwSt.Body.Bytes(), &st); err != nil || st["panelTab"] != "browse" {
		t.Fatalf("/reco/state 应返回 panelTab=browse: %v %v", err, st["panelTab"])
	}

	// 并发安全回归: HTTP /reco/dev + /reco/state 与面板渲染并发调用不得数据竞争或死锁
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		urls := []string{
			"/reco/dev?phase=ChampSelect&mode=KIWI&me=103&tab=select&compare=1",
			"/reco/dev?phase=ChampSelect&mode=KIWI&me=103&tab=browse&browseMode=champ",
			"/reco/dev?phase=ChampSelect&mode=KIWI&me=103&tab=review&settings=1",
			"/reco/state",
		}
		for i := 0; i < 16; i++ {
			r := httptest.NewRequest(http.MethodGet, urls[i%len(urls)], nil)
			handleReco(httptest.NewRecorder(), r)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 12; i++ {
			cv, _ := drawPanel(takePanelSnap(), 1.0, "", false, "")
			if cv == nil || cv.w <= 0 || cv.h <= 0 {
				t.Errorf("并发渲染返回空画布")
			}
		}
	}()
	wg.Wait()
}

// 回归测试 1: 复盘页开启 HideWinRate 后(空态 + 满态)全页零 %、零「胜率」残留
func TestPanelReviewHideWinRateNoLeak(t *testing.T) {
	resetPanelUIForTest(t)
	setDB(recoLoadDB())
	fullSum := reviewSummary{
		TotalGames: 12, Wins: 8, WinRate: 8.0 / 12.0,
		StyleGames: 10, StyleRho: -0.35, StyleLabel: "稳健", StyleWhy: "近 10 场你的阵亡是同局同职业的 1.18 倍",
		TotalOffers: 40, ResolvedOffers: 36, FollowedOffers: 28, FollowRate: 28.0 / 36.0,
		FollowWins: 20, FollowTotal: 28, FollowWinRate: 20.0 / 28.0,
		OverrideWins: 4, OverrideTotal: 8, OverrideWinRate: 0.5,
		ComboHits: 5, RerollCount: 14, RerollFollowed: 9,
		ReconciledGames: 10, SelfTabFound: 30, SelfTabRight: 29, SelfTabTotal: 32, SelfTabPrec: 29.0 / 30.0,
		OtherTabFound: 40, OtherTabRight: 37, OtherTabTotal: 180, OtherTabPrec: 37.0 / 40.0,
		TopChamps: []reviewChampStat{{ChampID: 103, Name: "阿狸", Games: 4, Wins: 3, WinRate: 0.75}},
		TopAugs:   []reviewAugStat{{AugID: "1001", Name: augName("1001"), Picks: 3, Wins: 2, WinRate: 0.67}},
		ByRecKind: []reviewRecByStat{{RecBy: "data", Offers: 30, Follows: 22, FollowWins: 16, FollowGames: 22, FollowWinRate: 16.0 / 22.0}},
		Health:    runtimeHealth{OCRReady: true, OCRNote: "就绪", LastScanMs: 38, TotalScans: 120, OfferHits: 4, RelicSpots: 4, Headliner: "心之钢"},
	}

	for name, sum := range map[string]reviewSummary{
		"full":  fullSum,
		"empty": {},
	} {
		m := buildReviewTextModel(sum, true)
		for _, txt := range m.allTexts() {
			if strings.Contains(txt, "%") || strings.Contains(txt, "胜率") {
				t.Errorf("复盘页 HideWinRate=true (%s) 泄漏了胜率/百分比文本: %q", name, txt)
			}
		}
		cv, _, h := drawReviewWithSummary(sum, 356, 13, 680, 0, 68, 1.0, true)
		if cv == nil || h <= 0 {
			t.Fatalf("复盘页 HideWinRate=true (%s) 渲染失败", name)
		}
	}

	// 关闭 HideWinRate 时应保留原有 % 展示
	mShow := buildReviewTextModel(fullSum, false)
	if !strings.Contains(mShow.kpis[1].val, "%") || !strings.Contains(mShow.kpis[1].title, "胜率") {
		t.Errorf("HideWinRate=false 应保留海克斯胜率展示: %+v", mShow.kpis[1])
	}
}

// 回归测试 2: 图鉴跨类型详情跳转严格互斥, 返回列表后两字段全清零不阻断 Esc 与键盘过滤
func TestPanelBrowseCrossJumpClearsOtherSelection(t *testing.T) {
	resetPanelUIForTest(t)
	setDB(recoLoadDB())
	db := curDB()
	if db == nil {
		t.Skip("没有推荐库")
	}

	// 1) 从英雄详情点击海克斯 -> 跳入海克斯详情时必须清空 selectedChamp
	browseUpdate(func(b *panelBrowseState) {
		b.mode, b.selectedChamp, b.selectedAug, b.detailMayhem = 0, 103, "", true
	})
	_, hits, _ := drawBrowseViewport(db, 356, 13, 680, 0, 68, 1.0, false)
	jumpedAug := false
	for _, h := range hits {
		if h.act != nil && !strings.Contains(h.tip, "返回") && !strings.Contains(h.tip, "切换") {
			h.act()
			if bs := browseSnap(); bs.mode == 1 && bs.selectedAug != "" {
				jumpedAug = true
				if bs.selectedChamp != 0 {
					t.Fatalf("英雄详情跳海克斯详情后残留 selectedChamp=%d", bs.selectedChamp)
				}
				break
			}
		}
	}
	if !jumpedAug {
		t.Fatalf("未找到英雄详情页跳海克斯详情的热点")
	}

	// 2) 从海克斯详情点击最适配英雄 -> 跳回英雄详情时必须清空 selectedAug
	_, hits2, _ := drawBrowseViewport(db, 356, 13, 680, 0, 68, 1.0, false)
	jumpedChamp := false
	for _, h := range hits2 {
		if h.act != nil && strings.Contains(h.tip, "点击查看英雄详情") {
			h.act()
			bs := browseSnap()
			jumpedChamp = true
			if bs.mode != 0 || bs.selectedChamp == 0 || bs.selectedAug != "" {
				t.Fatalf("海克斯详情跳英雄详情后状态未互斥: %+v", bs)
			}
			break
		}
	}
	if !jumpedChamp {
		t.Fatalf("未找到海克斯详情页跳英雄详情的热点")
	}

	// 3) 点击返回英雄列表 -> 两字段全清零, 键盘过滤条件 (selectedChamp==0 && selectedAug=="") 畅通
	_, hits3, _ := drawBrowseViewport(db, 356, 13, 680, 0, 68, 1.0, false)
	backed := false
	for _, h := range hits3 {
		if h.act != nil && strings.Contains(h.tip, "返回英雄图鉴列表") {
			h.act()
			backed = true
			break
		}
	}
	if !backed {
		t.Fatalf("未找到返回英雄列表按钮")
	}
	if bs := browseSnap(); bs.selectedChamp != 0 || bs.selectedAug != "" {
		t.Fatalf("返回列表后两字段必须全清零: %+v", bs)
	}

	// 4) /reco/dev 先 browseChamp 再 browseAug 也必须严格互斥
	oldDev := *flagDev
	*flagDev = true
	defer func() { *flagDev = oldDev }()
	handleReco(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/reco/dev?tab=browse&browseChamp=103", nil))
	if bs := browseSnap(); bs.selectedChamp != 103 || bs.selectedAug != "" {
		t.Fatalf("/reco/dev browseChamp 未清 selectedAug: %+v", bs)
	}
	handleReco(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/reco/dev?tab=browse&browseAug=1001", nil))
	if bs := browseSnap(); bs.selectedAug != "1001" || bs.selectedChamp != 0 {
		t.Fatalf("/reco/dev browseAug 未清 selectedChamp: %+v", bs)
	}
}

// 回归测试 3: 开启 HideWinRate 后首帧底栏对上一帧残留 hover tip 做兜底清理, 不泄漏 %/胜率
func TestPanelHideWinRateFirstFrameFootSanitize(t *testing.T) {
	resetPanelUIForTest(t)
	setDB(recoLoadDB())
	staleTip := "阿狸 · 估计胜率 54.2%(+2.3pp) · 点击查看英雄详情"
	foot, _ := panelFootText(panelSnap{}, "", false, staleTip, true)
	if strings.Contains(foot, "%") || strings.Contains(foot, "胜率") || strings.Contains(foot, "pp") {
		t.Fatalf("HideWinRate=true 首帧底栏仍残留旧 tip 胜率信息: %q", foot)
	}
	if foot == "" {
		t.Fatalf("清理后的底栏提示不应为空")
	}
	// 非空 status msg 正常优先显示
	msgFoot, _ := panelFootText(panelSnap{}, "已开启仅显示档位模式(隐藏胜率)", false, staleTip, true)
	if msgFoot != "已开启仅显示档位模式(隐藏胜率)" {
		t.Fatalf("状态提示消息不应被错误篡改: %q", msgFoot)
	}
	// 通过 drawPanel 实走一次带 staleTip 的首帧绘制不崩溃
	lcuAutoUpdate(func(a *lcuAutoFlags) { a.HideWinRate = true })
	if cv, _ := drawPanel(panelSnap{phase: "None"}, 1.0, "", false, staleTip); cv == nil || cv.h <= 0 {
		t.Fatalf("带 staleTip 开启 HideWinRate 绘制失败")
	}
}
