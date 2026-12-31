// augrec.go — 局内海克斯三选一识别: 截图 + 彩色图标模板匹配(不读内存, 不用 OCR)
//
// 原理: 三选一界面三张卡水平排开, 卡上的强化图标与 assets/augicons 一一对应(按稀有度着色)。
// 对每个卡位在预期位置附近做多尺度搜索, 用带透明遮罩的 RGB 零均值归一化相关(ZNCC)打分,
// 三张卡都高分且几何上对齐才算识别成功; 按本英雄海克斯 tier 给出推荐。
// 触发: 局内(海克斯大乱斗)自动轮询 + 全局热键 F8 + 手动选择 + 截图校准。
//
// 几何参数(相对游戏画面高度 H): 中卡中心 x = mid*W, 卡间距 dx*H, 图标中心 y*H, 图标边长 size*H。
// 默认值是经验估计(UNVERIFIED), 可在「海克斯 → 校准」里截图点选三张卡的图标自动生成。
package main

import (
	"image"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ---------- 识别状态 ----------

var augState struct {
	sync.Mutex
	Active  bool
	Source  string // auto / f8 / manual / test
	Choices []augChoice
	At      time.Time
	Note    string
	ScanMs  int64
	champ   int
	pending string       // 上次全扫的结果签名(连续两次一致才激活)
	gen     int          // 清除/手动选择时 +1, 进行中的旧扫描据此作废
	slots   [3]slotTrack // 本次三选一的卡位跟踪(augtrack.go)
	warm    int          // 还没显示时只读到两张的次数(再确认一次才显示, 免得先画两张再跳成三张)
	orgX    int          // 截图左上角屏幕坐标(覆盖层定位)
	orgY    int
	orgW    int // 截图时的游戏客户区大小(窗口变了覆盖层就收起)
	orgH    int
	hwnd    uintptr // 截图时的游戏窗口(0 = 主屏)
	scans   int     // 本局扫描次数(诊断)
}

var scanBusy atomic.Bool // 同一时间只跑一个扫描(F8 连按/接口并发不会堆积)

func sigOf(cs []augChoice) string {
	var p []string
	for _, c := range cs {
		p = append(p, c.ID)
	}
	return strings.Join(p, ",")
}

// augScanOnce 截图识别一次。immediate=true(F8/手动)一次命中就激活
// scanSkipped 上一次 augScanOnce 返回 false 是因为跳过(扫描忙/结果作废/等确认), 不是没读到卡: 监视循环不计 miss
var scanSkipped atomic.Bool

func augScanOnce(immediate bool, source string) bool {
	scanSkipped.Store(false)
	if source == "auto" { // 切出游戏(看别的窗口)时不扫: 截到的是别的窗口, 白费 CPU; 回来时三选一还在就接着标
		if h := gameWindow(); h != 0 && !gameIsForeground(h) {
			scanSkipped.Store(true)
			return false
		}
	}
	if !scanBusy.CompareAndSwap(false, true) {
		scanSkipped.Store(true)
		return false
	}
	defer scanBusy.Store(false)
	augState.Lock()
	gen := augState.gen
	augState.Unlock()
	champAtStart := session.MyChamp()
	t0 := time.Now()
	img, src, ox, oy, ghwnd, err := grabGameAt()
	if err != nil {
		augState.Lock()
		augState.Note = err.Error()
		augState.Unlock()
		return false
	}
	return augProcessShot(img, src, ox, oy, ghwnd, immediate, source, gen, champAtStart, t0)
}

// augProcessShot 一张游戏截图走完三选一识别 → 卡位跟踪 → 更新状态(和截图分开, 录像回放测试 TestOverlayReplay 也走这里)
func augProcessShot(img *image.RGBA, src string, ox, oy int, ghwnd uintptr, immediate bool, source string, gen int, champAtStart int, t0 time.Time) bool {
	lastScan.Store(&scanShot{img, src, time.Now()})
	augState.Lock()
	wide := source != "auto" || augState.scans%4 == 0 // 整块区域兜底比较费, 自动扫描每 4 次才做一次
	active := augState.Active
	augState.Unlock()
	offerShown := active || cardFramesAt(img) >= 2
	if !offerShown {
		stickerScreenGone() // 没有选卡界面: 上一屏的贴纸记录作废(heartsteel.go)
		badgeScreenGone()   // 没有选卡界面: 上一屏的卡底信号记录作废(augocr.go)
	}
	relicObserve(img, offerShown) // 血包计时顺便看小地图(三选一界面画面变暗, 不用)
	if source == "auto" && !offerShown {
		tabObserve(img)        // 按着 Tab 时顺便读计分板上自己与敌我海克斯(tabboard.go)
		deathRecapObserve(img) // 阵亡态动态量死亡回顾底边(deathrecap.go, 零额外截图)
	}
	if source == "auto" {
		headlinerObserve(img) // 开局认本局乐队(headliner.go; 出生时第一屏三选一和公告同时在, 三选一开着也看)
	}
	// 先看画面上有没有三张卡的金边(约 3 毫秒): 没有就不做文字识别。局内大部分时间没有三选一,
	// 原来只要名字带有亮像素(特效/英雄)就去 OCR, 读不出还换两种方式再读, 每秒最多 9 次, 整局空转。
	// 每 5 次仍无条件识别一次兜底(别的分辨率/界面缩放下金边位置对不上时也能认出来, 只是慢一点)
	if source == "auto" && !active && cardFramesAt(img) < 2 && gateSkips.Add(1)%5 != 0 {
		augState.Lock()
		augState.Note = "未检测到三选一"
		augState.scans++
		augState.Unlock()
		return false
	}
	res, fresh := scanImageFull(img, true, wide)
	// 屏幕截图认不出时隔几次试一下窗口自画(录像回放的帧不换成实机截图)
	if source == "auto" && src != "replay" && !res.ok && !res.near && !strings.Contains(src, "printwindow") && !capSeenOffer.Load() {
		if capScreenMiss.Add(1)%6 == 0 {
			if wi, wsrc, wox, woy, wh, werr := grabWindowAt(); werr == nil {
				if r2, f2 := scanImageFull(wi, true, true); r2.ok {
					img, src, ox, oy, ghwnd, res, fresh = wi, wsrc, wox, woy, wh, r2, f2
					capPrefWindow.Store(true)
					logf("aug: 屏幕截图认不出三选一, 窗口自画认出来了, 本局改用窗口自画")
				}
			}
		}
	}
	if res.special == "penta" { // 五杀乐队技能卡: 不走三选一流程, 只在卡上标推荐(pentaui.go)
		notePentaOffer(img, res.penta, ox, oy, ghwnd)
	}
	if res.special != "" { // 选属性/五杀技能卡出来了 = 上一屏三选一已经结束: 马上收起(卡位一样, 晚收起的话点这屏的卡会被记成点了上一屏的海克斯)
		augState.Lock()
		on := augState.Active && (augState.Source == "auto" || augState.Source == "f8")
		augState.Unlock()
		if on {
			closeOffer()
		}
	}
	if source == "f8" {
		queueCapture(img, "f8")
		logf("aug: F8 识别(%s %dx%d) ok=%v %s %v", src, res.w, res.h, res.ok, res.reason, res.ocrText)
	} else if res.near {
		queueCapture(img, "near")
	}
	augState.Lock()
	defer augState.Unlock()
	augState.scans++
	if augState.gen != gen { // 扫描期间用户清除/手动选择/三选一收起了, 结果作废
		scanSkipped.Store(true)
		return false
	}
	if (augState.Source == "manual" || augState.Source == "test") && augState.Active && source == "auto" {
		scanSkipped.Store(true)
		return false // 不覆盖手动结果
	}
	augState.ScanMs = time.Since(t0).Milliseconds()
	augHealthNoteScan(augState.ScanMs, strings.Contains(res.reason, "黑屏"))
	// 卡位跟踪(augtrack.go): 读到名字的更新进卡位记忆, 显示的是稳定的那份
	now := time.Now()
	nFresh := 0
	byOCR := false
	for _, c := range res.choices {
		if c.By == "ocr" && c.Slot >= 0 && c.Slot < 3 && fresh[c.Slot] {
			nFresh++
			byOCR = true
		}
	}
	activeOCR := augState.Active && len(augState.Choices) > 0 && augState.Choices[0].By == "ocr"
	if byOCR || activeOCR { // 图标路线(没有中文 OCR 的电脑)不走跟踪
		merged := trackOffer(&augState.slots, augState.Active, res.choices, fresh, img.Bounds().Dy(), now)
		// 同步卡底信号到已采信卡位(不改 augtrack.go, 保证后续帧不丢 Badges)
		for _, c := range res.choices {
			if c.Slot >= 0 && c.Slot < 3 && len(c.Badges) > 0 && augState.slots[c.Slot].c.ID == c.ID {
				augState.slots[c.Slot].c.Badges = append([]string(nil), c.Badges...)
			}
		}
		for i := range merged {
			if k := merged[i].Slot; k >= 0 && k < 3 && augState.slots[k].c.ID == merged[i].ID && len(augState.slots[k].c.Badges) > 0 {
				merged[i].Badges = append([]string(nil), augState.slots[k].c.Badges...)
			}
		}
		switch {
		case nFresh == 0: // 一张都没读到: 当作没有(连续两次收起; 卡片还在时至少能读到一张)
			res.ok = false
			if res.reason == "" {
				res.reason = "未检测到三选一"
			}
		case len(merged) < 2:
			res.ok = false
			if res.reason == "" {
				res.reason = "只读到 1 张卡"
			}
		case !augState.Active && len(merged) < 3 && augState.warm < 1:
			augState.warm++ // 刚弹出只读到两张: 再确认一次
			augState.Note = "只读到两张, 再确认一次"
			scanSkipped.Store(true)
			return false
		default:
			res.choices, res.ok, res.reason = merged, true, ""
		}
		if !res.ok && !augState.Active {
			augState.warm = 0
		}
	}
	if !res.ok {
		augState.Note = res.reason
		augState.pending = ""
		return false
	}
	sig := sigOf(res.choices)
	byOCR = byOCR || (len(res.choices) > 0 && res.choices[0].By == "ocr")
	if !immediate && !byOCR && !augState.Active && augState.pending != sig {
		augState.pending = sig // 只靠图标时等下一次确认; 读到名字的直接采信
		return false
	}
	if sig != augState.pending || !augState.Active {
		augHealthNoteOffer()
		names := []string{}
		for _, c := range res.choices {
			n := c.Name
			if c.Best {
				n += "(推荐)"
			}
			names = append(names, n)
		}
		logf("aug: 识别到三选一[%s/%s] %s", source, res.choices[0].By, strings.Join(names, " / "))
		queueCapture(img, "offer")
	}
	augState.pending = sig
	augState.Active, augState.Source, augState.Choices = true, source, res.choices
	augState.At, augState.Note = time.Now(), ""
	augState.champ = champAtStart
	augState.orgX, augState.orgY = ox, oy
	augState.orgW, augState.orgH, augState.hwnd = img.Bounds().Dx(), img.Bounds().Dy(), ghwnd
	return true
}

// augInit 启动时同步载入几何与模板(必须在 HTTP/热键/轮询开始前完成, 之后只读)
func augInit() {
	augLoadGeometry()
	loadAugTemplates()
}

// augWatchLoop 局内(海克斯大乱斗或模式未知)自动识别
// scanShot 最近一次自动扫描的截图(诊断截图用)
type scanShot struct {
	img *image.RGBA
	src string
	at  time.Time
}

var (
	lastScan      atomic.Pointer[scanShot]
	capSeenOffer  atomic.Bool  // 本局认出过三选一
	capScreenMiss atomic.Int64 // 本局屏幕截图连续认不出的次数
)

// 诊断截图: 进游戏(局内接口可用)后这几个时刻还没认出过三选一就存一张。
// 第一次三选一在出生时就弹出, 别人电脑上「没有海克斯推荐」时这几张能看出截到的到底是什么
var diagShotAt = []time.Duration{3 * time.Second, 10 * time.Second, 25 * time.Second}

func augWatchLoop() {
	miss := 0
	diag := map[string]bool{} // 本局记过日志的未识别原因
	black, blackTold := 0, false
	var liveSince time.Time // 本局局内接口第一次可用的时刻
	shots, seenOffer := 0, false
	go augClickLoop()
	for {
		augState.Lock()
		on := augState.Active
		augState.Unlock()
		if on { // 三选一开着时扫快一点(重掷后尽快更新标注)
			time.Sleep(600 * time.Millisecond)
		} else {
			time.Sleep(500 * time.Millisecond) // 没有三选一时只截图看金边(很便宜), 卡片弹出来更快标上
		}
		inGame, mayhem, liveOK, me := session.AugWatchContext()

		augState.Lock()
		src := augState.Source
		active := augState.Active
		// 手动/测试结果保留 5 分钟, 换英雄则失效
		if active && (src == "manual" || src == "test") {
			if time.Since(augState.At) > 5*time.Minute || (augState.champ != 0 && me != 0 && augState.champ != me) {
				augState.Active = false
			}
			augState.Unlock()
			continue
		}
		augState.Unlock()

		if !inGame || !mayhem {
			if active {
				closeOffer()
			}
			miss = 0
			if len(diag) > 0 || black > 0 || blackTold || !liveSince.IsZero() {
				diag, black, blackTold = map[string]bool{}, 0, false
				liveSince, shots, seenOffer = time.Time{}, 0, false
				capPrefWindow.Store(false)
				capSeenOffer.Store(false)
				capScreenMiss.Store(0)
			}
			continue
		}
		if liveOK && liveSince.IsZero() {
			liveSince = time.Now()
		}
		if augScanOnce(false, "auto") {
			miss, black, seenOffer = 0, 0, true
			capSeenOffer.Store(true)
			continue
		}
		augState.Lock()
		act := augState.Active
		note := augState.Note
		augState.Unlock()
		augDiag(note, diag, &black, &blackTold)
		if !seenOffer && !liveSince.IsZero() && shots < len(diagShotAt) && time.Since(liveSince) >= diagShotAt[shots] {
			// 只用本局、这几秒内的截图(截图一直失败时不占名额, 也不拿上一局的)
			if sh := lastScan.Load(); sh != nil && sh.at.After(liveSince) && time.Since(sh.at) < 3*time.Second {
				shots++
				queueCapture(sh.img, "diag")
				logf("aug: 诊断截图 %d/%d(%s %dx%d, 未识别: %s)", shots, len(diagShotAt), sh.src, sh.img.Bounds().Dx(), sh.img.Bounds().Dy(), note)
			} else if time.Since(liveSince) >= diagShotAt[shots]+5*time.Second {
				shots++ // 一直截不到图: 放弃这一张(原因已经记在日志里)
			}
		}
		if act && !scanSkipped.Load() {
			miss++
			if miss >= 2 { // 连续两次一张都读不到 = 已选完/关掉了
				closeOffer()
				miss = 0
			}
		}
	}
}

// augDiag 自动扫描没认出来时: 每种原因每局记一次日志(别人电脑上不出标注时, 日志能看出卡在截图/文字识别/找卡哪一步);
// 截图持续黑屏(全屏模式)弹一次提示, 不然玩家只会觉得「没有海克斯推荐」
func augDiag(note string, seen map[string]bool, black *int, told *bool) {
	if note == "" {
		return
	}
	if strings.Contains(note, "黑屏") {
		*black++
		if *black >= 8 && !*told {
			*told = true
			guiNotify("三选一识别不了", "游戏截图是黑的(多半是全屏模式)。游戏设置 → 视频 → 窗口模式改成「无边框」。")
		}
	} else {
		*black = 0
	}
	key := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r == '.' {
			return -1
		}
		return r
	}, note)
	if !seen[key] && len(seen) < 15 {
		seen[key] = true
		logf("aug: 本局首次出现的未识别原因: %s", note)
	}
}

