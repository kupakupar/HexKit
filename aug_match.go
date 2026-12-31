// aug_match.go — 海克斯三选一几何配置、内嵌图标模板库与 ZNCC/OCR 多卡识别评分
package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"hexkit/internal/atomicfile"
)

//go:embed assets
var augAssets embed.FS

// ---------- 几何配置 ----------

type augGeometry struct {
	V      int     `json:"v"`
	Mid    float64 `json:"mid"`    // 中卡图标中心 x / W
	DX     float64 `json:"dx"`     // 相邻卡图标中心间距 / H
	Y      float64 `json:"y"`      // 图标中心 y / H
	Size   float64 `json:"size"`   // 图标边长 / H
	Search float64 `json:"search"` // 搜索半径 / H
	Accept float64 `json:"accept"` // ZNCC 接受门槛
	Source string  `json:"source"` // default / calibrated
}

var augGeoDefault = augGeometry{V: 2, Mid: 0.5, DX: 0.258, Y: 0.445, Size: 0.067, Search: 0.05, Accept: 0.66, Source: "default"}

var augGeoMu sync.Mutex
var augGeo = augGeoDefault

func augGeoFile() string { return filepath.Join(dataDir(), "aug_geometry.json") }

// geoValid 所有参数必须是有限数且在合理范围内(NaN/Inf 会让搜索循环失控或越界)
func geoValid(g augGeometry) bool {
	in := func(v, lo, hi float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= lo && v <= hi }
	return in(g.Mid, 0.2, 0.8) && in(g.DX, 0.05, 0.6) && in(g.Y, 0.1, 0.9) && in(g.Size, 0.015, 0.3) &&
		in(g.Search, 0.005, 0.2) && in(g.Accept, 0.3, 0.99)
}

func augLoadGeometry() {
	b, err := os.ReadFile(augGeoFile())
	if err != nil {
		return
	}
	var g augGeometry
	if json.Unmarshal(b, &g) == nil && g.V == 2 {
		if g.Search == 0 {
			g.Search = augGeoDefault.Search
		}
		if g.Accept == 0 {
			g.Accept = augGeoDefault.Accept
		}
		if !geoValid(g) {
			logf("aug: aug_geometry.json 参数超出范围, 忽略")
			return
		}
		augGeoMu.Lock()
		augGeo = g
		augGeoMu.Unlock()
		logf("aug: 使用校准几何 %+v", g)
	} else {
		logf("aug: aug_geometry.json 是旧格式, 忽略(请在界面里重新校准)")
	}
}

func geo() augGeometry {
	augGeoMu.Lock()
	defer augGeoMu.Unlock()
	return augGeo
}

// ---------- 积分图采样 ----------

type integ struct {
	w, h int
	s    [3][]float64
}

func newInteg(img *image.RGBA) *integ {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	g := &integ{w: w, h: h}
	for c := 0; c < 3; c++ {
		g.s[c] = make([]float64, (w+1)*(h+1))
	}
	for y := 0; y < h; y++ {
		var row [3]float64
		for x := 0; x < w; x++ {
			o := img.PixOffset(b.Min.X+x, b.Min.Y+y)
			for c := 0; c < 3; c++ {
				row[c] += float64(img.Pix[o+c])
				g.s[c][(y+1)*(w+1)+x+1] = g.s[c][y*(w+1)+x+1] + row[c]
			}
		}
	}
	return g
}

// sample 以 (cx,cy) 为中心、边长 size 的方块切成 n×n 格, 输出每格 RGB 均值(0..255)
func (g *integ) sample(cx, cy, size float64, n int, out []float32) bool {
	x0, y0 := cx-size/2, cy-size/2
	if x0 < 0 || y0 < 0 || x0+size > float64(g.w) || y0+size > float64(g.h) {
		return false
	}
	W := g.w + 1
	for j := 0; j < n; j++ {
		ya, yb := int(y0+size*float64(j)/float64(n)), int(y0+size*float64(j+1)/float64(n))
		if yb <= ya {
			yb = ya + 1
		}
		for i := 0; i < n; i++ {
			xa, xb := int(x0+size*float64(i)/float64(n)), int(x0+size*float64(i+1)/float64(n))
			if xb <= xa {
				xb = xa + 1
			}
			area := float64((xb - xa) * (yb - ya))
			for c := 0; c < 3; c++ {
				s := g.s[c]
				v := s[yb*W+xb] - s[ya*W+xb] - s[yb*W+xa] + s[ya*W+xa]
				out[(j*n+i)*3+c] = float32(v / area)
			}
		}
	}
	return true
}

// ---------- 模板库 ----------

const (
	nCoarse = 12
	nFine   = 24
)

type augTmplRes struct {
	idx    []int      // 参与比较的维度下标(不透明格 × 3 通道)
	vals   []float32  // 对应维度的零均值归一化模板值
	chroma [3]float64 // 这些格子的平均色度(r,g,b 占比, 与亮度无关)
}

type augTmpl struct {
	iconKey string
	ids     []string   // 共用这张图标的强化
	coarse  augTmplRes // 整图粗网格: 定位
	full    augTmplRes // 整图细网格: 判断这里确实是个图标
	inner   augTmplRes // 中心图案细网格: 辨认(很多强化外圈装饰一样, 只有中间图案不同)
}

