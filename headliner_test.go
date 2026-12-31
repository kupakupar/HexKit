package main

import (
	"image"
	"image/color"
	"testing"
	"time"
)

func TestMatchHeadliner(t *testing.T) {
	for text, want := range map[string]string{
		"命令行【被黑入的刷新】会改良你的强化符文！": "CommandLine",
		"K/DA集齐所有4张卡片即可获得一个符文！": "KDA",
		"心之钢一些强化符文已被这支乐队给增强了！":  "Heartsteel",
		"咖啡甜心【治疗圣物】获得强化！":       "CafeCuties",
		"真实伤害炒热观众气氛来迎接【锻造器】之雨！": "TrueDamage",
		"五杀乐队强化你的技能！":           "Pentakill",
		"太空律动跳起舞步跃入舞池！":         "Disco",
		"小蜜蜂乐队拿走蜂蜜，躲开蜜蜂！":       "Bees",
		"超级粉丝21级给额外强化符文！":       "Worlds",
		"对敌人造成真实伤害":             "", // 海克斯描述里的「真实伤害」不能当成乐队
		"":                      "",
	} {
		if got := matchHeadliner(text); got != want {
			t.Errorf("%q: 得到 %q, 应为 %q", text, got, want)
		}
	}
}

// 命令行乐队: 第一次刷新从高一档卡池抽, 刷新收益应更大
func TestRerollEVUpPool(t *testing.T) {
	pool := []float64{0.46, 0.47, 0.48, 0.48, 0.49, 0.50, 0.47, 0.46}
	up := []float64{0.52, 0.53, 0.54, 0.51, 0.55, 0.52, 0.53, 0.50}
	vals := []float64{0.50, 0.49, 0.48}
	can := []bool{true, true, true}
	g0 := rerollEV(vals, can, pool, nil)
	g1 := rerollEV(vals, can, pool, up)
	t.Logf("不升档 %v / 升档 %v", g0, g1)
	if g1[2] <= g0[2] || g1[2] < 0.02 {
		t.Errorf("升档时刷最差那张的收益应明显更大: %v vs %v", g1, g0)
	}
}

// 合成出生时的乐队公告(按 UI 配置的位置画字), 走一遍真实 OCR 认出来
func TestHeadlinerOCR(t *testing.T) {
	setDB(recoLoadDB())
	W, H := 2560, 1440
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 30, 40, 55, 255
	}
	draw := func(s string, xs, ys float64, px int) {
		m := rasterText(s, px, true)
		x0, y0 := sbPtTop(W, H, xs, ys)
		for y := 0; y < m.h; y++ {
			for x := 0; x < m.w; x++ {
				if c := m.cov[y*m.w+x]; c > 0 {
					v := uint8(40 + int(c)*215/255)
					img.SetRGBA(int(x0)-m.w/2+x, int(y0)+y, color.RGBA{v, v, v, 255})
				}
			}
		}
	}
	draw("命令行", 792, 272, 44)
	draw("【被黑入的刷新】会改良你的强化符文！", 792, 335, 30)
	session.setForTest(func(s *sessionState) {
		s.gameID, s.gameMode, s.gameTime, s.liveAt, s.inGame = 31337, "KIWI", 5, time.Now(), true
	})
	headlinerObserve(img)
	for i := 0; i < 50 && headlinerNow() == ""; i++ {
		time.Sleep(100 * time.Millisecond)
	}
	if got := headlinerNow(); got != "CommandLine" {
		headliner.Lock()
		busy := headliner.busy
		headliner.Unlock()
		ocr.Lock()
		broken, note := ocr.broken, ocr.note
		ocr.Unlock()
		if busy || broken {
			t.Skip("OCR 太慢/不可用:", note)
		}
		t.Fatalf("应认出命令行, 得到 %q", got)
	}
}

func TestHeadlinerInferAndGameIsolation(t *testing.T) {
	session.setForTest(func(s *sessionState) {
		s.gameID = 61001
	})
	if !headlinerInfer("Pentakill", "单测") || headlinerNow() != "Pentakill" {
		t.Fatalf("应通过反向补认锁定 Pentakill, 得到 %q", headlinerNow())
	}
	// 已有乐队时不允许覆盖
	if headlinerInfer("Heartsteel", "冲突") || headlinerNow() != "Pentakill" {
		t.Fatalf("已有乐队时不应被覆盖, 得到 %q", headlinerNow())
	}
	// 过期 gameID 不得写入
	if headlinerInferForGame(61000, "Worlds", "过期") {
		t.Fatalf("过期 gameID 不应写入")
	}
	// 换局立即清空且允许新局补认
	session.setForTest(func(s *sessionState) {
		s.gameID = 61002
	})
	if got := headlinerNow(); got != "" {
		t.Fatalf("换局后乐队应清空, 得到 %q", got)
	}
	// notePentaOffer 自动反向补认 Pentakill
	img := image.NewRGBA(image.Rect(0, 0, 1920, 1080))
	notePentaOffer(img, [3]int{1, 2, 3}, 0, 0, 0)
	if got := headlinerNow(); got != "Pentakill" {
		t.Fatalf("五杀技能卡应自动补认 Pentakill, 得到 %q", got)
	}
}