// closeOffer 三选一结束: 收起标注, 根据最后点击的卡记录选中的海克斯
func closeOffer() {
	augState.Lock()
	choices := append([]augChoice(nil), augState.Choices...)
	latest := slotLatestIDs(&augState.slots)
	src := augState.Source
	augState.Active = false
	augState.gen++ // 在途的扫描作废(收起后不会被旧截图画回来)
	augState.slots, augState.warm = [3]slotTrack{}, 0
	augState.Unlock()
	stickerOfferClosed()
	badgeOfferClosed()
	if src == "auto" || src == "f8" {
		augOfferClosed(choices, latest)
	}
}

func augOrigin() (orgX, orgY int) {
	augState.Lock()
	defer augState.Unlock()
	return augState.orgX, augState.orgY
}

func augOverlaySnapshot(allowTest bool) (ok bool, hideWhy string, hwnd uintptr, orgX, orgY, orgW, orgH, champ int, cs []augChoice) {
	augState.Lock()
	defer augState.Unlock()
	ok = augState.Active && (augState.Source == "auto" || augState.Source == "f8" || (allowTest && augState.Source == "test"))
	if ok && augState.Source != "test" && time.Since(augState.At) > 6*time.Second {
		ok, hideWhy = false, "超过 6 秒没扫到卡"
	}
	hwnd, orgX, orgY, orgW, orgH, champ = augState.hwnd, augState.orgX, augState.orgY, augState.orgW, augState.orgH, augState.champ
	if ok {
		for _, c := range augState.Choices {
			if c.CardR > c.CardL && c.CardB > c.CardT {
				c.Best = false
				cs = append(cs, c)
			}
		}
	}
	return ok, hideWhy, hwnd, orgX, orgY, orgW, orgH, champ, cs
}