type augMeta struct {
	Name    string `json:"name"`
	Icon    string `json:"icon"`
	Rarity  string `json:"rarity"`
	IconKey string `json:"iconKey"`
}

var (
	augTmpls   []*augTmpl
	augByID    = map[string]*augMeta{}
	augTmplErr string
)

// 卡面底色(图标贴在深色卡面上, 半透明的外圈装饰会和它混合)
var augCardBG = [3]float64{12, 18, 28}

// tmplRes 把图标合成到卡面底色上再切成 n×n 格; innerR>0 时只取格心到中心距离 <= innerR(相对边长)的格子
func tmplRes(img image.Image, n int, innerR float64) augTmplRes {
	b := img.Bounds()
	var r augTmplRes
	var raw []float32
	var cs [3]float64
	for j := 0; j < n; j++ {
		for i := 0; i < n; i++ {
			if innerR > 0 {
				dx, dy := (float64(i)+0.5)/float64(n)-0.5, (float64(j)+0.5)/float64(n)-0.5
				if math.Hypot(dx, dy) > innerR {
					continue
				}
			}
			var c [3]float64
			cnt := 0.0
			for y := b.Min.Y + j*b.Dy()/n; y < b.Min.Y+(j+1)*b.Dy()/n; y++ {
				for x := b.Min.X + i*b.Dx()/n; x < b.Min.X+(i+1)*b.Dx()/n; x++ {
					pr, pg, pb, pa := img.At(x, y).RGBA() // 预乘 0..65535
					k := 1 - float64(pa)/65535
					c[0] += float64(pr)/257 + k*augCardBG[0]
					c[1] += float64(pg)/257 + k*augCardBG[1]
					c[2] += float64(pb)/257 + k*augCardBG[2]
					cnt++
				}
			}
			if cnt == 0 {
				continue
			}
			base := (j*n + i) * 3
			r.idx = append(r.idx, base, base+1, base+2)
			for ch := 0; ch < 3; ch++ {
				v := c[ch] / cnt
				raw = append(raw, float32(v))
				cs[ch] += v
			}
		}
	}
	if len(raw) == 0 {
		return r
	}
	if t := cs[0] + cs[1] + cs[2]; t > 0 {
		r.chroma = [3]float64{cs[0] / t, cs[1] / t, cs[2] / t}
	}
	var mean float64
	for _, v := range raw {
		mean += float64(v)
	}
	mean /= float64(len(raw))
	var norm float64
	for _, v := range raw {
		d := float64(v) - mean
		norm += d * d
	}
	norm = math.Sqrt(norm)
	if norm < 1e-6 {
		norm = 1
	}
	r.vals = make([]float32, len(raw))
	for i, v := range raw {
		r.vals[i] = float32((float64(v) - mean) / norm)
	}
	return r
}

// zncc 屏幕采样 s(全维度) 与模板(仅不透明维度)的零均值归一化相关, -1..1
func zncc(s []float32, t *augTmplRes) float64 {
	n := len(t.idx)
	if n < 12 {
		return -1
	}
	var mean float64
	for _, k := range t.idx {
		mean += float64(s[k])
	}
	mean /= float64(n)
	var dot, norm float64
	for i, k := range t.idx {
		d := float64(s[k]) - mean
		dot += d * float64(t.vals[i])
		norm += d * d
	}
	if norm < 1e-6 {
		return -1
	}
	return dot / math.Sqrt(norm)
}

// chromaDist 屏幕在模板格子上的平均色度与模板色度的 L1 距离(区分同图案不同稀有度)
func chromaDist(s []float32, t *augTmplRes) float64 {
	var c [3]float64
	for i, k := range t.idx {
		c[i%3] += float64(s[k])
	}
	tot := c[0] + c[1] + c[2]
	if tot <= 0 {
		return 1
	}
	return math.Abs(c[0]/tot-t.chroma[0]) + math.Abs(c[1]/tot-t.chroma[1]) + math.Abs(c[2]/tot-t.chroma[2])
}

// augAssetRead 海克斯资源: 数据目录里的优先(更新补的新海克斯、改过的图标; 下载时按服务器哈希校验过),
// 读不了或不是有效图片就用内嵌的
func augAssetRead(rel string) ([]byte, error) { return augAssetReadFrom(dataDir(), rel) }

func augAssetReadFrom(dir, rel string) ([]byte, error) {
	if b, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(rel))); err == nil {
		if !strings.HasSuffix(rel, ".png") {
			return b, nil
		}
		if _, err := png.DecodeConfig(bytes.NewReader(b)); err == nil {
			return b, nil
		}
	}
	return augAssets.ReadFile(rel)
}

