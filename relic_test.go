package main

import (
	"image"
	"image/color"
	"math"
	"os"
	"testing"
	"time"
)

// TestRelicSynthetic 合成的小地图: 1:45 两个血包出现 → 学到位置; 一个被吃 → 计时; 另一个被英雄图标挡一下 → 不计时/取消
func TestRelicSynthetic(t *testing.T) {
	t.Setenv("HEXKIT_DATADIR", t.TempDir())
	W, H := 1600, 900
	bg := color.RGBA{38, 44, 52, 255}
	lane := color.RGBA{70, 78, 86, 255}
	// 右下角小地图里: 近中间一对(1:45) + 远的一对(2:30), 都关于小地图中心(在角落 45° 对角线上)对称 —— 和 2560x1440 实战截图里嚎哭深渊的位置关系一样
	relics := [][2]int{{1495, 765}, {1465, 795}, {1516, 744}, {1444, 816}} // 半距/中心到角: 近中间 0.18、远的 0.43(同实战比例)
	inner := false                                                         // 远的一对(2:30)出现了没有
	frame := func(gt float64, show [2]bool, occl [2]bool, champ [2]int) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, W, H))
		for y := 0; y < H; y++ {
			for x := 0; x < W; x++ {
				c := bg
				if y < H*6/10 { // 世界画面要有颜色(不是阵亡灰屏)
					c = color.RGBA{90, 120, 60, 255}
				}
				if x > W-320 && y > H-320 && math.Abs(float64((x-(W-320))-(H-y))) < 40 {
					c = lane
				}
				img.SetRGBA(x, y, c)
			}
		}
		disc := func(cx, cy, r int, c color.RGBA) {
			for y := cy - r; y <= cy+r; y++ {
				for x := cx - r; x <= cx+r; x++ {
					if (x-cx)*(x-cx)+(y-cy)*(y-cy) <= r*r {
						img.SetRGBA(x, y, c)
					}
				}
			}
		}
		for k, p := range relics {
			if k >= 2 && !inner {
				continue
			}
			if (k < 2 && show[k]) || k >= 2 { // 绿色十字
				for d := -6; d <= 6; d++ {
					for w := -2; w <= 2; w++ {
						img.SetRGBA(p[0]+d, p[1]+w, color.RGBA{120, 200, 70, 255})
						img.SetRGBA(p[0]+w, p[1]+d, color.RGBA{120, 200, 70, 255})
					}
				}
			}
			if k < 2 && occl[k] {
				disc(p[0], p[1], 11, color.RGBA{60, 120, 220, 255})
			}
		}
		if champ[0] > 0 { // 移动的英雄图标
			disc(champ[0], champ[1], 10, color.RGBA{220, 60, 60, 255})
		}
		return img
	}
	session.setForTest(func(st *sessionState) {
		st.gameID, st.gameMode, st.mapNumber, st.inGame = 777, "KIWI", 12, true
	})
	step := func(gt float64, show, occl [2]bool) {
		session.setForTest(func(st *sessionState) {
			st.gameTime, st.liveAt = gt, time.Now()
		})
		champ := [2]int{1300 + int(gt*7)%100, 640 + int(gt*5)%100} // 不经过血包(近中间那对在 1465,795 附近)
		relicObserve(frame(gt, show, occl, champ), false)
	}
	both, none := [2]bool{true, true}, [2]bool{}
	for gt := 95.0; gt < 105; gt += 0.5 {
		step(gt, none, none)
	}
	for gt := 105.0; gt <= 118; gt += 0.5 {
		step(gt, both, none)
	}
	spots := relicSpotsSnapshot()
	n := len(spots)
	if n != 4 {
		t.Fatalf("应学到近中间 2 个并推出远的 2 个, 得到 %d", n)
	}
	for _, s := range spots {
		t.Logf("学到 (%d,%d) r=%d FP=%.0f FA=%.0f", s.X, s.Y, s.R, s.FP, s.FA)
	}
	// 第一个被吃; 第二个被英雄图标挡 1 秒
	for gt := 118.5; gt <= 125; gt += 0.5 {
		step(gt, [2]bool{false, true}, [2]bool{false, gt >= 120 && gt < 121})
	}
	labels, _, _ := relicLabels()
	if len(labels) != 3 { // 被吃的 1 个 + 远的一对 2 个首次刷新倒计时
		t.Fatalf("应有 3 个倒计时, 得到 %v", labels)
	}
	okPos := false
	for _, l := range labels {
		okPos = okPos || (l.x >= 1485 && l.x <= 1505 && l.text != "")
	}
	if !okPos {
		t.Errorf("被吃那个的倒计时位置不对: %v", labels)
	}
	t.Logf("倒计时 %v", labels)
	// 第二个被挡 3 秒(像被吃) → 计时; 挡开后又看到 → 取消
	for gt := 125.5; gt <= 129; gt += 0.5 {
		step(gt, [2]bool{false, true}, [2]bool{false, true})
	}
	if l, _, _ := relicLabels(); len(l) != 4 {
		t.Fatalf("被挡 3 秒应先算被吃: %v", l)
	}
	for gt := 129.5; gt <= 131; gt += 0.5 {
		step(gt, [2]bool{false, true}, none)
	}
	if l, _, _ := relicLabels(); len(l) != 3 {
		t.Errorf("挡开后又看到, 应取消计时: %v", l)
	}
	// 嚎哭深渊: 近中间一对按几何认出、远的一对按比例推出, 两批中点一致 → 已存盘; 2:30 远的一对出现时再核对
	if _, err := os.Stat(relicFile()); err != nil {
		t.Errorf("认出一对并推出另一对后应已存盘: %v", err)
	}
	for gt := 131.5; gt < 150; gt += 0.5 {
		step(gt, [2]bool{false, true}, none)
	}
	inner = true
	for gt := 150.0; gt <= 163; gt += 0.5 {
		step(gt, [2]bool{false, true}, none)
	}
	if _, err := os.Stat(relicFile()); err != nil {
		t.Fatalf("两批对得上应存盘: %v", err)
	}
	// 新的一局: 存下来的位置直接可用, 开局就显示首次刷新倒计时(近中间 1:25, 远的 2:10)
	session.setForTest(func(st *sessionState) {
		st.gameID = 778
	})
	inner = false
	step(20, none, none)
	l, _, _ := relicLabels()
	n1, n2 := 0, 0
	for _, x := range l {
		switch x.text {
		case "1:25":
			n1++
		case "2:10":
			n2++
		}
	}
	if n1 != 2 || n2 != 2 {
		t.Errorf("新一局开局应显示 2 个 1:25 + 2 个 2:10: %v", l)
	}
}