func augClickTargets() (active bool, rects [][4]int, ids []string, slots []int) {
	augState.Lock()
	defer augState.Unlock()
	active = augState.Active && (augState.Source == "auto" || augState.Source == "f8")
	for _, c := range augState.Choices {
		rects = append(rects, [4]int{augState.orgX + c.CardL, augState.orgY + c.CardT, augState.orgX + c.CardR, augState.orgY + c.CardB})
		ids = append(ids, c.ID)
		slots = append(slots, c.Slot)
	}
	return active, rects, ids, slots
}

func augCurrentGen() int {
	augState.Lock()
	defer augState.Unlock()
	return augState.gen
}

func augIsActive() bool {
	augState.Lock()
	defer augState.Unlock()
	return augState.Active
}

// ---------- 运行期覆层热键状态、轻反馈与观测健康 ----------

var overlayUserHidden atomic.Bool

// toggleOverlayHidden 翻转 F9 一键临时隐藏左侧覆层状态(仅运行期有效, 不落盘), 返回切换后是否隐藏。
func toggleOverlayHidden() bool {
	for {
		old := overlayUserHidden.Load()
		if overlayUserHidden.CompareAndSwap(old, !old) {
			return !old
		}
	}
}

func isOverlayUserHidden() bool { return overlayUserHidden.Load() }