func loadAugTemplates() {
	b, err := augAssets.ReadFile("assets/augmap.json")
	var amap map[string]*augMeta
	if err != nil || json.Unmarshal(b, &amap) != nil || len(amap) == 0 {
		augTmplErr = "augmap.json 为空(图标库未打包)"
		return
	}
	// 当前推荐库里有图标的海克斯以库为准(新海克斯、图标或共用分组变了的; 图标在数据目录, 没有再用内嵌);
	// 库里没有的(已停用)保留内嵌的
	if db := curDB(); db != nil {
		for id, a := range db.Augments {
			if a != nil && a.Icon != "" {
				amap[id] = &augMeta{Name: a.Name, Icon: a.Icon, Rarity: a.Rarity, IconKey: a.IconKey}
			}
		}
	}
	byKey := map[string]*augTmpl{}
	ids := make([]string, 0, len(amap))
	for id := range amap {
		ids = append(ids, id)
	}
	sort.Strings(ids) // 固定顺序, 避免同图标时每次启动认成不同的强化
	for _, id := range ids {
		m := amap[id]
		augByID[id] = m
		key := m.IconKey
		if key == "" {
			key = id
		}
		if t := byKey[key]; t != nil {
			t.ids = append(t.ids, id)
			continue
		}
		raw, err := augAssetRead("assets/" + m.Icon)
		if err != nil {
			continue
		}
		img, err := png.Decode(bytes.NewReader(raw))
		if err != nil {
			continue
		}
		t := &augTmpl{iconKey: key, ids: []string{id}, coarse: tmplRes(img, nCoarse, 0.5),
			full: tmplRes(img, nFine, 0.5), inner: tmplRes(img, nFine, 0.30)}
		if len(t.full.idx) < 60 {
			continue
		}
		if len(t.inner.idx) < 30 { // 中心几乎是空的图标, 退回整图辨认
			t.inner = t.full
		}
		byKey[key] = t
		augTmpls = append(augTmpls, t)
	}
	logf("aug: 模板库 %d 张图标 / %d 个强化", len(augTmpls), len(augByID))
}

// ---------- 匹配 ----------

const chromaW = 1.5 // 色度惩罚权重

type slotHit struct {
	tmpl       *augTmpl
	score      float64 // 整图相关(这里是不是个图标)
	id         float64 // 中心图案辨认分(相关 - 色度惩罚)
	second     float64 // 次优(另一张图标)的辨认分
	x, y, size float64
	close      []*augTmpl      // 辨认分与最优相差很小的其它图标(可能认混)
	topIDs     map[string]bool // 辨认分前 10 的图标对应的强化(给 OCR 名字匹配加分)
}

// matchSlot 先定位(粗网格整图)再辨认(细网格中心图案, 全部模板)
func matchSlot(g *integ, ex, ey, size, searchR float64) slotHit {
	hit := slotHit{score: -2, id: -9, second: -9}
	type pos struct{ x, y, s, score float64 }
	var ps []pos
	sc := make([]float32, nCoarse*nCoarse*3)
	step := math.Max(2, size/9)
	for _, k := range []float64{0.88, 1.0, 1.12} {
		sz := size * k
		for dy := -searchR; dy <= searchR+0.01; dy += step {
			for dx := -searchR; dx <= searchR+0.01; dx += step {
				if !g.sample(ex+dx, ey+dy, sz, nCoarse, sc) {
					continue
				}
				best := -1.0
				for _, t := range augTmpls {
					if s := zncc(sc, &t.coarse); s > best {
						best = s
					}
				}
				ps = append(ps, pos{ex + dx, ey + dy, sz, best})
			}
		}
	}
	sort.Slice(ps, func(a, b int) bool { return ps[a].score > ps[b].score })
	var tops []pos
	for _, p := range ps {
		if len(tops) >= 4 || p.score < 0.5 {
			break
		}
		far := true
		for _, q := range tops {
			if math.Abs(p.x-q.x) < step*1.5 && math.Abs(p.y-q.y) < step*1.5 {
				far = false
			}
		}
		if far {
			tops = append(tops, p)
		}
	}
	if len(tops) == 0 {
		return hit
	}
	sf := make([]float32, nFine*nFine*3)
	bestBy := make(map[*augTmpl]float64, len(augTmpls))
	sub := math.Max(1, step/2.5)
	for _, p := range tops {
		for _, k := range []float64{0.95, 1.0, 1.05} {
			sz := p.s * k
			for dy := -step; dy <= step+0.01; dy += sub {
				for dx := -step; dx <= step+0.01; dx += sub {
					if !g.sample(p.x+dx, p.y+dy, sz, nFine, sf) {
						continue
					}
					for _, t := range augTmpls {
						s := zncc(sf, &t.inner) - chromaW*chromaDist(sf, &t.inner)
						if v, ok := bestBy[t]; !ok || s > v {
							bestBy[t] = s
						}
						if s > hit.id {
							hit.id, hit.tmpl = s, t
							hit.x, hit.y, hit.size = p.x+dx, p.y+dy, sz
						}
					}
				}
			}
		}
	}
	for t, s := range bestBy {
		if t != hit.tmpl && s > hit.second {
			hit.second = s
		}
		if t != hit.tmpl && s >= hit.id-0.03 {
			hit.close = append(hit.close, t)
		}
	}
	sort.Slice(hit.close, func(a, b int) bool { return bestBy[hit.close[a]] > bestBy[hit.close[b]] })
	ranked := make([]*augTmpl, 0, len(bestBy))
	for t := range bestBy {
		ranked = append(ranked, t)
	}
	sort.Slice(ranked, func(a, b int) bool { return bestBy[ranked[a]] > bestBy[ranked[b]] })
	hit.topIDs = map[string]bool{}
	for i, t := range ranked {
		if i >= 10 {
			break
		}
		for _, id := range t.ids {
			hit.topIDs[id] = true
		}
	}
	if hit.tmpl != nil && g.sample(hit.x, hit.y, hit.size, nFine, sf) {
		hit.score = zncc(sf, &hit.tmpl.full)
	}
	return hit
}

