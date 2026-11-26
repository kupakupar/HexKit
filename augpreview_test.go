package main

import (
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestAugPreview 把三选一标注离线合成到一张实战截图上(不碰屏幕)。
// HEXKIT_PREVIEW=<截图.jpg> HEXKIT_PREVIEW_CHAMP=<英雄id> HEXKIT_PREVIEW_OUT=<输出.png> go test -run TestAugPreview
func TestAugPreview(t *testing.T) {
	src := os.Getenv("HEXKIT_PREVIEW")
	if src == "" {
		t.Skip("设 HEXKIT_PREVIEW=截图路径")
	}
	f, err := os.Open(src)
	if err != nil {
		t.Fatal(err)
	}
	im, err := jpeg.Decode(f)
	f.Close()
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(im.Bounds())
	draw.Draw(img, img.Bounds(), im, im.Bounds().Min, draw.Src)
	recoInit()
	loadAugTemplates()
	champ, _ := strconv.Atoi(os.Getenv("HEXKIT_PREVIEW_CHAMP"))
	reco.Lock()
	reco.myChamp, reco.gameMode = champ, "KIWI"
	if pk := os.Getenv("HEXKIT_PREVIEW_PICKED"); pk != "" { // 模拟已选海克斯(逗号分隔 id)
		reco.augPicked = strings.Split(pk, ",")
	}
	if lv, _ := strconv.Atoi(os.Getenv("HEXKIT_PREVIEW_LEVEL")); lv > 0 { // 模拟局内数据(等级; 技能名用占位)
		reco.liveOK, reco.liveAt, reco.myItemsOK, reco.myLevel = true, time.Now(), true, lv
		reco.myAbil = [4]string{"技能一", "技能二", "技能三", "大招"}
	}
	if it := os.Getenv("HEXKIT_PREVIEW_ITEMS"); it != "" { // 模拟身上的装备(逗号分隔 id)和金币
		reco.myItems = nil
		for _, x := range strings.Split(it, ",") {
			if n, err := strconv.Atoi(strings.TrimSpace(x)); err == nil {
				reco.myItems = append(reco.myItems, n)
			}
		}
		reco.myItemsOK = true
	}
	if g, err := strconv.ParseFloat(os.Getenv("HEXKIT_PREVIEW_GOLD"), 64); err == nil {
		reco.myGold = g
	}
	reco.myDead = os.Getenv("HEXKIT_PREVIEW_DEAD") != ""
	band := os.Getenv("HEXKIT_PREVIEW_BAND") // 模拟本局乐队(headliner.go 的 id, 如 Heartsteel / Pentakill)
	if band != "" {
		reco.gameID = 4242
	}
	reco.Unlock()
	if band != "" {
		headliner.Lock()
		headliner.game, headliner.band = 4242, band
		headliner.Unlock()
	}
	if gp := os.Getenv("HEXKIT_PREVIEW_GAMEPATCH"); gp != "" { // 模拟游戏版本(看推荐库落后的提醒)
		noteGameVersion(gp)
	}
	res := scanImage(img, true)
	switch {
	case res.special == "penta": // 五杀乐队技能卡: 走 pentaui.go 的标注
		notePentaOffer(img, res.penta, 0, 0, 0)
	case !res.ok && os.Getenv("HEXKIT_PREVIEW_NOAUG") == "": // NOAUG: 画面上没有三选一也画(只看左侧出装)
		t.Fatalf("没认出: %s", res.reason)
	}
	for _, c := range res.choices {
		t.Logf("%s 卡框 L%d T%d R%d B%d 文字底 %d", c.Name, c.CardL, c.CardT, c.CardR, c.CardB, c.TextB)
	}
	if es := os.Getenv("HEXKIT_PREVIEW_EST"); es != "" { // 指定三张卡的胜率(看「也可以」等显示)
		for i, e := range strings.Split(es, ",") {
			if v, err := strconv.ParseFloat(e, 64); err == nil && i < len(res.choices) {
				res.choices[i].Est, res.choices[i].N, res.choices[i].WR = v, 600, v
			}
		}
	}
	*flagDev = true
	augState.Lock()
	augState.Active, augState.Source, augState.Choices, augState.At = true, "test", res.choices, time.Now()
	augState.orgX, augState.orgY, augState.orgW, augState.orgH, augState.hwnd = 0, 0, img.Bounds().Dx(), img.Bounds().Dy(), 0
	augState.champ = champ
	augState.Unlock()
	out := devPreview(img)
	if os.Getenv("HEXKIT_PREVIEW_WARM") != "" { // 等图标下载完再画一次(配 HEXKIT_DATADIR 指到固定目录, 下次直接用缓存)
		for g, i := imgGen(), 0; i < 40; i++ {
			time.Sleep(250 * time.Millisecond)
			if ng := imgGen(); ng == g && i >= 4 {
				break
			} else {
				g = ng
			}
		}
		out = devPreview(img)
	}
	p := os.Getenv("HEXKIT_PREVIEW_OUT")
	if p == "" {
		p = filepath.Join(t.TempDir(), "preview.png")
	}
	w, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := png.Encode(w, out); err != nil {
		t.Fatal(err)
	}
	t.Logf("预览 %s", p)
}
