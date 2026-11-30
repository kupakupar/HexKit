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