var augToast struct {
	sync.Mutex
	msg   string
	until time.Time
}

func setAugHotkeyToast(msg string, dur time.Duration) {
	if dur <= 0 {
		dur = 2 * time.Second
	}
	augToast.Lock()
	augToast.msg, augToast.until = msg, time.Now().Add(dur)
	augToast.Unlock()
}

// augHotkeyToast 返回当前有效的无焦点热键轻反馈文案(超时自动失效)。
func augHotkeyToast() (string, bool) {
	return augHotkeyToastAt(time.Now())
}

func augHotkeyToastAt(now time.Time) (string, bool) {
	augToast.Lock()
	defer augToast.Unlock()
	if augToast.msg == "" || now.After(augToast.until) {
		return "", false
	}
	return augToast.msg, true
}

func formatF8Toast(ok bool, note string) string {
	if ok {
		return "F8: 识别成功"
	}
	switch {
	case strings.Contains(note, "黑屏"):
		return "F8: 黑屏请改无边框"
	case note != "":
		return "F8: " + note
	default:
		return "F8: 未检测到三选一"
	}
}

type augHealthSnapshot struct {
	LastScanMs  int64
	TotalScans  int
	OfferHits   int
	BlackFrames int
}

var augHealth struct {
	sync.Mutex
	lastScanMs  int64
	totalScans  int
	offerHits   int
	blackFrames int
}