type augChoice struct {
	Slot     int      `json:"slot"` // 0 左 1 中 2 右
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Rarity   string   `json:"rarity"`
	Tier     int      `json:"tier"`               // 本英雄 tier(iesdev, 0=无数据)
	GTier    int      `json:"gtier"`              // 全局 tier
	WR       float64  `json:"wr,omitempty"`       // 本英雄历史样本胜率(aramgg 客户端玩家上传, 数据源标注 WORLD; ≥255 局才有)
	N        int      `json:"n,omitempty"`        // 样本局数(aramgg + arammeta)
	Est      float64  `json:"est,omitempty"`      // 估计胜率(排序/显示/理由都用它): 两来源合并、向档位先验收缩; 0 = 没有数据
	SD       float64  `json:"sd,omitempty"`       // 估计的不确定度
	StageAdj float64  `json:"stageAdj,omitempty"` // 第几屏的修正(已加进 Est)
	Prior    float64  `json:"prior,omitempty"`    // 先验 = 英雄基准 + iesdev 本英雄档位的平均加成
	Mean     float64  `json:"mean,omitempty"`     // 英雄基准(所有海克斯的平均水平, 国服英雄胜率)
	Desc     string   `json:"desc"`
	Icon     string   `json:"icon"`
	Score    float64  `json:"score"`
	Margin   float64  `json:"margin"`
	Alts     []string `json:"alts,omitempty"`  // 共用图标、无法区分的其它强化名
	By       string   `json:"by"`              // ocr = 读到了卡片名字; icon = 只靠图标
	Ambig    bool     `json:"ambig,omitempty"` // 只靠图标且有同图/近似图的其它强化 → 身份不确定, 不参与推荐
	Best     bool     `json:"best"`
	PX       int      `json:"px,omitempty"` // 卡片名字中心在截图里的像素位置(覆盖层用)
	PY       int      `json:"py,omitempty"`
	PW       int      `json:"pw,omitempty"`
	PH       int      `json:"ph,omitempty"`
	CardL    int      `json:"cardL,omitempty"` // 整张卡的矩形(截图坐标), 覆盖层画框/标签用
	CardT    int      `json:"cardT,omitempty"`
	CardR    int      `json:"cardR,omitempty"`
	CardB    int      `json:"cardB,omitempty"`
	TextB    int      `json:"textB,omitempty"`   // 卡片描述文字最低处(截图坐标), 理由横幅在它下面
	Reroll   int      `json:"reroll,omitempty"`  // 卡片下面的刷新按钮: 1 = 还能刷, -1 = 已用掉, 0 = 看不出
	Sticker  string   `json:"sticker,omitempty"` // 心之钢贴纸(4.0, heartsteel.go): 成员 key, 空 = 没有/没读到
	Badges   []string `json:"badges,omitempty"`  // 卡底官方徽章信号(潜力组合/额外强化/近期上新), 只读事实不改估值 V
	Snapped  bool     `json:"-"`                 // 矩形按金边量准了(卡位跟踪优先用它)
}

type scanResult struct {
	ok      bool
	reason  string
	choices []augChoice
	hits    [3]slotHit
	w, h    int
	ocrText []string // 调试: OCR 拼出的各行文字
	near    bool     // 只读到 1 个强化名(差一点就认出来了)
	ocrFail bool     // OCR 不可用
	penta   [3]int   // 五杀乐队技能卡(不是海克斯): 每个卡位 1~4 = Q/W/E/R, 0 = 没读到
	special string   // 不是海克斯三选一的选择界面: anvil(选属性) / penta(五杀乐队技能卡)
	champ   int      // 本次评分使用的己方英雄 ID
}

// scanImage 对一张游戏画面做三选一识别: OCR 优先(不依赖预设位置), 不行再用图标模板
func scanImage(img *image.RGBA, useOCR bool) scanResult {
	r, _ := scanImageFull(img, useOCR, true)
	return r
}

// scanImageFull 卡位逐条 OCR(主路线) → 整块区域多轮 OCR(兜底, wide=true 时) → 图标模板
// scanImageFull 识别一次, 并量出每张卡描述文字的最低位置(覆盖层的理由横幅只用它下面的空白, 不盖住卡面原文)
func scanImageFull(img *image.RGBA, useOCR, wide bool) (scanResult, [3]bool) {
	r, fresh := scanImageRaw(img, useOCR, wide)
	for i := range r.choices {
		c := &r.choices[i]
		if c.CardR > c.CardL && c.CardB > c.CardT {
			c.CardL, c.CardT, c.CardR, c.CardB, c.Snapped = snapCardRect(img, c.CardL, c.CardT, c.CardR, c.CardB)
			c.TextB = cardTextBottom(img, c.CardL, c.CardT, c.CardR, c.CardB)
			c.Reroll = cardRerollButton(img, (c.CardL+c.CardR)/2, c.CardB)
		}
	}
	return r, fresh
}