func TestMatchHeadlinerTabStrict(t *testing.T) {
	if b, strong := matchHeadlinerTabStrict("命令行 被黑入的刷新"); b != "CommandLine" || !strong {
		t.Errorf("双关键词命中应为强确认: band=%q strong=%v", b, strong)
	}
	if b, strong := matchHeadlinerTabStrict("命令行"); b != "CommandLine" || strong {
		t.Errorf("单关键词不应强确认(需两帧一致): band=%q strong=%v", b, strong)
	}
	if b, strong := matchHeadlinerTabStrict("对敌人造成真实伤害"); b != "" || strong {
		t.Errorf("非乐队文案不应误认: band=%q strong=%v", b, strong)
	}
}

func TestHeadlinerInferFromHeartsteelSticker(t *testing.T) {
	resetStickers := func(game int64) int {
		stickerSeen.Lock()
		defer stickerSeen.Unlock()
		stickerSeen.epoch++
		stickerSeen.game = game
		stickerSeen.found = map[stickerKey]string{}
		stickerSeen.tries = map[stickerKey]int{}
		stickerSeen.votes = map[stickerKey]map[string]int{}
		stickerSeen.seen = map[stickerKey]time.Time{}
		return stickerSeen.epoch
	}

	// 1) 未识别乐队时, 贴纸强确认(含冒号)应反向补认 Heartsteel
	session.setForTest(func(s *sessionState) {
		s.gameID = 62001
	})
	ep := resetStickers(62001)
	if got := recordStickerText(62001, ep, 0, "1001", "瑟提：每级 +30 生命值"); got != "sett" {
		t.Fatalf("贴纸应确认 sett, 得到 %q", got)
	}
	if got := headlinerNow(); got != "Heartsteel" {
		t.Fatalf("心之钢贴纸确认后应反向补认 Heartsteel, 得到 %q", got)
	}

	// 2) 非强确认需要两票才确认并补认
	session.setForTest(func(s *sessionState) {
		s.gameID = 62002
	})
	ep = resetStickers(62002)
	if got := recordStickerText(62002, ep, 1, "1002", "凯隐 5%全能吸血"); got != "" {
		t.Fatalf("非强确认首票不应直接确认, 得到 %q", got)
	}
	if got := headlinerNow(); got != "" {
		t.Fatalf("贴纸未确认前不应提前补认乐队, 得到 %q", got)
	}
	if got := recordStickerText(62002, ep, 1, "1002", "凯隐 5%全能吸血"); got != "kayn" {
		t.Fatalf("第二票应确认 kayn, 得到 %q", got)
	}
	if got := headlinerNow(); got != "Heartsteel" {
		t.Fatalf("第二票确认后应反向补认 Heartsteel, 得到 %q", got)
	}

	// 3) 已有乐队时贴纸确认不得覆盖原乐队, 且跨局过期 gameID 不得污染当前局
	session.setForTest(func(s *sessionState) {
		s.gameID = 62003
	})
	headlinerInfer("CommandLine", "测试已有乐队")
	ep = resetStickers(62003)
	if got := recordStickerText(62003, ep, 0, "1003", "伊泽瑞尔：每级 +4 攻击力"); got != "ezreal" {
		t.Fatalf("贴纸本身应正常确认 ezreal, 得到 %q", got)
	}
	if got := headlinerNow(); got != "CommandLine" {
		t.Fatalf("已有乐队 CommandLine 时不得被心之钢贴纸覆盖, 得到 %q", got)
	}

	session.setForTest(func(s *sessionState) {
		s.gameID = 62004
	})
	ep = resetStickers(62003) // 模拟旧局残留状态
	_ = recordStickerText(62003, ep, 0, "1004", "永恩：+40% 攻速")
	if got := headlinerNow(); got != "" {
		t.Fatalf("过期 gameID 的贴纸不得污染新局乐队, 得到 %q", got)
	}
}