// 实战情况(10-17): 2:30 那批学到的是远的一对 → 按几何认出, 并按比例推出近中间一对(1:45)
func TestRelicGeometryReal(t *testing.T) {
	t.Setenv("HEXKIT_DATADIR", t.TempDir())
	W, H := 2560, 1440
	outer := [][2]int{{2449, 1231}, {2350, 1328}} // 2026-10-17 实战截图量得
	frame := func(show bool) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, W, H))
		for y := 0; y < H; y++ {
			for x := 0; x < W; x++ {
				c := color.RGBA{38, 44, 52, 255}
				if y < H*6/10 {
					c = color.RGBA{90, 120, 60, 255}
				}
				img.SetRGBA(x, y, c)
			}
		}
		if show {
			for _, p := range outer {
				for d := -4; d <= 4; d++ {
					for w := -1; w <= 1; w++ {
						img.SetRGBA(p[0]+d, p[1]+w, color.RGBA{120, 200, 70, 255})
						img.SetRGBA(p[0]+w, p[1]+d, color.RGBA{120, 200, 70, 255})
					}
				}
			}
		}
		return img
	}
	session.setForTest(func(st *sessionState) {
		st.gameID, st.gameMode, st.mapNumber, st.inGame = 9001, "KIWI", 12, true
	})
	step := func(gt float64, show bool) {
		session.setForTest(func(st *sessionState) {
			st.gameTime, st.liveAt = gt, time.Now()
		})
		relicObserve(frame(show), false)
	}
	for gt := 95.0; gt <= 118; gt += 0.5 { // 1:45 那批一直被挡(看不到) → 学不到
		step(gt, false)
	}
	for gt := 140.0; gt < 150; gt += 0.5 {
		step(gt, false)
	}
	for gt := 150.0; gt <= 163; gt += 0.5 { // 2:30 后看到的是远的那对
		step(gt, true)
	}
	spots := relicSpotsSnapshot()
	n105, n150 := 0, 0
	for _, s := range spots {
		switch s.Spawn {
		case 105:
			n105++
			if !((abs(s.X-2418) <= 3 && abs(s.Y-1258) <= 3) || (abs(s.X-2378) <= 3 && abs(s.Y-1298) <= 3)) {
				t.Errorf("推出的近中间位置不对: (%d,%d)", s.X, s.Y)
			}
		case 150:
			n150++
		}
	}
	if n105 != 2 || n150 != 2 {
		t.Fatalf("应认出远的一对并推出近中间一对: 1:45 %d 2:30 %d", n105, n150)
	}
}