// cardRerollButton 卡片下方刷新按钮的状态(每轮每张卡能刷一次): 没用过是金棕色, 用过变灰。
// 2560×1440 实测按钮中心在卡底下方约 0.041H, 半宽约 0.031H; 取中间一块看 R−B(金色约 45, 灰色约 −8)
func cardRerollButton(img *image.RGBA, cx, cardB int) int {
	bd := img.Bounds()
	H := bd.Dy()
	x0, x1 := cx-H*25/1000, cx+H*25/1000
	y0, y1 := cardB+H*30/1000, cardB+H*52/1000
	if x0 < bd.Min.X || y0 < bd.Min.Y || x1 >= bd.Max.X || y1 >= bd.Max.Y || x1 <= x0 || y1 <= y0 {
		return 0
	}
	sat, n := 0, 0
	for y := y0; y < y1; y += 2 {
		for x := x0; x < x1; x += 2 {
			o := img.PixOffset(x, y)
			sat += int(img.Pix[o]) - int(img.Pix[o+2])
			n++
		}
	}
	switch m := sat / n; {
	case m >= 20:
		return 1
	case m <= 5:
		return -1
	}
	return 0
}

var gateSkips atomic.Int64

// cardFramesAt 三个卡位上有几张卡的金边(按标准布局估算位置, 用 snapCardRect 找边; 卡片动画中/没有卡时找不到)
func cardFramesAt(img *image.RGBA) int {
	b := img.Bounds()
	W, H := float64(b.Dx()), float64(b.Dy())
	n := 0
	for k := 0; k < 3; k++ {
		cx := W/2 + float64(k-1)*cardDX*H
		l, r := int(cx-cardHalfW*H), int(cx+cardHalfW*H)
		t, bt := int(cardTopY*H), int(cardBotY*H)
		if _, _, _, _, ok := snapCardRect(img, l+b.Min.X, t+b.Min.Y, r+b.Min.X, bt+b.Min.Y); ok {
			n++
		}
	}
	return n
}

// 卡片外框高/宽(2560×1440 实测 702/427; 游戏界面等比缩放)
const cardAspect = 1.644

// snapCardRect 按估算矩形附近的金色外框修正卡片位置: 左/右/上边取「外暗内亮」最强的那条线(多行/多列平均),
// 下边有两层边框不好认, 用上边 + 宽 × 比例推。卡片在动画中/边缘不清楚时(对比度不够、尺寸不合理)保留估算值。
// (估算是由名字文字中心推的, 实测整排卡比屏幕中线偏右约 7 像素, 框会偏)
func snapCardRect(img *image.RGBA, l, t, r, b int) (int, int, int, int, bool) {
	bd := img.Bounds()
	w, h := r-l, b-t
	d := w / 10 // 搜索范围: 估算边 ±10% 卡宽
	if w < 60 || h < 100 || l-d-4 < bd.Min.X || r+d+4 >= bd.Max.X || t-d-4 < bd.Min.Y || t+d+4 >= bd.Max.Y || t+h*60/100+4 >= bd.Max.Y {
		return l, t, r, b, false
	}
	lum := func(x, y int) int {
		o := img.PixOffset(x, y)
		return (int(img.Pix[o])*30 + int(img.Pix[o+1])*59 + int(img.Pix[o+2])*11) / 100
	}
	// 竖线: sign=+1 时右侧(卡内)比左侧亮
	vert := func(x, sign int) int {
		s, n := 0, 0
		for y := t + h*15/100; y < t+h*60/100; y += 4 {
			s += sign * (lum(x+1, y) + lum(x+2, y) + lum(x+3, y) - lum(x-1, y) - lum(x-2, y) - lum(x-3, y))
			n++
		}
		return s / (3 * n)
	}
	horiz := func(y int) int { // 上边: 下侧(卡内)比上侧亮
		s, n := 0, 0
		for x := l + w*15/100; x < r-w*15/100; x += 4 {
			s += lum(x, y+1) + lum(x, y+2) + lum(x, y+3) - lum(x, y-1) - lum(x, y-2) - lum(x, y-3)
			n++
		}
		return s / (3 * n)
	}
	best := func(from, to int, f func(int) int) (int, int) {
		bi, bs := from, math.MinInt32
		for i := from; i <= to; i++ {
			if s := f(i); s > bs {
				bi, bs = i, s
			}
		}
		return bi, bs
	}
	nl, sl := best(l-d, l+d, func(x int) int { return vert(x, 1) })
	nr, sr := best(r-d, r+d, func(x int) int { return vert(x, -1) })
	nt, st := best(t-d, t+d, horiz)
	nw := nr - nl
	if sl < 20 || sr < 20 || st < 30 || nw < w*92/100 || nw > w*108/100 {
		return l, t, r, b, false
	}
	nb := nt + int(float64(nw)*cardAspect+0.5)
	if nb >= bd.Max.Y {
		return l, t, r, b, false
	}
	return nl, nt, nr, nb, true
}

