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

// TestScanSpeed 识别一张实战截图要多久、调了几次 OCR(设 HEXKIT_CAPS=截图目录)
func TestScanSpeed(t *testing.T) {
	dir := os.Getenv("HEXKIT_CAPS")
	if dir == "" {
		t.Skip("设 HEXKIT_CAPS")
	}
	recoInit()
	loadAugTemplates()
	files, _ := filepath.Glob(filepath.Join(dir, "*_offer.jpg"))
	if len(files) > 6 {
		files = files[len(files)-6:]
	}
	if _, err := ocrImage(image.NewRGBA(image.Rect(0, 0, 64, 32))); err != nil { // 预热 OCR 进程
		t.Logf("预热: %v", err)
	}
	for _, f := range files {
		fh, _ := os.Open(f)
		im, err := jpeg.Decode(fh)
		fh.Close()
		if err != nil {
			continue
		}
		img := image.NewRGBA(im.Bounds())
		draw.Draw(img, img.Bounds(), im, im.Bounds().Min, draw.Src)
		for round := 0; round < 2; round++ { // 第二轮 = 同一画面再扫一次(三选一停在屏幕上时的常态)
			c0 := ocrCalls.Load()
			t0 := time.Now()
			res, _ := scanImageFull(img, true, false)
			t.Logf("%s 第%d次: %v, OCR %d 次, 认出 %d 张 %s", filepath.Base(f), round+1, time.Since(t0).Round(time.Millisecond), ocrCalls.Load()-c0, len(res.choices), res.reason)
		}
	}
}
