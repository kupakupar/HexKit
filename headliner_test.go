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