// cardTextBottom 卡片下半部分最后一行亮字(白/金色描述文字)的 y(截图坐标); 找不到返回卡高 60% 处
func cardTextBottom(img *image.RGBA, l, t, r, b int) int {
	bd := img.Bounds()
	h, w := b-t, r-l
	x0, x1 := l+w*12/100, r-w*12/100
	y0, y1 := t+h*55/100, b-h*6/100
	last := t + h*60/100
	for y := y0; y < y1; y++ {
		n := 0
		for x := x0; x < x1; x++ {
			px, py := bd.Min.X+x, bd.Min.Y+y
			if px < bd.Min.X || py < bd.Min.Y || px >= bd.Max.X || py >= bd.Max.Y {
				continue
			}
			i := img.PixOffset(px, py)
			R, G, B := int(img.Pix[i]), int(img.Pix[i+1]), int(img.Pix[i+2])
			if (R*30+G*59+B*11)/100 > 175 {
				n++
			}
		}
		if n >= 3 && n < (x1-x0)*6/10 { // 大片亮色是卡面美术, 不算文字
			last = y
		}
	}
	return last
}

func scanImageRaw(img *image.RGBA, useOCR, wide bool) (scanResult, [3]bool) {
	var fresh [3]bool
	if blackFrame(img) {
		return scanResult{reason: "截图是黑屏(游戏可能是独占全屏, 请改成无边框或窗口)"}, fresh
	}
	var why string
	var near bool
	if useOCR {
		r, fr := scanBands(img)
		if r.ok || r.ocrFail || r.special != "" { // 选属性/五杀技能卡: 认得出是什么界面, 不再整块兜底(兜底会把「属性锻造器」凑成别的卡)
			return r, fr
		}
		why, near = r.reason, r.near
		if r.near {
			fresh = fr
			if !wide {
				return r, fr
			}
		}
		if !wide {
			return r, fr
		}
		r2 := scanByOCR(img)
		if r2.ok {
			for _, c := range r2.choices {
				if c.Slot >= 0 && c.Slot < 3 {
					fresh[c.Slot] = true
				}
			}
			return r2, fresh
		}
		if !r2.ocrFail && geo().Source != "calibrated" {
			r.reason = why
			return r, fresh
		}
	}
	r := scanByIcons(img, useOCR)
	if !r.ok && why != "" {
		r.reason = why + "; " + r.reason
	}
	r.near = r.near || near
	if r.ok {
		for i := range r.choices {
			fresh[i] = true
		}
	}
	return r, fresh
}

// blackFrame 截图几乎全黑(独占全屏时 GDI 截不到画面)
func blackFrame(img *image.RGBA) bool {
	b := img.Bounds()
	sum, n := 0.0, 0
	for y := b.Min.Y; y < b.Max.Y; y += 16 {
		for x := b.Min.X; x < b.Max.X; x += 16 {
			o := img.PixOffset(x, y)
			sum += lum(img.Pix[o : o+3])
			n++
		}
	}
	return n > 0 && sum/float64(n) < 3
}

// scanByIcons 图标模板路线(依赖预设/校准的卡片位置)
func scanByIcons(img *image.RGBA, useOCR bool) scanResult {
	var res scanResult
	if len(augTmpls) == 0 {
		res.reason = augTmplErr
		return res
	}
	b := img.Bounds()
	W, H := float64(b.Dx()), float64(b.Dy())
	res.w, res.h = b.Dx(), b.Dy()
	g := geo()
	ig := newInteg(img)
	size, R := g.Size*H, g.Search*H
	if g.Source == "calibrated" { // 校准过的位置很准, 小范围搜就够, 省 CPU
		R = math.Min(R, 0.022*H)
	}
	keys := map[string]bool{}
	for i := 0; i < 3; i++ {
		ex := g.Mid*W + float64(i-1)*g.DX*H
		ey := g.Y * H
		res.hits[i] = matchSlot(ig, ex, ey, size, R)
		h := res.hits[i]
		if h.tmpl == nil || h.score < g.Accept {
			res.reason = fmt.Sprintf("第 %d 张卡没认出来(相似度 %.2f < %.2f)", i+1, math.Max(h.score, 0), g.Accept)
			return res
		}
		keys[h.tmpl.iconKey] = true
	}
	// 几何一致性: 三个图标同一水平线、间距相等、大小一致
	h0, h1, h2 := res.hits[0], res.hits[1], res.hits[2]
	if avg := (h0.score + h1.score + h2.score) / 3; avg < g.Accept+0.08 {
		res.reason = fmt.Sprintf("三张卡整体相似度偏低(%.2f)", avg)
		return res
	}
	tolY := 0.02 * H
	if math.Abs(h0.y-h1.y) > tolY || math.Abs(h2.y-h1.y) > tolY {
		res.reason = "三个图标不在同一水平线"
		return res
	}
	if d1, d2 := h1.x-h0.x, h2.x-h1.x; d1 <= 0 || d2 <= 0 || math.Abs(d1-d2) > 0.03*H {
		res.reason = "三个图标间距不一致"
		return res
	}
	if math.Abs(h0.size-h2.size) > 0.15*h1.size {
		res.reason = "三个图标大小不一致"
		return res
	}
	if len(keys) < 2 {
		res.reason = "三张卡是同一个图标(大概不是三选一界面)"
		return res
	}
	res.ok = true
	me := session.MyChamp()
	res.champ = me
	var byOCR [3]string
	if useOCR {
		byOCR, res.ocrText = ocrCards(img, res.hits)
	}
	for i := 0; i < 3; i++ {
		h := res.hits[i]
		var ch augChoice
		if byOCR[i] != "" {
			ch = augChoiceOf(byOCR[i], me)
			ch.By = "ocr"
		} else {
			ids := append([]string(nil), h.tmpl.ids...)
			for _, t := range h.close {
				ids = append(ids, t.ids...)
			}
			ch = pickAmongAlts(ids, me)
			ch.By = "icon"
		}
		ch.Slot, ch.Score, ch.Margin = i, round3(h.score), round3(h.id-h.second)
		ch.PX, ch.PY = int(h.x), int(h.y+h.size*0.85)
		ch.PW, ch.PH = int(h.size*1.6), int(math.Max(14, h.size*0.3))
		res.choices = append(res.choices, ch)
	}
	markBest(res.choices)
	return res
}