func augHealthNoteScan(ms int64, isBlack bool) {
	augHealth.Lock()
	augHealth.lastScanMs = ms
	augHealth.totalScans++
	if isBlack {
		augHealth.blackFrames++
	}
	augHealth.Unlock()
}

func augHealthNoteOffer() {
	augHealth.Lock()
	augHealth.offerHits++
	augHealth.Unlock()
}

func augHealthSnap() augHealthSnapshot {
	augHealth.Lock()
	defer augHealth.Unlock()
	return augHealthSnapshot{
		LastScanMs:  augHealth.lastScanMs,
		TotalScans:  augHealth.totalScans,
		OfferHits:   augHealth.offerHits,
		BlackFrames: augHealth.blackFrames,
	}
}

// ---------- 全局热键 F8 / F9 ----------

func augHotkeyLoop() {
	const (
		vkF8        = 0x77
		vkF9        = 0x78
		modNoRepeat = 0x4000
	)
	watchGlobalHotkeys([]hotkeyBinding{
		{
			ID:           1,
			Mod:          modNoRepeat,
			VK:           vkF8,
			OnRegistered: func() { logf("aug: F8 热键已注册") },
			OnFailed:     func() { logf("aug: F8 热键注册失败(可能被别的程序占用)") },
			OnTrigger: func() {
				go func() {
					setAugHotkeyToast("F8: 正在识别...", 2*time.Second)
					ok := augScanOnce(true, "f8")
					setAugHotkeyToast(formatF8Toast(ok, augNote()), 2*time.Second)
				}()
			},
		},
		{
			ID:           2,
			Mod:          modNoRepeat,
			VK:           vkF9,
			OnRegistered: func() { logf("aug: F9 热键已注册(一键显隐左侧覆层)") },
			OnFailed:     func() { logf("aug: F9 热键注册失败(可能被别的程序占用)") },
			OnTrigger: func() {
				if toggleOverlayHidden() {
					logf("aug: F9 已临时隐藏左侧覆层")
					setAugHotkeyToast("F9: 已隐藏左侧出装(再按恢复)", 2*time.Second)
				} else {
					logf("aug: F9 已恢复显示左侧覆层")
					setAugHotkeyToast("F9: 已恢复左侧出装", 2*time.Second)
				}
			},
		},
	})
}

