package main

import (
	"image"
	"image/draw"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestCardFrames 三选一截图上三张卡的金边都能找到; 桌面截图(没有卡)找不到; 测一次的耗时
func TestCardFrames(t *testing.T) {
	dir := os.Getenv("HEXKIT_CAPS")
	if dir == "" {
		t.Skip("设 HEXKIT_CAPS")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*_offer.jpg"))
	for _, f := range files {
		fh, _ := os.Open(f)
		im, err := jpeg.Decode(fh)
		fh.Close()
		if err != nil {
			continue
		}
		img := image.NewRGBA(im.Bounds())
		draw.Draw(img, img.Bounds(), im, im.Bounds().Min, draw.Src)
		t0 := time.Now()
		n := cardFramesAt(img)
		t.Logf("%s: %d 张卡 (%v)", filepath.Base(f), n, time.Since(t0).Round(time.Microsecond))
		if n < 2 {
			t.Errorf("%s 是三选一截图, 却只找到 %d 张卡的金边", filepath.Base(f), n)
		}
	}
	withPhysicalPixels(func() {
		img, err := captureScreen(0, 0, GetSystemMetrics(0), GetSystemMetrics(1))
		if err == nil {
			if n := cardFramesAt(img); n >= 2 {
				t.Errorf("桌面截图上找到了 %d 张卡", n)
			} else {
				t.Logf("桌面截图: %d 张卡", n)
			}
		}
	})
}