// ocrCards 截三张卡所在的横条做 OCR, 按 x 坐标把文字行分给最近的卡, 每张卡取最像强化名的一行
// 同一个界面(图标签名不变)只 OCR 一次
var ocrCache struct {
	sync.Mutex
	sig string
	ids [3]string
	at  time.Time
}

func ocrCards(img *image.RGBA, hits [3]slotHit) ([3]string, []string) {
	var out [3]string
	var dbg []string
	sig := ""
	for _, h := range hits {
		sig += h.tmpl.iconKey + "|"
	}
	ocrCache.Lock()
	if ocrCache.sig == sig && time.Since(ocrCache.at) < 4*time.Second {
		out = ocrCache.ids
		ocrCache.Unlock()
		return out, []string{"(缓存)"}
	}
	ocrCache.Unlock()
	b := img.Bounds()
	H := float64(b.Dy())
	half := (hits[2].x - hits[0].x) * 0.8
	x0, x1 := int(hits[1].x-half), int(hits[1].x+half)
	y0, y1 := int(hits[1].y-0.16*H), int(hits[1].y+0.2*H)
	rc := image.Rect(x0, y0, x1, y1).Intersect(b)
	if rc.Dx() < 50 || rc.Dy() < 50 {
		return out, nil
	}
	scale := 1
	if H < 1300 && rc.Dx()*2 < 4000 { // 1080p 及以下放大一倍, OCR 对小字更稳
		scale = 2
	}
	if rc.Dx()*scale > 9000 || rc.Dy()*scale > 9000 { // OCR 引擎有最大边长限制
		return out, []string{"截图区域过大"}
	}
	crop := image.NewRGBA(image.Rect(0, 0, rc.Dx()*scale, rc.Dy()*scale))
	for y := 0; y < crop.Bounds().Dy(); y++ {
		for x := 0; x < crop.Bounds().Dx(); x++ {
			so := img.PixOffset(rc.Min.X+x/scale, rc.Min.Y+y/scale)
			do := crop.PixOffset(x, y)
			copy(crop.Pix[do:do+4], img.Pix[so:so+4])
		}
	}
	lines, err := ocrImage(crop)
	if err != nil {
		return out, []string{"OCR 失败: " + err.Error()}
	}
	// 逐字按 x 分给最近的卡, 同一行同一张卡的字按 x 顺序拼起来
	type key struct{ line, slot int }
	type part struct {
		x int
		t string
	}
	groups := map[key][]part{}
	for _, wd := range lines {
		cx := float64(rc.Min.X) + (float64(wd.X)+float64(wd.W)/2)/float64(scale)
		slot, dmin := 0, math.MaxFloat64
		for i, h := range hits {
			if d := math.Abs(cx - h.x); d < dmin {
				slot, dmin = i, d
			}
		}
		if dmin > half/1.6 {
			continue
		}
		k := key{wd.L, slot}
		groups[k] = append(groups[k], part{wd.X, wd.T})
	}
	var best [3]float64
	for k, ps := range groups {
		sort.Slice(ps, func(a, b int) bool { return ps[a].x < ps[b].x })
		var sb strings.Builder
		for _, p := range ps {
			sb.WriteString(p.t)
		}
		dbg = append(dbg, fmt.Sprintf("卡%d: %s", k.slot+1, sb.String()))
		id, sim := matchAugName(sb.String(), hits[k.slot].topIDs)
		if id != "" && !hits[k.slot].topIDs[id] && sim < 0.85 {
			continue // 和图标完全对不上的名字(可能是描述里的字)要求更高的相似度
		}
		if id != "" && sim > best[k.slot] {
			out[k.slot], best[k.slot] = id, sim
		}
	}
	if out[0] != "" && out[1] != "" && out[2] != "" { // 三张都读出来才缓存
		ocrCache.Lock()
		ocrCache.sig, ocrCache.ids, ocrCache.at = sig, out, time.Now()
		ocrCache.Unlock()
	}
	sort.Strings(dbg)
	return out, dbg
}

func round3(f float64) float64 { return math.Round(f*1000) / 1000 }

