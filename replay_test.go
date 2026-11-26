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

// TestOverlayReplay 把一段录像(连续帧, ffmpeg 抽的 jpg)按局内真实流程回放, 不碰屏幕:
// 每帧走 augProcessShot(识别 → 卡位跟踪 → 状态), 连续两次读不到就收起(同 augWatchLoop), 再画标注合成到帧上存 jpg;
// 同时记每帧每张卡的标注位置和标签, 统计相邻帧的位移/标签变化(用户反馈「选择框一直跳、位置对不准」时用它看)。
// HEXKIT_REPLAY=<帧目录> HEXKIT_REPLAY_OUT=<输出目录> HEXKIT_REPLAY_CHAMP=<英雄id> [HEXKIT_REPLAY_DEAD=1] go test -run TestOverlayReplay
// HEXKIT_REPLAY_REALTIME=1: 按录像时间实时回放(帧率 HEXKIT_REPLAY_FPS, 默认 5), 像实机一样每次扫描完等 600ms 再取「现在」那一帧,
// 卡位记忆(2.5 秒)等按真实时间算的逻辑才和实机一致; 不加时逐帧连续跑(比实机密, 时间也被压缩)
func TestOverlayReplay(t *testing.T) {
	dir := os.Getenv("HEXKIT_REPLAY")
	if dir == "" {
		t.Skip("设 HEXKIT_REPLAY=帧目录")
	}
	out := os.Getenv("HEXKIT_REPLAY_OUT")
	if out == "" {
		out = filepath.Join(t.TempDir(), "replay")
	}
	_ = os.MkdirAll(out, 0o755)
	files, _ := filepath.Glob(filepath.Join(dir, "*.jpg"))
	sort.Strings(files)
	recoInit()
	loadAugTemplates()
	champ, _ := strconv.Atoi(os.Getenv("HEXKIT_REPLAY_CHAMP"))
	reco.Lock()
	reco.myChamp, reco.gameMode, reco.inGame, reco.gameID = champ, "KIWI", true, 777
	reco.liveOK, reco.liveAt, reco.myItemsOK, reco.myLevel = true, time.Now(), true, 11
	reco.myDead = os.Getenv("HEXKIT_REPLAY_DEAD") != ""
	reco.Unlock()
	*flagDev = false
	type box struct{ l, t, r, b int }
	var report strings.Builder
	prev := map[int]box{}
	prevLabel := map[int]string{}
	miss, nJump, nRelabel, nShown := 0, 0, 0, 0
	realtime := os.Getenv("HEXKIT_REPLAY_REALTIME") != ""
	fps := 5.0
	if v, err := strconv.ParseFloat(os.Getenv("HEXKIT_REPLAY_FPS"), 64); err == nil && v > 0 {
		fps = v
	}
	start := time.Now()
	for i := 0; i < len(files); i++ {
		if realtime {
			if i = int(time.Since(start).Seconds() * fps); i >= len(files) {
				break
			}
		}
		f := files[i]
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
		reco.Lock()
		reco.liveAt = time.Now()
		reco.Unlock()
		augState.Lock()
		gen := augState.gen
		augState.Unlock()
		scanSkipped.Store(false) // 同 augScanOnce 开头
		ok := augProcessShot(img, "replay", 0, 0, 0, false, "auto", gen, champ, time.Now())
		augState.Lock()
		act := augState.Active
		augState.Unlock()
		switch {
		case ok:
			miss = 0
		case act && !scanSkipped.Load():
			if miss++; miss >= 2 {
				closeOffer()
				miss = 0
			}
		}
		cards, _, _, _, _ := augOverlayCards()
		line := fmt.Sprintf("%s ok=%v", filepath.Base(f), ok)
		cur := map[int]box{}
		changed := len(cards) != len(prev)
		for k, c := range cards {
			slot := (c.l + c.r) / 2 * 3 / img.Bounds().Dx() // 0/1/2: 按卡片中心在左中右
			b := box{c.l, c.t, c.r, c.b}
			cur[slot] = b
			line += fmt.Sprintf(" | %d「%s」%s l%d t%d r%d b%d", k, c.label, map[bool]string{true: "★", false: ""}[c.best], c.l, c.t, c.r, c.b)
			if p, had := prev[slot]; had {
				if d := max(abs(p.l-b.l), abs(p.t-b.t), abs(p.r-b.r), abs(p.b-b.b)); d > 0 {
					nJump++
					changed = true
					line += fmt.Sprintf(" 移动%dpx", d)
				}
				if prevLabel[slot] != c.label {
					nRelabel++
					changed = true
					line += " 标签变了"
				}
			}
			prevLabel[slot] = c.label
		}
		if len(cards) > 0 {
			nShown++
		}
		prev = cur
		report.WriteString(line + "\n")
		tp := time.Now()
		if !realtime || changed { // 实时回放只存有变化的帧(合成 + 存图要几百毫秒, 每帧都存会拖慢扫描节奏)
			outImg := devPreview(img)
			if w, err := os.Create(filepath.Join(out, fmt.Sprintf("%04d.jpg", i+1))); err == nil {
				_ = jpeg.Encode(w, outImg, &jpeg.Options{Quality: 85})
				w.Close()
			}
		}
		if realtime { // 同 augWatchLoop: 三选一开着 600ms 一扫, 没开 500ms; 合成预览、存图的时间不算在间隔里
			wait := 500 * time.Millisecond
			augState.Lock()
			if augState.Active {
				wait = 600 * time.Millisecond
			}
			augState.Unlock()
			time.Sleep(max(0, wait-time.Since(tp)))
		}
	}
	_ = os.WriteFile(filepath.Join(out, "replay.txt"), []byte(report.String()), 0o644)
	t.Logf("帧 %d, 有标注 %d 帧, 卡框移动 %d 次, 标签变化 %d 次; 输出 %s", len(files), nShown, nJump, nRelabel, out)
}