// 用户存下的位置(远的一对, 2:30): 读出来时按几何核对并补出近中间一对(1:45)
func TestRelicNormalize(t *testing.T) {
	got := relicNormalize([]*relicSpot{{X: 2351, Y: 1327, R: 4, Spawn: 150, FP: 26, FA: 2}, {X: 2451, Y: 1233, R: 3, Spawn: 150, FP: 54, FA: 1}}, 2560, 12)
	n := map[float64]int{}
	for _, s := range got {
		n[s.Spawn]++
		if (s.X == 2351 || s.X == 2451) && s.Spawn != 150 {
			t.Errorf("远的一对应是 2:30: %+v", *s)
		}
	}
	if n[105] != 2 || n[150] != 2 {
		t.Fatalf("应保持 2:30 并补出 1:45 的一对: %v", n)
	}
}

func TestRelicMinimapOnLeft(t *testing.T) {
	setRelicSpotsForTest(7101, 12, 1920, 1080, relicFallbackSpots(1920, 1080, false))
	if relicMinimapOnLeft() {
		t.Fatalf("右下角血包不应判为左手小地图")
	}
	setRelicSpotsForTest(7102, 12, 1920, 1080, relicFallbackSpots(1920, 1080, true))
	if !relicMinimapOnLeft() {
		t.Fatalf("左下角血包应判为左手小地图")
	}
	setRelicSpotsForTest(7103, 12, 1920, 1080, nil)
	if relicMinimapOnLeft() {
		t.Fatalf("空点位应默认返回 false")
	}
}

func TestRelicFromTabFallbackAndPersistGuard(t *testing.T) {
	t.Setenv("HEXKIT_DATADIR", t.TempDir())
	W, H := 1920, 1080
	img := image.NewRGBA(image.Rect(0, 0, W, H))
	for y := 0; y < H; y++ {
		for x := 0; x < W; x++ {
			img.SetRGBA(x, y, color.RGBA{90, 115, 70, 255}) // 非灰屏
		}
	}
	session.setForTest(func(st *sessionState) {
		st.gameID, st.gameMode, st.mapNumber, st.inGame = 7201, "KIWI", 12, true
		st.gameTime, st.liveAt = 160, time.Now()
	})
	setRelicSpotsForTest(0, 0, 0, 0, nil)

	// 若某格读不出(-1), 不生成兜底点位
	badCells := []relicCell{{avail: true, secs: -1}, {avail: false, secs: -1}, {avail: false, secs: 40}, {avail: true, secs: -1}}
	relicFromTab(7201, img, badCells, 160)
	if n := len(relicSpotsSnapshot()); n != 0 {
		t.Fatalf("计时不完整时不应生成兜底点位, 得到 %d", n)
	}

	// 4 格清晰计时: 生成低置信兜底点位, 并且能输出倒计时且绝不写盘
	goodCells := []relicCell{{avail: true, secs: -1}, {avail: false, secs: 45}, {avail: false, secs: 70}, {avail: true, secs: -1}}
	relicFromTab(7201, img, goodCells, 160)
	spots := relicSpotsSnapshot()
	if len(spots) != 4 {
		t.Fatalf("应生成 4 个兜底点位, 得到 %d", len(spots))
	}
	for _, sp := range spots {
		if !sp.fallback {
			t.Errorf("兜底点位应标记 fallback=true: %+v", sp)
		}
	}
	if _, err := os.Stat(relicFile()); err == nil {
		t.Fatalf("低置信兜底点位绝不能落盘到 relic_spots.json")
	}
	// 后续 relicObserve 帧不应清掉兜底点位刚校准出的倒计时
	relicObserve(img, false)
	labels, _, _ := relicLabels()
	if len(labels) != 2 {
		t.Fatalf("relicObserve 后应保留 2 个 Tab 校准出的兜底倒计时, 得到 %v", labels)
	}
}
