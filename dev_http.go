// dev_http.go — 开发调试与扩展查询 HTTP 接口（/reco/*, /aug/* 及统一 JSON 响应输出）
package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func handleReco(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/reco/")
	q := r.URL.Query()
	db := curDB()
	if db == nil {
		writeJSON(w, 503, map[string]any{"error": "推荐库未载入"})
		return
	}

	switch path {
	case "health":
		writeJSON(w, 200, map[string]any{
			"ok": true, "patch": db.Patch, "ddragon": db.DDragon,
			"generated": db.Generated, "statsDate": db.StatsDate, "sources": db.Sources,
			"champions": len(db.Champions), "augments": len(db.Augments), "dev": *flagDev,
		})

	case "state":
		st := recoStateJSON()
		st["panelTab"] = panelTabName()
		st["settingsOpen"] = panelSettingsOpen()
		if cid, ok := st["myChamp"].(int); ok && cid > 0 {
			st["prefs"] = getChampPrefs(cid)
		}
		writeJSON(w, 200, st)

	case "review": // 只读: 本机复盘统计与运行期健康诊断
		writeJSON(w, 200, currentReviewSummary())

	case "build":
		champ := resolveChamp(q.Get("champ"))
		if champ == nil {
			writeJSON(w, 404, map[string]any{"error": "没找到这个英雄"})
			return
		}
		vid, ally, enemy, live, mayhem := session.BuildQueryState(
			champ.ID, q.Get("variant"), parseIDList(q.Get("ally")), parseIDList(q.Get("enemy")),
			q.Has("ally"), q.Has("enemy"),
		)
		writeJSON(w, 200, buildResponse(champ, vid, ally, enemy, live, mayhem))

	case "select": // 记住流派选择
		champ := resolveChamp(q.Get("champ"))
		if v := q.Get("variant"); champ != nil && v != "" {
			session.SelectCurrentModeVariant(champ.ID, v)
		}
		writeJSON(w, 200, map[string]any{"ok": true})

	case "champs": // 搜索/板凳用的英雄清单
		out := []map[string]any{}
		for _, c := range db.Champions {
			out = append(out, map[string]any{
				"id": c.ID, "name": c.Name, "title": c.Title, "key": c.Key,
				"icon": champIcon(c), "tier": c.Tier, "class": c.Class, "wr": c.ARAMWR,
			})
		}
		sort.Slice(out, func(a, b int) bool { return out[a]["id"].(int) < out[b]["id"].(int) })
		writeJSON(w, 200, map[string]any{"champs": out})

	case "augs": // 海克斯图鉴(全部启用的强化)
		out := []map[string]any{}
		for id, a := range db.Augments {
			out = append(out, augJSON(id, a, 0))
		}
		sort.Slice(out, func(x, y int) bool { return out[x]["id"].(string) < out[y]["id"].(string) })
		writeJSON(w, 200, map[string]any{"augs": out})

	case "dev": // 仅 -dev: 注入选人/局内状态, 用于无客户端时调界面
		if !*flagDev {
			writeJSON(w, 403, map[string]any{"error": "需要 -dev 启动"})
			return
		}
		me, _ := strconv.Atoi(q.Get("me"))
		var bench []benchChamp
		for _, id := range parseIDList(q.Get("bench")) {
			bench = append(bench, benchChamp{ID: id})
		}
		rerolls, _ := strconv.Atoi(q.Get("rerolls"))
		gold, _ := strconv.ParseFloat(q.Get("gold"), 64)
		var picked []string
		if p := q.Get("picked"); p != "" {
			picked = strings.Split(p, ",")
		}
		setDevFakeGame(q.Get("fakegame") != "")
		session.SetDevState(devSessionUpdate{
			devHold:   q.Get("off") == "",
			phase:     q.Get("phase"),
			gameMode:  q.Get("mode"),
			myChamp:   me,
			ally:      parseIDList(q.Get("ally")),
			enemy:     parseIDList(q.Get("enemy")),
			bench:     bench,
			rerolls:   rerolls,
			myItems:   parseIDList(q.Get("items")),
			myGold:    gold,
			liveOK:    q.Get("live") != "",
			augPicked: picked,
		})
		// 可选离线预览参数: 面板页签、设置抽屉、流派对比、图鉴定位与单英雄偏好(线程安全写入)
		if tab := q.Get("tab"); tab != "" {
			panelSetTabByName(tab)
		}
		if q.Has("settings") || q.Has("compare") {
			panelStateUpdate(func(st *panelUIState) {
				if q.Has("settings") {
					st.settingsOpen = q.Get("settings") == "1" || q.Get("settings") == "true"
					st.scrollY = 0
				}
				if q.Has("compare") {
					st.compareVariants = q.Get("compare") == "1" || q.Get("compare") == "true"
				}
			})
		}
		if q.Has("browseMode") || q.Has("browseChamp") || q.Has("browseAug") {
			browseUpdate(func(b *panelBrowseState) {
				switch q.Get("browseMode") {
				case "champ":
					b.mode = 0
					b.selectedAug = ""
				case "aug":
					b.mode = 1
					b.selectedChamp = 0
				}
				if bc := q.Get("browseChamp"); bc != "" {
					if c := resolveChamp(bc); c != nil {
						b.mode = 0
						b.selectedChamp = c.ID
						b.selectedAug = ""
					}
				}
				if ba := q.Get("browseAug"); ba != "" {
					b.mode = 1
					b.selectedAug = ba
					b.selectedChamp = 0
				}
			})
		}
		if me > 0 {
			if q.Has("lockVariant") {
				_ = setChampLockVariant(me, q.Get("lockVariant"))
			}
			if q.Has("prefBoot") {
				_ = setChampPrefBoot(me, q.Get("prefBoot"))
			}
			if bi := q.Get("banItem"); bi != "" {
				_, _ = toggleChampBanItem(me, bi)
			}
		}
		panelInvalidate()
		writeJSON(w, 200, map[string]any{"ok": true, "panelTab": panelTabName()})

	default:
		writeJSON(w, 404, map[string]any{"error": "unknown endpoint"})
	}
}

