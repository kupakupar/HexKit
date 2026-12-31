package main

import (
	"image"
	"image/png"
	"os"
	"testing"
	"time"
)

// TestPanelRenderTime 选人面板画一次要多久(换英雄时界面线程会卡多久)
func TestPanelRenderTime(t *testing.T) {
	setDB(recoLoadDB())
	session.setForTest(func(st *sessionState) {
		st.phase, st.myChamp, st.gameMode, st.queueID = "ChampSelect", 245, "KIWI", 3270
		st.bench, st.benchOn = []benchChamp{{ID: 777}, {ID: 157}, {ID: 103}, {ID: 222}}, true
	})
	for _, champ := range []int{245, 777, 157} {
		session.setForTest(func(st *sessionState) {
			st.myChamp = champ
		})
		s := takePanelSnap()
		t0 := time.Now()
		cv, hits := drawPanel(s, 1.5, "", false, "")
		t.Logf("英雄 %d: 画面板 %v (%dx%d, %d 个可点区域)", champ, time.Since(t0).Round(time.Millisecond), cv.w, cv.h, len(hits))
		if out := os.Getenv("HEXKIT_PANEL_OUT"); out != "" && champ == 245 { // 存一张看样子(背景铺深色)
			time.Sleep(1500 * time.Millisecond) // 等图标下载
			cv, _ = drawPanel(takePanelSnap(), 1.5, "", false, "")
			img := image.NewRGBA(image.Rect(0, 0, cv.w, cv.h))
			for i := 0; i < cv.w*cv.h; i++ {
				a := cv.px[i*4+3]
				for k := 0; k < 3; k++ {
					bg := float32([3]float32{0.05, 0.07, 0.10}[k])
					img.Pix[i*4+k] = uint8(min(255, max(0, (cv.px[i*4+k]+bg*(1-a))*255)))
				}
				img.Pix[i*4+3] = 255
			}
			f, _ := os.Create(out)
			_ = png.Encode(f, img)
			f.Close()
		}
	}
}

// TestPanelTabsRenderTime 验证三页签(选人/图鉴速查/复盘诊断)与快捷设置抽屉的渲染耗时
func TestPanelTabsRenderTime(t *testing.T) {
	setDB(recoLoadDB())
	session.setForTest(func(st *sessionState) {
		st.phase, st.myChamp, st.gameMode, st.queueID = "ChampSelect", 245, "KIWI", 3270
		st.bench, st.benchOn = []benchChamp{{ID: 777}, {ID: 157}, {ID: 103}, {ID: 222}}, true
	})
	defer func() {
		panel.tab, panel.scrollY, panel.settingsOpen, panel.compareVariants = panelTabSelect, 0, false, false
		panelBrowse.mode, panelBrowse.selectedChamp, panelBrowse.selectedAug = 0, 0, ""
	}()
	cases := []struct {
		name  string
		setup func()
	}{
		{"选人页+对比", func() { panel.tab, panel.settingsOpen, panel.compareVariants = panelTabSelect, false, true }},
		{"图鉴-英雄列表", func() { panel.tab, panel.settingsOpen, panelBrowse.mode, panelBrowse.selectedChamp = panelTabBrowse, false, 0, 0 }},
		{"图鉴-海克斯列表", func() { panel.tab, panel.settingsOpen, panelBrowse.mode, panelBrowse.selectedAug = panelTabBrowse, false, 1, "" }},
		{"复盘诊断页", func() { panel.tab, panel.settingsOpen = panelTabReview, false }},
		{"快捷设置抽屉", func() { panel.settingsOpen = true }},
	}
	for _, tc := range cases {
		panel.scrollY = 0
		tc.setup()
		t0 := time.Now()
		cv, hits := drawPanel(takePanelSnap(), 1.5, "", false, "")
		elapsed := time.Since(t0)
		t.Logf("%s: %v (%dx%d, %d 热点, maxScroll=%d)", tc.name, elapsed.Round(time.Millisecond), cv.w, cv.h, len(hits), panel.maxScroll)
		if cv == nil || cv.w <= 0 || cv.h <= 0 {
			t.Fatalf("%s 渲染为空", tc.name)
		}
	}
}
