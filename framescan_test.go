package main

import (
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestFrameScan 把一段实战视频逐帧(ffmpeg 抽出的 jpg)喂给真实的识别流程, 不碰屏幕:
// 三选一金边门控 → 名字识别(和局内一样先按卡位、再整块兜底) → 卡框/刷新按钮; 开局一段顺便认乐队公告。
// 结果写成一行一帧的报告(HEXKIT_FRAMES_OUT, 默认 frames 目录下 scan.txt), 用来找 4.0 实战里哪一步出错。
// HEXKIT_FRAMES=<目录> [HEXKIT_FRAMES_CHAMP=英雄id] [HEXKIT_FRAMES_FROM=帧号 HEXKIT_FRAMES_TO=帧号] go test -run TestFrameScan
func TestFrameScan(t *testing.T) {
	dir := os.Getenv("HEXKIT_FRAMES")
	if dir == "" {
		t.Skip("设 HEXKIT_FRAMES=帧目录")
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.jpg"))
	sort.Strings(files)
	from, _ := strconv.Atoi(os.Getenv("HEXKIT_FRAMES_FROM"))
	to, _ := strconv.Atoi(os.Getenv("HEXKIT_FRAMES_TO"))
	recoInit()
	loadAugTemplates()
	champ, _ := strconv.Atoi(os.Getenv("HEXKIT_FRAMES_CHAMP"))
	session.setForTest(func(s *sessionState) {
		s.myChamp, s.gameMode = champ, "KIWI"
	})
	outPath := os.Getenv("HEXKIT_FRAMES_OUT")
	if outPath == "" {
		outPath = filepath.Join(dir, "scan.txt")
	}
	var out strings.Builder
	nOffer, nOK := 0, 0
	for i, f := range files {
		k := i + 1
		if (from > 0 && k < from) || (to > 0 && k > to) {
			continue
		}
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		im, err := jpeg.Decode(fh)
		fh.Close()
		if err != nil {
			continue
		}
		img := image.NewRGBA(im.Bounds())
		draw.Draw(img, img.Bounds(), im, im.Bounds().Min, draw.Src)
		gate := cardFramesAt(img)
		line := fmt.Sprintf("%s gate=%d", filepath.Base(f), gate)
		// 开局 150 帧(1 帧/秒时约 2.5 分钟)里每 3 帧认一次乐队公告
		if k <= 150 && k%3 == 0 {
			W, H := img.Rect.Dx(), img.Rect.Dy()
			x0, y0 := sbPtTop(W, H, 431, 90)
			x1, y1 := sbPtTop(W, H, 1151, 413)
			rc := image.Rect(int(x0), int(y0), int(x1), int(y1)).Intersect(img.Rect)
			if words, err := ocrImage(cropScale(img, rc, 1)); err == nil && len(words) > 0 {
				var sb strings.Builder
				l := -1
				for _, w := range words {
					if w.L != l && l >= 0 {
						sb.WriteString(" ")
					}
					l = w.L
					sb.WriteString(w.T)
				}
				if band := matchHeadliner(sb.String()); band != "" {
					line += " band=" + band
				} else if txt := trimRunes(sb.String(), 30); strings.ContainsAny(txt, "乐队强化刷新贴纸血包蜜蜂舞池锻造") {
					line += " bandtxt=" + txt
				}
			}
		}
		if gate >= 2 || os.Getenv("HEXKIT_FRAMES_ALL") != "" { // ALL: 门控没过的帧也识别(查门控漏掉的三选一)
			if gate >= 2 {
				nOffer++
			}
			t0 := time.Now()
			res, _ := scanImageFull(img, true, true)
			ms := time.Since(t0).Milliseconds()
			if res.ok {
				nOK++
				if gate < 2 {
					line += " GATE-MISS"
				}
				var cs []string
				for _, c := range res.choices {
					st := ""
					if c.Sticker != "" {
						st = " 贴纸" + c.Sticker
					}
					cs = append(cs, fmt.Sprintf("%d:%s(%s %.2f re%d L%d-R%d T%d-B%d%s)", c.Slot, c.Name, c.By, c.Score, c.Reroll, c.CardL, c.CardR, c.CardT, c.CardB, st))
				}
				line += fmt.Sprintf(" OK %dms %s", ms, strings.Join(cs, " | "))
			} else if gate >= 2 || res.near {
				line += fmt.Sprintf(" FAIL %dms near=%v %s %v", ms, res.near, res.reason, res.ocrText)
			}
		}
		out.WriteString(line + "\n")
	}
	if err := os.WriteFile(outPath, []byte(out.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("帧 %d, 门控认为有三选一 %d, 认出 %d; 报告 %s", len(files), nOffer, nOK, outPath)
}
