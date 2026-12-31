package main

import (
	"image"
	"image/color"
	"math"
	"testing"
	"time"
)

// synthDeadFrame 构造阵亡灰屏背景 + 左上角暗色死亡回顾面板(底边在 panelBotFrac*H)。
func synthDeadFrame(W, H int, panelBotFrac float64, withPanel bool, darkWorld bool) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	bg := color.RGBA{112, 114, 116, 255} // 阵亡灰屏世界
	if darkWorld {
		bg = color.RGBA{22, 23, 24, 255}
	}
	for y := 0; y < H; y++ {
		for x := 0; x < W; x++ {
			img.SetRGBA(x, y, bg)
		}
	}
	if !withPanel {
		return img
	}
	fh := float64(H)
	x0, x1 := int(0.008*fh), int(0.24*fh)
	y0, y1 := int(0.05*fh), int(panelBotFrac*fh)
	for y := y0; y <= y1 && y < H; y++ {
		for x := x0; x <= x1 && x < W; x++ {
			img.SetRGBA(x, y, color.RGBA{16, 22, 30, 255})
		}
	}
	// 画伤害条(红/蓝彩色条)和亮白标题文字像素, 按画面高度缩放模拟真实死亡回顾面板内容
	barH := max(4, int(0.006*fh))
	for row := 0; row < 4; row++ {
		ry := y0 + int((0.04+float64(row)*0.045)*fh)
		if ry+barH+2 >= y1 {
			break
		}
		for y := ry; y < ry+barH; y++ {
			for x := x0 + int(0.03*fh); x < x0+int(0.14*fh); x++ {
				img.SetRGBA(x, y, color.RGBA{215, 70, 55, 255})
			}
			for x := x0 + int(0.14*fh); x < x0+int(0.19*fh); x++ {
				img.SetRGBA(x, y, color.RGBA{230, 230, 230, 255})
			}
		}
	}
	// 底边金棕色框线
	if y1 >= 0 && y1 < H {
		for x := x0; x <= x1 && x < W; x++ {
			img.SetRGBA(x, y1, color.RGBA{150, 120, 62, 255})
		}
	}
	return img
}

func TestDetectDeathRecapBottom(t *testing.T) {
	for _, res := range [][2]int{{1920, 1080}, {2560, 1440}} {
		W, H := res[0], res[1]
		// 1~2 伤害来源: 面板底边 0.27H → 应释放到约 0.29H
		got, ok := detectDeathRecapBottom(synthDeadFrame(W, H, 0.27, true, false))
		if !ok || math.Abs(got-0.29) > 0.025 {
			t.Errorf("%dx%d 短面板(0.27H): got=%.3f ok=%v, 期望约 0.29", W, H, got, ok)
		}
		// 4 伤害来源: 面板底边 0.37H → 约 0.39H
		got, ok = detectDeathRecapBottom(synthDeadFrame(W, H, 0.37, true, false))
		if !ok || math.Abs(got-0.39) > 0.025 {
			t.Errorf("%dx%d 中面板(0.37H): got=%.3f ok=%v, 期望约 0.39", W, H, got, ok)
		}
		// 6 伤害来源满高: 面板底边 0.45H → 封顶 0.47H
		got, ok = detectDeathRecapBottom(synthDeadFrame(W, H, 0.45, true, false))
		if !ok || got < 0.46 || got > deathRecapMaxTopY {
			t.Errorf("%dx%d 满面板(0.45H): got=%.3f ok=%v, 期望 0.47", W, H, got, ok)
		}
		// 画面下方同样极暗时必须保守回退 0.47H, 绝不低估
		got, _ = detectDeathRecapBottom(synthDeadFrame(W, H, 0.28, true, true))
		if got != deathRecapMaxTopY {
			t.Errorf("%dx%d 下方暗地形应保守返回 0.47, 得到 %.3f", W, H, got)
		}
		// 无面板灰屏 / 纯黑屏: 返回 false + 0.47H
		if got, ok := detectDeathRecapBottom(synthDeadFrame(W, H, 0, false, false)); ok || got != deathRecapMaxTopY {
			t.Errorf("%dx%d 无面板应返回 (0.47, false), 得到 (%.3f, %v)", W, H, got, ok)
		}
		if got, ok := detectDeathRecapBottom(synthDeadFrame(W, H, 0, false, true)); ok || got != deathRecapMaxTopY {
			t.Errorf("%dx%d 纯黑屏应返回 (0.47, false), 得到 (%.3f, %v)", W, H, got, ok)
		}
	}
}

func TestDeathRecapHysteresisAndIsolation(t *testing.T) {
	shortImg := synthDeadFrame(1920, 1080, 0.28, true, false)
	tallImg := synthDeadFrame(1920, 1080, 0.40, true, false)
	now := time.Now()

	// 先清空状态
	deathRecapUpdate(5001, false, nil, now)
	if y := deathRecapTopY(5001); y != deathRecapMaxTopY {
		t.Fatalf("初始应为 0.47, 得到 %.3f", y)
	}

	// 向上收回空间(0.47 -> ~0.30): 第 1 帧不立即上移(滞回防抖)
	deathRecapUpdate(5001, true, shortImg, now)
	if y := deathRecapTopY(5001); y != deathRecapMaxTopY {
		t.Fatalf("第 1 帧不应立即上移, 得到 %.3f", y)
	}
	// 第 2 帧一致后才上移
	deathRecapUpdate(5001, true, shortImg, now.Add(500*time.Millisecond))
	yUp := deathRecapTopY(5001)
	if yUp >= 0.34 || yUp < deathRecapMinTopY {
		t.Fatalf("连续 2 帧一致后应上移至约 0.30, 得到 %.3f", yUp)
	}

	// 面板突然变高(0.30 -> ~0.42): 必须第 1 帧立即下移避让
	deathRecapUpdate(5001, true, tallImg, now.Add(time.Second))
	if yDown := deathRecapTopY(5001); yDown < 0.40 {
		t.Fatalf("面板增高应立即下移避让, 得到 %.3f", yDown)
	}

	// 换局隔离: 查询另一局应回退 0.47
	if yOther := deathRecapTopY(5002); yOther != deathRecapMaxTopY {
		t.Fatalf("换局应回退 0.47, 得到 %.3f", yOther)
	}

	// 复活后重置
	deathRecapUpdate(5001, false, nil, now.Add(2*time.Second))
	if yAlive := deathRecapTopY(5001); yAlive != deathRecapMaxTopY {
		t.Fatalf("复活后应重置 0.47, 得到 %.3f", yAlive)
	}
	if samples, hits := deathRecapHealth(); samples != 3 || hits != 3 {
		t.Errorf("健康计数异常: samples=%d hits=%d", samples, hits)
	}
}