// ---------- 海克斯识别校准与调试接口 ----------

var calib struct {
	sync.Mutex
	img *image.RGBA
	src string
	at  time.Time
}

func calibFile() string { return filepath.Join(dataDir(), "aug_calibrate.jpg") }

func handleAug(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/aug/")
	q := r.URL.Query()

	switch path {
	case "state":
		writeJSON(w, 200, augHTTPState())

	case "scan": // 手动扫描当前屏幕
		found := augScanOnce(true, "f8")
		writeJSON(w, 200, map[string]any{"found": found, "note": augNote()})

	case "manual": // 手动选三个强化 → 推荐
		ids := strings.Split(q.Get("ids"), ",")
		me := session.MyChamp()
		if c := resolveChamp(q.Get("champ")); c != nil {
			me = c.ID
		}
		var cs []augChoice
		for i, id := range ids {
			id = strings.TrimSpace(id)
			if id == "" || curDB().Augments[id] == nil {
				continue
			}
			ch := augChoiceOf(id, me)
			ch.Slot = i
			cs = append(cs, ch)
		}
		if len(cs) == 0 {
			writeJSON(w, 400, map[string]any{"error": "没选强化"})
			return
		}
		markBest(cs)
		augSetManualOffer(cs, me)
		writeJSON(w, 200, map[string]any{"ok": true, "choices": cs})

	case "clear":
		augClearOffer()
		writeJSON(w, 200, map[string]any{"ok": true})

	case "icon":
		raw, err := augAssetIcon(q.Get("id"))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "max-age=604800")
		w.Write(raw)

	case "calibrate": // 截一张游戏画面留作校准/测试
		img, src, err := grabGame()
		if err != nil {
			writeJSON(w, 500, map[string]any{"error": err.Error()})
			return
		}
		calib.Lock()
		calib.img, calib.src, calib.at = img, src, time.Now()
		calib.Unlock()
		if f, err := os.Create(calibFile()); err == nil {
			jpeg.Encode(f, img, &jpeg.Options{Quality: 90})
			f.Close()
		}
		writeJSON(w, 200, map[string]any{
			"ok": true, "w": img.Bounds().Dx(), "h": img.Bounds().Dy(), "source": src,
			"geo": geo(), "file": calibFile(),
		})

	case "calibrate.jpg":
		calib.Lock()
		img := calib.img
		calib.Unlock()
		if img == nil {
			if f, err := os.Open(calibFile()); err == nil { // 上次的截图
				defer f.Close()
				w.Header().Set("Content-Type", "image/jpeg")
				w.Header().Set("Cache-Control", "no-store")
				buf := new(bytes.Buffer)
				buf.ReadFrom(f)
				w.Write(buf.Bytes())
				return
			}
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "image/jpeg")
		w.Header().Set("Cache-Control", "no-store")
		jpeg.Encode(w, img, &jpeg.Options{Quality: 85})

	case "geometry":
		if r.Method == http.MethodPost {
			if q.Get("reset") != "" {
				writeJSON(w, 200, map[string]any{"ok": true, "geo": augResetGeometry()})
				return
			}
			g := geo()
			f := func(k string, p *float64, lo, hi float64) bool {
				if s := q.Get(k); s != "" {
					v, err := strconv.ParseFloat(s, 64)
					if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < lo || v > hi {
						return false
					}
					*p = v
				}
				return true
			}
			if !f("mid", &g.Mid, 0.2, 0.8) || !f("dx", &g.DX, 0.05, 0.6) || !f("y", &g.Y, 0.1, 0.9) ||
				!f("size", &g.Size, 0.015, 0.3) || !f("search", &g.Search, 0.005, 0.2) || !f("accept", &g.Accept, 0.3, 0.99) {
				writeJSON(w, 400, map[string]any{"error": "参数超出范围"})
				return
			}
			g = augSaveGeometry(g)
		}
		writeJSON(w, 200, map[string]any{"ok": true, "geo": geo()})

	case "test": // 用校准截图跑一次识别(不碰实时屏幕)
		calib.Lock()
		img := calib.img
		calib.Unlock()
		if img == nil {
			if f, err := os.Open(calibFile()); err == nil {
				if im, err := jpeg.Decode(f); err == nil {
					rgba := image.NewRGBA(im.Bounds())
					for y := im.Bounds().Min.Y; y < im.Bounds().Max.Y; y++ {
						for x := im.Bounds().Min.X; x < im.Bounds().Max.X; x++ {
							rgba.Set(x, y, im.At(x, y))
						}
					}
					img = rgba
				}
				f.Close()
			}
		}
		if img == nil {
			writeJSON(w, 404, map[string]any{"error": "还没有校准截图"})
			return
		}
		res, ms, busy := augTestScan(img, q.Get("ocr") != "0")
		if busy {
			writeJSON(w, 409, map[string]any{"error": "正在识别中, 稍后再试"})
			return
		}
		dbg := []map[string]any{}
		for _, h := range res.hits {
			m := map[string]any{
				"x": round3(h.x / float64(res.w)), "y": round3(h.y / float64(res.h)),
				"size": round3(h.size / float64(res.h)), "score": round3(h.score), "id": round3(h.id), "second": round3(h.second),
			}
			if h.tmpl != nil {
				m["ids"] = h.tmpl.ids
			}
			dbg = append(dbg, m)
		}
		out := map[string]any{
			"ok": res.ok, "reason": res.reason, "choices": res.choices, "debug": dbg, "ocr": res.ocrText,
			"ms": ms,
		}
		if res.ok && q.Get("apply") != "" {
			augSetTestOffer(res.choices, img.Bounds().Dx(), img.Bounds().Dy(), res.champ)
			if q.Get("preview") != "" { // 覆盖层合成到这张截图上, 核对遮挡
				p := filepath.Join(dataDir(), "aug_preview.jpg")
				if f, err := os.Create(p); err == nil {
					_ = jpeg.Encode(f, devPreview(img), &jpeg.Options{Quality: 90})
					f.Close()
					out["preview"] = p
				}
			}
		}
		writeJSON(w, 200, out)

	default:
		http.NotFound(w, r)
	}
}