// pickAmongAlts 只靠图标、对应多个可能强化时: 取图标分最高的(ids 已按图标分排序), 其余列为可能项。
// 不按 tier 挑(否则会把一个差强化"认成"强的再推荐它); 有名字不同的候选时标记为不确定。
func pickAmongAlts(ids []string, champ int) augChoice {
	ch := augChoiceOf(ids[0], champ)
	seen := map[string]bool{ch.Name: true}
	for _, id := range ids[1:] {
		x := augChoiceOf(id, champ)
		if !seen[x.Name] {
			seen[x.Name] = true
			ch.Alts = append(ch.Alts, x.Name)
		}
	}
	ch.Ambig = len(ch.Alts) > 0
	return ch
}

func augChoiceOf(id string, champ int) augChoice {
	ch := augChoice{ID: id, Icon: "/aug/icon?id=" + id}
	if m := augByID[id]; m != nil {
		ch.Name, ch.Rarity = m.Name, m.Rarity
	}
	if db := curDB(); db != nil {
		if a := db.Augments[id]; a != nil {
			ch.Name, ch.Rarity, ch.GTier, ch.Desc = a.Name, a.Rarity, a.Tier, a.Desc
		}
		if c := db.byID[champ]; c != nil {
			ch.Tier = c.Aug[id]
			if c.ABase > 0 {
				ch.Mean = c.ABase
				ch.Prior, ch.Est, ch.SD = augEstimate(c, db, id)
				if w, ok := c.AWR[id]; ok {
					ch.WR, ch.N = w[0], int(w[1])
				}
				if w, ok := c.MWR[id]; ok {
					ch.N += int(w[1])
				}
			}
		}
	}
	if ch.Name == "" {
		ch.Name = "#" + id
	}
	return ch
}

// augEstimate 本英雄选这张海克斯的估计胜率和不确定度(gendb 合并 aramgg + arammeta 两来源算好存在库里):
//
//	估计 = 英雄基准(国服英雄胜率) + 加成; 加成 = 档位先验 + 两来源数据按精度合并后的修正
//	先验 = 英雄基准 + AugTierOff[iesdev 本英雄档位](写理由用)
//
// 库里没有这张卡的估计(既没样本也没档位)返回 0(无数据)
func augEstimate(c *dbChamp, db *recoDB, id string) (prior, est, sd float64) {
	e, ok := c.AEst[id]
	if !ok || c.ABase <= 0 {
		return 0, 0, 0
	}
	prior = clampP(c.ABase + db.AugTierOff[strconv.Itoa(c.Aug[id])])
	return prior, clampP(e[0]), e[1]
}

// clampP 胜率限制在 (1%, 99%), 防止异常数据显示成 102% 或开方出 NaN
func clampP(p float64) float64 { return math.Max(0.01, math.Min(0.99, p)) }

// augSD 估计胜率的不确定度(库里的后验 sd; 只是固定模型参数下的条件误差)
func augSD(c augChoice) float64 {
	if c.SD > 0 {
		return c.SD
	}
	return 0.015 // 没有 sd 的旧数据: 按两三百局的量级
}

// augRank 越小越好(只在三张都没有胜率数据时用): 本英雄 tier 优先(同档时全局 tier 高的优先),
// 没有则用全局 tier(打 0.5 折扣), 最后按稀有度
func augRank(c augChoice) float64 {
	r := 9.0
	if c.Tier > 0 {
		r = float64(c.Tier) + 0.3
		if c.GTier > 0 {
			r = float64(c.Tier) + 0.08*float64(c.GTier) // 最多 +0.4, 不会跨到下一档
		}
	} else if c.GTier > 0 {
		r = float64(c.GTier) + 0.5
	}
	switch c.Rarity {
	case "prismatic":
		r -= 0.02
	case "gold":
		r -= 0.01
	}
	return r
}

// markBest 推荐卡: 有本英雄胜率数据时按估计胜率(Est)选; 否则按档位(augRank)。
// 覆盖层的推荐理由按同一结果解释(gui_ingame.go augReason)。
func markBest(cs []augChoice) {
	best := -1
	byEst := false
	for _, c := range cs {
		byEst = byEst || (!c.Ambig && c.Est > 0)
	}
	for i := range cs {
		c := cs[i]
		if c.Ambig || (byEst && c.Est <= 0) || (!byEst && c.Tier == 0 && c.GTier == 0) {
			continue
		}
		switch {
		case best < 0:
			best = i
		case byEst && c.Est != cs[best].Est:
			if c.Est > cs[best].Est {
				best = i
			}
		case augRank(c) < augRank(cs[best]):
			best = i
		}
	}
	if best >= 0 {
		cs[best].Best = true
	}
}

func augResetGeometry() augGeometry {
	augGeoMu.Lock()
	augGeo = augGeoDefault
	augGeoMu.Unlock()
	_ = os.Remove(augGeoFile())
	return geo()
}

func augSaveGeometry(g augGeometry) augGeometry {
	g.V, g.Source = 2, "calibrated"
	augGeoMu.Lock()
	augGeo = g
	augGeoMu.Unlock()
	_ = atomicfile.WriteJSON(augGeoFile(), g, "  ")
	logf("aug: 保存校准几何 %+v", g)
	return g
}

func augAssetIcon(id string) ([]byte, error) {
	return augAssets.ReadFile("assets/augicons/" + filepath.Base(id) + ".png")
}

func augTemplateCounts() (tmpls, byID int) {
	return len(augTmpls), len(augByID)
}