func augHTTPState() map[string]any {
	tmplN, augN := augTemplateCounts()
	augState.Lock()
	out := map[string]any{
		"active": augState.Active, "source": augState.Source, "choices": augState.Choices,
		"at": augState.At.Format("15:04:05"), "note": augState.Note, "scanMs": augState.ScanMs,
		"tmplN": tmplN, "augN": augN, "ocr": ocrStatus(),
	}
	augState.Unlock()
	out["inGame"], out["mode"] = session.AugHTTPState()
	out["geo"] = geo()
	return out
}

func augNote() string {
	augState.Lock()
	defer augState.Unlock()
	return augState.Note
}

func augSetManualOffer(cs []augChoice, champ int) {
	choices := append([]augChoice(nil), cs...)
	augState.Lock()
	defer augState.Unlock()
	augState.gen++
	augState.Active, augState.Source, augState.Choices = true, "manual", choices
	augState.At, augState.Note, augState.champ = time.Now(), "", champ
}

func augClearOffer() {
	augState.Lock()
	defer augState.Unlock()
	augState.gen++
	augState.Active, augState.Choices, augState.Source = false, nil, ""
}

func augSetTestOffer(cs []augChoice, w, h, champ int) {
	choices := append([]augChoice(nil), cs...)
	augState.Lock()
	defer augState.Unlock()
	augState.gen++
	augState.Active, augState.Source, augState.Choices, augState.At = true, "test", choices, time.Now()
	augState.orgX, augState.orgY = 0, 0 // 测试图按主屏左上角对齐(覆盖层调试用)
	augState.orgW, augState.orgH, augState.hwnd, augState.champ = w, h, 0, champ
}

func augTestScan(img *image.RGBA, useOCR bool) (res scanResult, ms int64, busy bool) {
	if !scanBusy.CompareAndSwap(false, true) {
		return res, 0, true
	}
	defer scanBusy.Store(false)
	t0 := time.Now()
	res = scanImage(img, useOCR)
	return res, time.Since(t0).Milliseconds(), false
}
