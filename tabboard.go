// tabboard.go — 按 Tab 的计分板: 认出自己那一行, 读出自己已选的海克斯
//
// 为什么: 三选一「选了哪张」靠鼠标点击几乎记不到(游戏以管理员身份运行时读不到鼠标), 组合/搭配/按已选调整出装都没生效过。
// 计分板每行有这个玩家的海克斯格, 玩家阵亡时常按 Tab 看装备, 顺带就能读到。
//
// 位置来自游戏 UI 配置(kiwiscoreboard/uibase): 源分辨率 1600×1200, 锚点居中, 不受界面缩放影响(IgnoreGlobalScale);
// 每行 84 高; 头像左上 (279 或镜像布局 668 | 877, 357) 边长 55; 海克斯格区域左上 (52 | 1452, 350),
// 30×30 一格、间隔 3, 一行 3 格共两行。10-18 用一张 2560×1440 实战截图核对过(图标中心比算的低约 3 源像素, 搜索半径盖得住)。
//
// 认自己那一行(也就是「计分板开着」的判断): 本英雄 ddragon 头像的亮度网格(圆形遮罩, 避开右下等级、左下小圆点)
// 和每个头像位相关, 最高的 ≥0.6 且比其它行高 0.25 才算。阵亡变灰、复活倒计时压在上面也认得出(实测 0.93, 其它行 ≤0.23);
// 计分板没开时这些位置是游戏画面, 不会这么高。
//
// 认海克斯: 很多海克斯共用中间图案(同类卡只有外圈装饰不同), 只看图标常分不清。自己的海克斯一定是本局三选一里出现过的卡,
// 所以先在「这一格对应的那一屏」的卡里比, 不行再在本局见过的所有卡里比(整图细网格相关 - 色度惩罚);
// 最高的比第二高的(另一张图标)多 0.04、且不比全部图标里最像的低 0.08(否则多半是没见过的卡)才算认出。
// 同一格两次读到同一张才采信; 格子顺序 = 选取顺序。读不准的格子就是未知, 不猜。
package main

import (
	"image"
	"image/draw"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	sbSrcW, sbSrcH = 1600.0, 1200.0
	sbRowH         = 84.0
	sbPortSize     = 55.0
	sbPortY        = 357.0
	sbAugY         = 350.0
	sbAugCell      = 33.0 // 30 + 间隔 3
	sbAugSize      = 30.0
	sbPortN        = 16
	sbSlots        = 5
)

// 头像位(源坐标左上 x): 左队普通布局 / 左队镜像布局 / 右队
var sbPortX = []struct {
	team int
	x    float64
}{{0, 279}, {0, 668}, {1, 877}}

var sbAugX = [2]float64{52, 1452} // 两队海克斯格区域左上 x(镜像布局不变)

func sbScale(W, H int) float64 { return math.Min(float64(W)/sbSrcW, float64(H)/sbSrcH) }

// sbPt 计分板源坐标 → 截图像素
func sbPt(W, H int, x, y float64) (float64, float64) {
	s := sbScale(W, H)
	return float64(W)/2 + (x-sbSrcW/2)*s, float64(H)/2 + (y-sbSrcH/2)*s
}

// sbPortMask 头像比对用的格子: 圆内, 避开右下角等级圆标和左下角小圆点
var sbPortMask = func() []bool {
	m := make([]bool, sbPortN*sbPortN)
	for j := 0; j < sbPortN; j++ {
		for i := 0; i < sbPortN; i++ {
			u, v := (float64(i)+0.5)/sbPortN-0.5, (float64(j)+0.5)/sbPortN-0.5
			m[j*sbPortN+i] = math.Hypot(u, v) <= 0.42 && !(u > 0.1 && v > 0.1) && !(u < -0.1 && v > 0.15)
		}
	}
	return m
}()

// lumGrid 方块(左上 x0,y0, 边长 size)切 n×n 格的平均亮度; 出界返回 nil
func lumGrid(img *image.RGBA, x0, y0, size float64, n int) []float64 {
	b := img.Bounds()
	if x0 < 0 || y0 < 0 || x0+size > float64(b.Dx()) || y0+size > float64(b.Dy()) || size < float64(n) {
		return nil
	}
	out := make([]float64, n*n)
	for j := 0; j < n; j++ {
		ya, yb := int(y0+size*float64(j)/float64(n)), int(y0+size*float64(j+1)/float64(n))
		for i := 0; i < n; i++ {
			xa, xb := int(x0+size*float64(i)/float64(n)), int(x0+size*float64(i+1)/float64(n))
			var s float64
			cnt := 0
			for y := ya; y < yb; y++ {
				o := img.PixOffset(b.Min.X+xa, b.Min.Y+y)
				for x := xa; x < xb; x++ {
					s += 0.299*float64(img.Pix[o]) + 0.587*float64(img.Pix[o+1]) + 0.114*float64(img.Pix[o+2])
					o += 4
					cnt++
				}
			}
			if cnt > 0 {
				out[j*n+i] = s / float64(cnt)
			}
		}
	}
	return out
}

// maskedNorm 取遮罩内的格子, 零均值、单位长度; 几乎没有起伏返回 nil
func maskedNorm(g []float64, mask []bool) []float64 {
	if g == nil {
		return nil
	}
	var v []float64
	var mean float64
	for i, ok := range mask {
		if ok {
			v = append(v, g[i])
			mean += g[i]
		}
	}
	mean /= float64(len(v))
	var norm float64
	for i := range v {
		v[i] -= mean
		norm += v[i] * v[i]
	}
	if norm < 1e-6 {
		return nil
	}
	norm = math.Sqrt(norm)
	for i := range v {
		v[i] /= norm
	}
	return v
}

func dotf(a, b []float64) float64 {
	if len(a) != len(b) {
		return -1
	}
	var s float64
	for i := range a {
		s += a[i] * b[i]
	}
	return s
}

// ---------- 英雄头像模板缓存 ----------

var tabPortrait struct {
	sync.Mutex
	vecs map[int][]float64
}

// tabChampVec 指定英雄头像的比对向量; 图还没下载好返回 nil(后台下载, 下一帧再看)
func tabChampVec(champ int) []float64 {
	if champ <= 0 {
		return nil
	}
	tabPortrait.Lock()
	if v := tabPortrait.vecs[champ]; v != nil {
		tabPortrait.Unlock()
		return v
	}
	tabPortrait.Unlock()
	c := champByID(champ)
	if c == nil || c.Key == "" {
		return nil
	}
	raw := rawIcon(champSrc(c))
	if raw == nil {
		return nil
	}
	rgba := image.NewRGBA(raw.Bounds())
	draw.Draw(rgba, rgba.Bounds(), raw, raw.Bounds().Min, draw.Src)
	b := rgba.Bounds()
	v := maskedNorm(lumGrid(rgba, 0, 0, float64(min(b.Dx(), b.Dy())), sbPortN), sbPortMask)
	if v == nil {
		return nil
	}
	tabPortrait.Lock()
	if tabPortrait.vecs == nil {
		tabPortrait.vecs = map[int][]float64{}
	}
	tabPortrait.vecs[champ] = v
	tabPortrait.Unlock()
	return v
}

// rawIcon 原图(没加载就后台加载, 返回 nil)
func rawIcon(src string) image.Image {
	imgCache.Lock()
	defer imgCache.Unlock()
	if im := imgCache.raw[src]; im != nil {
		return im
	}
	if iconLoadDueLocked(src) {
		imgCache.loading[src] = true
		go loadIcon(src)
	}
	return nil
}

// ---------- 找自己那一行 ----------

type sbRow struct {
	team, row int
	px        float64 // 头像位源坐标 x(区分普通/镜像布局)
}

// tabFindSelf 计分板开着且认出自己那一行时返回 ok
func tabFindSelf(img *image.RGBA, tv []float64) (me sbRow, best, second float64, ok bool) {
	W, H := img.Bounds().Dx(), img.Bounds().Dy()
	s := sbScale(W, H)
	size := sbPortSize * s
	type cand struct {
		r     sbRow
		x, y  float64
		score float64
	}
	var cs []cand
	top := -1.0
	for _, p := range sbPortX {
		for r := 0; r < 5; r++ {
			x, y := sbPt(W, H, p.x, sbPortY+sbRowH*float64(r))
			v := dotf(maskedNorm(lumGrid(img, x, y, size, sbPortN), sbPortMask), tv)
			cs = append(cs, cand{sbRow{p.team, r, p.x}, x, y, v})
			top = math.Max(top, v)
		}
	}
	if top < 0.35 { // 计分板没开(绝大多数帧到这里就结束, 15 个头像位各采一次)
		return me, top, 0, false
	}
	d := math.Max(1, 0.04*size)
	best, second = -1, -1
	for i := range cs { // 细调位置(截图/缩放有一两个像素的出入)
		c := &cs[i]
		for _, dy := range []float64{-d, 0, d} {
			for _, dx := range []float64{-d, 0, d} {
				if dx == 0 && dy == 0 {
					continue
				}
				if v := dotf(maskedNorm(lumGrid(img, c.x+dx, c.y+dy, size, sbPortN), sbPortMask), tv); v > c.score {
					c.score = v
				}
			}
		}
	}
	bi := -1
	for i, c := range cs {
		if c.score > best {
			best, bi = c.score, i
		}
	}
	for i, c := range cs {
		// 同一个人在普通/镜像两种布局的位置不算「另一行」
		if i != bi && !(c.r.team == cs[bi].r.team && c.r.row == cs[bi].r.row) && c.score > second {
			second = c.score
		}
	}
	if best >= 0.6 && best-second >= 0.25 {
		return cs[bi].r, best, second, true
	}
	return me, best, second, false
}

// ---------- 读海克斯格 ----------

type tabSlot struct {
	filled bool    // 不是空格(有图标, 或看不清) —— 空格要「确实是空的」: 格子里面又暗又平
	id     string  // 认出的海克斯(空 = 有东西但认不准)
	score  float64 // 认出那张的分数
	margin float64 // 比第二像的(另一张图标)高多少
	note   string  // 认不准的原因(日志用)
}

// tmplOf 海克斯 id → 图标模板
func tmplOf() map[string]*augTmpl {
	m := make(map[string]*augTmpl, len(augByID))
	for _, t := range augTmpls {
		for _, id := range t.ids {
			m[id] = t
		}
	}
	return m
}

// tabReadAugs 读自己那一行的 5 个海克斯格; screens = 本局每一屏见过的卡(按顺序), seen = 本局见过的全部卡
func tabReadAugs(img *image.RGBA, me sbRow, screens [][]string, reliable bool, seen []string) [sbSlots]tabSlot {
	var out [sbSlots]tabSlot
	if len(augTmpls) == 0 {
		return out
	}
	W, H := img.Bounds().Dx(), img.Bounds().Dy()
	s := sbScale(W, H)
	ax := sbAugX[me.team]
	ay := sbAugY + sbRowH*float64(me.row)
	x0, y0 := sbPt(W, H, ax-10, ay-10)
	x1, y1 := sbPt(W, H, ax+3*sbAugCell+10, ay+2*sbAugCell+14)
	rect := image.Rect(int(x0), int(y0), int(x1)+1, int(y1)+1).Intersect(img.Bounds())
	if rect.Dx() < 20 || rect.Dy() < 20 {
		return out
	}
	sub, ok := img.SubImage(rect).(*image.RGBA)
	if !ok {
		return out
	}
	g := newInteg(sub)
	byID := tmplOf()
	sf := make([]float32, nFine*nFine*3)
	for k := 0; k < sbSlots; k++ {
		col, row := k%3, k/3
		cx, cy := sbPt(W, H, ax+sbAugCell*float64(col)+sbAugSize/2, ay+sbAugCell*float64(row)+sbAugSize/2+3)
		cx -= float64(rect.Min.X)
		cy -= float64(rect.Min.Y)
		h := matchSlot(g, cx, cy, sbAugSize*s, 4*s)
		out[k].filled = true // 先当有东西; 只有确实是空格才算空(认不出图标 ≠ 没有海克斯)
		if h.tmpl == nil || h.score < 0.55 {
			if slotLooksEmpty(sub, cx, cy, sbAugSize*s) {
				out[k].filled = false
			} else {
				out[k].note = "不像空格也认不出图标"
			}
			continue
		}
		// 每张模板在附近几个位置/大小里取最好的分数
		scores := map[*augTmpl]float64{}
		sub := math.Max(1, h.size/24)
		for _, kz := range []float64{0.95, 1.0, 1.05} {
			for _, dy := range []float64{-sub, 0, sub} {
				for _, dx := range []float64{-sub, 0, sub} {
					if !g.sample(h.x+dx, h.y+dy, h.size*kz, nFine, sf) {
						continue
					}
					for _, t := range augTmpls {
						v := zncc(sf, &t.full) - chromaW*chromaDist(sf, &t.full)
						if old, ok := scores[t]; !ok || v > old {
							scores[t] = v
						}
					}
				}
			}
		}
		gBest := -9.0
		for _, v := range scores {
			gBest = math.Max(gBest, v)
		}
		// 先在这一格对应的那一屏里比, 不行再在本局见过的所有卡里比
		var tries [][]string
		if reliable && k < len(screens) {
			tries = append(tries, screens[k])
		}
		if len(seen) > 0 {
			tries = append(tries, seen)
		}
		out[k].note = "本局没见过三选一的卡"
		for _, cands := range tries {
			id, v, margin, note := pickAmong(cands, byID, scores, gBest)
			if id != "" {
				out[k] = tabSlot{filled: true, id: id, score: v, margin: margin}
				break
			}
			out[k].note = note
		}
	}
	return out
}

// slotLooksEmpty 空格里面又暗又平(实测亮度均值 8.6、起伏 <0.6; 有图标的均值 56~103、起伏 46~73)
func slotLooksEmpty(sub *image.RGBA, cx, cy, size float64) bool {
	g := lumGrid(sub, cx-0.3*size, cy-0.3*size, 0.6*size, 6)
	if g == nil {
		return false
	}
	var m, v float64
	for _, x := range g {
		m += x
	}
	m /= float64(len(g))
	for _, x := range g {
		v += (x - m) * (x - m)
	}
	return m < 25 && math.Sqrt(v/float64(len(g))) < 6
}

// pickAmong 在候选卡里挑最像的; 认不准返回空 id 和原因
func pickAmong(cands []string, byID map[string]*augTmpl, scores map[*augTmpl]float64, gBest float64) (string, float64, float64, string) {
	var bestID string
	var bestT *augTmpl
	v1, v2 := -9.0, -9.0
	dup := false
	for _, id := range cands {
		t := byID[id]
		if t == nil {
			continue
		}
		v := scores[t]
		switch {
		case t == bestT:
			if id != bestID {
				dup = true // 两张候选卡共用一张图标
			}
		case v > v1:
			if bestT != nil {
				v2 = math.Max(v2, v1)
			}
			bestID, bestT, v1, dup = id, t, v, false
		case v > v2:
			v2 = v
		}
	}
	switch {
	case bestT == nil:
		return "", 0, 0, "候选卡没有图标"
	case dup:
		return "", 0, 0, "候选卡共用图标"
	case v1 < 0.55:
		return "", 0, 0, "最像的候选也不像"
	case v1 < gBest-0.08:
		return "", 0, 0, "更像一张本局没见过的卡"
	case v1-v2 < 0.04:
		return "", 0, 0, "两张候选太像"
	}
	return bestID, v1, v1 - v2, ""
}

// ---------- 队友/对手保守海克斯识别 + 计分板顶部乐队补认 ----------

const (
	tabOtherMinScore  = 0.72 // 他人行无「本局见过」窄候选, 采用更严格相关门槛
	tabOtherMinMargin = 0.06 // 第一与第二模板的最小领先幅度
)

// tabPlayerAugs 计分板单名其他玩家的保守海克斯识别结果
type tabPlayerAugs struct {
	Team    int      `json:"team"`              // 0 左 / 1 右
	Row     int      `json:"row"`               // 0..4
	ChampID int      `json:"champId,omitempty"` // 匹配到的英雄 ID(0 = 未知英雄但已知敌我)
	Enemy   bool     `json:"enemy"`             // true = 对手, false = 队友
	AugIDs  []string `json:"augIds,omitempty"`  // 唯一图标高置信直认的海克斯 ID
	Tags    []string `json:"tags,omitempty"`    // 保守类别级事实(heal/shield/cc/tank/burst/anti_tank)
}

// tabOtherFacts 计分板其他 9 名玩家的保守海克斯事实快照(供左侧出装提示与 decisions.go 对账)
type tabOtherFacts struct {
	Game      int64           `json:"game,omitempty"`
	Players   []tabPlayerAugs `json:"players,omitempty"`
	EnemyTags map[string]int  `json:"enemyTags,omitempty"`
	AllyTags  map[string]int  `json:"allyTags,omitempty"`
	Hints     []string        `json:"hints,omitempty"`
}

type tabOtherSlot struct {
	key   string   // 命中的模板 iconKey
	augID string   // 唯一图标时为具体海克斯 id; 共用图标时为空
	tags  []string // 单卡或共用图标交集的保守类别标签
}

func tabAugFactTags(id string) []string {
	if kb == nil {
		return nil
	}
	ka := kb.Augments[id]
	if ka == nil {
		return nil
	}
	set := map[string]bool{}
	for _, g := range ka.Gives {
		switch g {
		case "heal", "omnivamp", "lifesteal":
			set["heal"] = true
		case "shield":
			set["shield"] = true
		case "cc":
			set["cc"] = true
		case "hp", "armor", "mr", "revive":
			set["tank"] = true
		case "burst", "execute":
			set["burst"] = true
		case "pct_hp_dmg", "true_dmg":
			set["anti_tank"] = true
		}
	}
	if len(set) == 0 {
		return nil
	}
	out := make([]string, 0, len(set))
	for t := range set {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// tabCommonFactTags 共用同一图标的多张海克斯, 仅当全部活跃候选拥有一致的关键类别时才输出类别事实。
func tabCommonFactTags(ids []string) []string {
	if len(ids) == 0 {
		return nil
	}
	cur := tabAugFactTags(ids[0])
	if len(cur) == 0 {
		return nil
	}
	for _, id := range ids[1:] {
		next := tabAugFactTags(id)
		if len(next) == 0 {
			return nil
		}
		has := map[string]bool{}
		for _, t := range next {
			has[t] = true
		}
		kept := cur[:0]
		for _, t := range cur {
			if has[t] {
				kept = append(kept, t)
			}
		}
		cur = kept
		if len(cur) == 0 {
			return nil
		}
	}
	return cur
}

func tabTemplateActiveIDs(t *augTmpl) []string {
	if t == nil {
		return nil
	}
	db := curDB()
	if db == nil || len(db.Augments) == 0 {
		return slices.Clone(t.ids)
	}
	var out []string
	for _, id := range t.ids {
		if db.Augments[id] != nil {
			out = append(out, id)
		}
	}
	return out
}

// tabClassifyTemplate 将高置信命中的模板转为具体 ID(唯一图标)或保守类别事实(同图交集)。
func tabClassifyTemplate(t *augTmpl) tabOtherSlot {
	if t == nil {
		return tabOtherSlot{}
	}
	ids := tabTemplateActiveIDs(t)
	if len(ids) == 0 {
		return tabOtherSlot{}
	}
	if len(ids) == 1 {
		return tabOtherSlot{key: t.iconKey, augID: ids[0], tags: tabAugFactTags(ids[0])}
	}
	tags := tabCommonFactTags(ids)
	if len(tags) == 0 {
		return tabOtherSlot{}
	}
	return tabOtherSlot{key: t.iconKey, tags: tags}
}

// tabReadOtherRow 保守读取某一非己方行的 5 个海克斯格; 仅超过高门槛与边距的模板才返回(已确认格跳过省 CPU)。
func tabReadOtherRow(img *image.RGBA, team, row int, skip [sbSlots]bool) [sbSlots]tabOtherSlot {
	var out [sbSlots]tabOtherSlot
	if len(augTmpls) == 0 {
		return out
	}
	W, H := img.Bounds().Dx(), img.Bounds().Dy()
	s := sbScale(W, H)
	ax := sbAugX[team]
	ay := sbAugY + sbRowH*float64(row)
	x0, y0 := sbPt(W, H, ax-10, ay-10)
	x1, y1 := sbPt(W, H, ax+3*sbAugCell+10, ay+2*sbAugCell+14)
	rect := image.Rect(int(x0), int(y0), int(x1)+1, int(y1)+1).Intersect(img.Bounds())
	if rect.Dx() < 20 || rect.Dy() < 20 {
		return out
	}
	sub, ok := img.SubImage(rect).(*image.RGBA)
	if !ok {
		return out
	}
	g := newInteg(sub)
	sf := make([]float32, nFine*nFine*3)
	for k := 0; k < sbSlots; k++ {
		if skip[k] {
			continue
		}
		col, rIdx := k%3, k/3
		cx, cy := sbPt(W, H, ax+sbAugCell*float64(col)+sbAugSize/2, ay+sbAugCell*float64(rIdx)+sbAugSize/2+3)
		cx -= float64(rect.Min.X)
		cy -= float64(rect.Min.Y)
		if slotLooksEmpty(sub, cx, cy, sbAugSize*s) {
			continue
		}
		h := matchSlot(g, cx, cy, sbAugSize*s, 4*s)
		if h.tmpl == nil || h.score < tabOtherMinScore-0.08 {
			continue
		}
		// 第一步在定位中心扫全模板取 Top-12, 第二步仅对 Top-12 做微移/微缩放精修(兼顾精度与速度)
		if !g.sample(h.x, h.y, h.size, nFine, sf) {
			continue
		}
		type ts struct {
			t *augTmpl
			v float64
		}
		cands := make([]ts, 0, len(augTmpls))
		scores := make(map[*augTmpl]float64, 16)
		for _, t := range augTmpls {
			v := zncc(sf, &t.full) - chromaW*chromaDist(sf, &t.full)
			cands = append(cands, ts{t, v})
		}
		sort.Slice(cands, func(i, j int) bool { return cands[i].v > cands[j].v })
		topN := min(12, len(cands))
		topTmpls := make([]*augTmpl, 0, topN)
		for i := 0; i < topN; i++ {
			scores[cands[i].t] = cands[i].v
			topTmpls = append(topTmpls, cands[i].t)
		}
		step := math.Max(1, h.size/24)
		for _, kz := range []float64{0.95, 1.0, 1.05} {
			for _, dy := range []float64{-step, 0, step} {
				for _, dx := range []float64{-step, 0, step} {
					if dx == 0 && dy == 0 && kz == 1.0 {
						continue
					}
					if !g.sample(h.x+dx, h.y+dy, h.size*kz, nFine, sf) {
						continue
					}
					for _, t := range topTmpls {
						v := zncc(sf, &t.full) - chromaW*chromaDist(sf, &t.full)
						if old, ok := scores[t]; !ok || v > old {
							scores[t] = v
						}
					}
				}
			}
		}
		var bestT *augTmpl
		v1, v2 := -9.0, -9.0
		for t, v := range scores {
			switch {
			case v > v1:
				v2 = v1
				v1, bestT = v, t
			case v > v2:
				v2 = v
			}
		}
		if bestT == nil || v1 < tabOtherMinScore || v1-v2 < tabOtherMinMargin {
			continue
		}
		out[k] = tabClassifyTemplate(bestT)
	}
	return out
}

// tabMatchTeamRows 用本局已知队友/对手英雄列表匹配某队 5 行的英雄 ID(无误配兜底: 门槛 0.55 且领先 0.15)。
func tabMatchTeamRows(img *image.RGBA, team int, portX float64, cands []int, skipRow int) [5]int {
	var out [5]int
	if len(cands) == 0 {
		return out
	}
	W, H := img.Bounds().Dx(), img.Bounds().Dy()
	s := sbScale(W, H)
	size := sbPortSize * s
	vecs := map[int][]float64{}
	for _, cid := range cands {
		if v := tabChampVec(cid); v != nil {
			vecs[cid] = v
		}
	}
	if len(vecs) == 0 {
		return out
	}
	type pair struct {
		row   int
		cid   int
		score float64
	}
	var all []pair
	rowSecond := [5]float64{-1, -1, -1, -1, -1}
	rowBest := [5]float64{-1, -1, -1, -1, -1}
	rowBestID := [5]int{}
	for r := 0; r < 5; r++ {
		if r == skipRow {
			continue
		}
		x, y := sbPt(W, H, portX, sbPortY+sbRowH*float64(r))
		gv := maskedNorm(lumGrid(img, x, y, size, sbPortN), sbPortMask)
		if gv == nil {
			continue
		}
		for cid, tv := range vecs {
			sc := dotf(gv, tv)
			all = append(all, pair{r, cid, sc})
			if sc > rowBest[r] {
				rowSecond[r] = rowBest[r]
				rowBest[r], rowBestID[r] = sc, cid
			} else if sc > rowSecond[r] {
				rowSecond[r] = sc
			}
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].score > all[j].score })
	usedChamp := map[int]bool{}
	for _, p := range all {
		if out[p.row] != 0 || usedChamp[p.cid] {
			continue
		}
		if p.cid == rowBestID[p.row] && p.score >= 0.55 && p.score-rowSecond[p.row] >= 0.15 {
			out[p.row] = p.cid
			usedChamp[p.cid] = true
		}
	}
	return out
}

func tabBuildOtherHints(players []tabPlayerAugs, enemyTags map[string]int) []string {
	var hints []string
	if n := enemyTags["heal"]; n >= 2 {
		hints = append(hints, "计分板: 敌方已拿 "+itoa(n)+" 个治疗系海克斯, 注意重伤")
	} else if n == 1 {
		for _, p := range players {
			if p.Enemy && len(p.AugIDs) > 0 && slices.Contains(p.Tags, "heal") {
				who := "敌方"
				if p.ChampID > 0 {
					if nm := champDisplay(p.ChampID); nm != "" {
						who = "敌方" + nm
					}
				}
				hints = append(hints, "计分板: "+who+"带治疗海克斯, 注意重伤")
				break
			}
		}
	}
	if n := enemyTags["shield"]; n >= 2 {
		hints = append(hints, "计分板: 敌方已拿 "+itoa(n)+" 个护盾系海克斯, 可考虑破盾")
	}
	if n := enemyTags["cc"]; n >= 2 {
		hints = append(hints, "计分板: 敌方已拿 "+itoa(n)+" 个控制系海克斯, 注意韧性")
	}
	if n := enemyTags["tank"]; n >= 2 {
		hints = append(hints, "计分板: 敌方已拿 "+itoa(n)+" 个坦度海克斯, 注意穿透")
	}
	return hints
}

func tabBuildOtherFactsLocked(game int64) tabOtherFacts {
	out := tabOtherFacts{
		Game:      game,
		EnemyTags: map[string]int{},
		AllyTags:  map[string]int{},
	}
	if tabState.game != game || !tabState.haveMe {
		return out
	}
	for team := 0; team < 2; team++ {
		enemy := team != tabState.meTeam
		for row := 0; row < 5; row++ {
			if team == tabState.meTeam && row == tabState.meRow {
				continue
			}
			var augIDs []string
			tagSet := map[string]bool{}
			seenAug := map[string]bool{}
			for k := 0; k < sbSlots; k++ {
				sl := tabState.otherConf[team][row][k]
				if sl.key == "" {
					continue
				}
				if sl.augID != "" && !seenAug[sl.augID] {
					seenAug[sl.augID] = true
					augIDs = append(augIDs, sl.augID)
				}
				for _, t := range sl.tags {
					if enemy {
						out.EnemyTags[t]++
					} else {
						out.AllyTags[t]++
					}
					tagSet[t] = true
				}
			}
			if len(augIDs) == 0 && len(tagSet) == 0 {
				continue
			}
			tags := make([]string, 0, len(tagSet))
			for t := range tagSet {
				tags = append(tags, t)
			}
			sort.Strings(tags)
			out.Players = append(out.Players, tabPlayerAugs{
				Team:    team,
				Row:     row,
				ChampID: tabState.rowChamps[team][row],
				Enemy:   enemy,
				AugIDs:  augIDs,
				Tags:    tags,
			})
		}
	}
	out.Hints = tabBuildOtherHints(out.Players, out.EnemyTags)
	return out
}

// tabOtherAugFacts 线程安全深拷贝读接口, 供左侧覆层提示与赛后对账使用。
func tabOtherAugFacts(game int64) tabOtherFacts {
	tabState.Lock()
	defer tabState.Unlock()
	if game == 0 || tabState.game != game {
		return tabOtherFacts{}
	}
	return tabBuildOtherFactsLocked(game)
}

var (
	tabHLBusy atomic.Bool
	tabHLLast atomic.Int64
)

// matchHeadlinerTabStrict 计分板顶部高门槛乐队识别: 要求命中至少 2 组独立关键词(如乐队名+规则), 或由调用方做两帧一致确认。
func matchHeadlinerTabStrict(text string) (band string, strong bool) {
	band = matchHeadliner(text)
	if band == "" {
		return "", false
	}
	info := headlinerInfo(band)
	if info == nil {
		return "", false
	}
	hits := 0
	for _, grp := range info.Keys {
		all := true
		for _, k := range grp {
			all = all && strings.Contains(text, k)
		}
		if all {
			hits++
		}
	}
	return band, hits >= 2
}

// tabHeadlinerObserve 开局漏认乐队时, 按 Tab 顺便 OCR 计分板中上方乐队区域补认(异步限频, 高阈值防误认)。
func tabHeadlinerObserve(img *image.RGBA, game int64) {
	if img == nil || game == 0 || headlinerNow() != "" {
		return
	}
	if time.Now().UnixMilli()-tabHLLast.Load() < 2000 {
		return
	}
	if !tabHLBusy.CompareAndSwap(false, true) {
		return
	}
	tabHLLast.Store(time.Now().UnixMilli())
	go func() {
		defer tabHLBusy.Store(false)
		if headlinerNow() != "" || session.GameID() != game {
			return
		}
		W, H := img.Bounds().Dx(), img.Bounds().Dy()
		x0, y0 := sbPt(W, H, 460, 180)
		x1, y1 := sbPt(W, H, 1140, 345)
		rc := image.Rect(int(x0), int(y0), int(x1), int(y1)).Add(img.Bounds().Min).Intersect(img.Bounds())
		if rc.Dx() < 60 || rc.Dy() < 24 {
			return
		}
		words, err := ocrImage(cropScale(img, rc, 1))
		if err != nil || len(words) == 0 {
			return
		}
		var sb strings.Builder
		line := -1
		for _, w := range words {
			if w.L != line && line >= 0 {
				sb.WriteByte(' ')
			}
			line = w.L
			sb.WriteString(w.T)
		}
		band, strong := matchHeadlinerTabStrict(sb.String())
		if band == "" {
			return
		}
		now := time.Now()
		confirm := strong
		tabState.Lock()
		if tabState.game == game {
			if !confirm && tabState.hlPend == band && now.Sub(tabState.hlPendAt) <= 20*time.Second {
				confirm = true
			}
			tabState.hlPend, tabState.hlPendAt = band, now
		}
		tabState.Unlock()
		if confirm {
			headlinerInferForGame(game, band, "计分板顶部")
		}
	}()
}

// ---------- 局内状态 ----------

var tabState struct {
	sync.Mutex
	game      int64
	lastRead  time.Time
	shot      bool // 本局存过计分板截图
	failShot  bool
	pend      [sbSlots]string // 上一次读到的(待确认); 中间读不准就清掉
	pendAt    [sbSlots]time.Time
	picks     [sbSlots]string // 确认过的(每格的海克斯本局不会变)
	reads     int             // 本局读过几次计分板(诊断汇总用)
	noted     map[string]bool
	haveMe    bool
	meTeam    int
	meRow     int
	rowChamps [2][5]int
	otherPend [2][5][sbSlots]tabOtherSlot
	otherAt   [2][5][sbSlots]time.Time
	otherConf [2][5][sbSlots]tabOtherSlot
	hlPend    string
	hlPendAt  time.Time
}

const tabPendKeep = 10 * time.Second // 两次读数最多隔多久还算「连续两次」

// tabObserve 自动扫描每一帧顺便看一眼: 计分板开着就读自己与其他 9 人的海克斯格(三选一开着时不看)
func tabObserve(img *image.RGBA) {
	sn := session.Snapshot()
	game, champ := sn.GameID, sn.MyChamp
	if champ <= 0 || img == nil {
		return
	}
	W, H := img.Bounds().Dx(), img.Bounds().Dy()
	if W < 800 || H < 600 {
		return
	}
	tabState.Lock()
	if tabState.game != game {
		tabState.game, tabState.lastRead, tabState.shot, tabState.failShot = game, time.Time{}, false, false
		tabState.pend, tabState.pendAt, tabState.picks = [sbSlots]string{}, [sbSlots]time.Time{}, [sbSlots]string{}
		tabState.reads, tabState.noted = 0, map[string]bool{}
		tabState.haveMe, tabState.meTeam, tabState.meRow = false, 0, 0
		tabState.rowChamps = [2][5]int{}
		tabState.otherPend, tabState.otherAt, tabState.otherConf = [2][5][sbSlots]tabOtherSlot{}, [2][5][sbSlots]time.Time{}, [2][5][sbSlots]tabOtherSlot{}
		tabState.hlPend, tabState.hlPendAt = "", time.Time{}
	}
	recent := time.Since(tabState.lastRead) < 900*time.Millisecond
	tabState.Unlock()
	if recent {
		return
	}
	tv := tabChampVec(champ)
	if tv == nil {
		return
	}
	me, best, second, ok := tabFindSelf(img, tv)
	if !ok {
		return
	}
	tabRelicObserve(img, game)     // 顶部的血包计时(tabrelic.go)
	tabHeadlinerObserve(img, game) // 乐队未知时顺带补认计分板顶部乐队
	screens, reliable, seen := screenCards()
	slots := tabReadAugs(img, me, screens, reliable, seen)

	// 同步保守扫描其他 9 名玩家的行归属与海克斯格
	leftPortX := 279.0
	if me.team == 0 && me.px == 668 {
		leftPortX = 668.0
	}
	var rowChamps [2][5]int
	if me.team == 0 {
		rowChamps[0] = tabMatchTeamRows(img, 0, leftPortX, sn.Ally, me.row)
		rowChamps[1] = tabMatchTeamRows(img, 1, 877, sn.Enemy, -1)
	} else {
		rowChamps[0] = tabMatchTeamRows(img, 0, leftPortX, sn.Enemy, -1)
		// 左队若匹配为空, 再试镜像布局 x=668
		matchedLeft := 0
		for _, id := range rowChamps[0] {
			if id != 0 {
				matchedLeft++
			}
		}
		if matchedLeft == 0 {
			rowChamps[0] = tabMatchTeamRows(img, 0, 668, sn.Enemy, -1)
		}
		rowChamps[1] = tabMatchTeamRows(img, 1, 877, sn.Ally, me.row)
	}
	rowChamps[me.team][me.row] = champ

	tabState.Lock()
	var skipOther [2][5][sbSlots]bool
	if tabState.game == game {
		for team := 0; team < 2; team++ {
			for row := 0; row < 5; row++ {
				for k := 0; k < sbSlots; k++ {
					skipOther[team][row][k] = tabState.otherConf[team][row][k].key != ""
				}
			}
		}
	}
	tabState.Unlock()

	var otherReads [2][5][sbSlots]tabOtherSlot
	for team := 0; team < 2; team++ {
		for row := 0; row < 5; row++ {
			if team == me.team && row == me.row {
				continue
			}
			otherReads[team][row] = tabReadOtherRow(img, team, row, skipOther[team][row])
		}
	}

	now := time.Now()
	tabState.Lock()
	if tabState.game != game { // 读的这段时间换了局: 作废
		tabState.Unlock()
		return
	}
	tabState.lastRead = now
	tabState.reads++
	tabState.haveMe, tabState.meTeam, tabState.meRow = true, me.team, me.row
	for team := 0; team < 2; team++ {
		for row := 0; row < 5; row++ {
			if rowChamps[team][row] != 0 {
				tabState.rowChamps[team][row] = rowChamps[team][row]
			}
			if team == me.team && row == me.row {
				continue
			}
			for k := 0; k < sbSlots; k++ {
				if tabState.otherConf[team][row][k].key != "" {
					continue
				}
				rd := otherReads[team][row][k]
				if rd.key == "" {
					tabState.otherPend[team][row][k] = tabOtherSlot{}
					continue
				}
				if tabState.otherPend[team][row][k].key == rd.key && now.Sub(tabState.otherAt[team][row][k]) <= tabPendKeep {
					tabState.otherConf[team][row][k] = rd
				}
				tabState.otherPend[team][row][k] = rd
				tabState.otherAt[team][row][k] = now
			}
		}
	}
	first := !tabState.shot
	tabState.shot = true
	var names, unknown []string
	filled, gap := 0, false
	for k, sl := range slots {
		if !sl.filled {
			tabState.pend[k] = ""
			continue
		}
		filled++
		if k > 0 && !slots[k-1].filled {
			gap = true
		}
		if sl.id == "" {
			tabState.pend[k] = "" // 读不准: 「连续两次」从头算
			unknown = append(unknown, itoa(k+1)+":"+sl.note)
			continue
		}
		if tabState.pend[k] == sl.id && now.Sub(tabState.pendAt[k]) <= tabPendKeep && tabState.picks[k] != sl.id {
			if tabState.picks[k] != "" {
				names = append(names, "改 "+augName(tabState.picks[k])+"→")
			}
			tabState.picks[k] = sl.id
			names = append(names, augName(sl.id)+"("+fmtF2(sl.score)+"/+"+fmtF2(sl.margin)+")")
		}
		tabState.pend[k], tabState.pendAt[k] = sl.id, now
	}
	picks := tabState.picks
	failNote := ""
	if len(unknown) > 0 {
		key := strings.Join(unknown, ";")
		if !tabState.noted[key] && len(tabState.noted) < 10 {
			tabState.noted[key] = true
			failNote = key
		}
	}
	wantFailShot := len(unknown) > 0 && !tabState.failShot
	if wantFailShot {
		tabState.failShot = true
	}
	tabState.Unlock()

	side := []string{"左", "右"}[me.team]
	if first {
		logf("tab: 认出计分板, 我在%s边第 %d 行(头像相关 %.2f, 其它行最高 %.2f), 海克斯格 %d 个有东西", side, me.row+1, best, second, filled)
		queueCapture(img, "tab")
	}
	if failNote != "" {
		logf("tab: 有海克斯格认不准 [%s](本局见过 %d 张卡, 第几屏%s可靠)", failNote, len(seen), map[bool]string{true: "", false: "不"}[reliable])
		if wantFailShot {
			queueCapture(img, "tabfail")
		}
	}
	if gap {
		return // 中间有空格: 多半某格被挡住/读错, 这次不更新
	}
	tabMergePicks(game, picks, filled, names)
}

// tabMergePicks 按格子把已选写进会话已选列表(格子顺序 = 选取顺序):
// 前 filled 格有东西; 计分板确认过的格用确认的卡, 没确认的格用点击记录里同一位置的卡(没被别的格用掉时), 都没有就空着。
// 计分板说只有 filled 个, 点击记录里多出来的丢掉(点击记错/没选成)。
func tabMergePicks(game int64, picks [sbSlots]string, filled int, names []string) {
	merged, changed := session.MergeTabPicked(game, picks, filled)
	if changed {
		var ns []string
		for _, id := range merged {
			ns = append(ns, augName(id))
		}
		logf("tab: 已选海克斯(计分板 %d 格有东西) %s; 新认出 %s", filled, strings.Join(ns, " / "), strings.Join(names, " "))
	}
}

func augName(id string) string {
	if db := curDB(); db != nil {
		if a := db.Augments[id]; a != nil && a.Name != "" {
			return a.Name
		}
	}
	if m := augByID[id]; m != nil && m.Name != "" {
		return m.Name
	}
	return id
}

func fmtF2(v float64) string {
	n := int(math.Round(v * 100))
	sign := ""
	if n < 0 {
		sign, n = "-", -n
	}
	return sign + itoa(n/100) + "." + string(rune('0'+n%100/10)) + string(rune('0'+n%10))
}

// tabSummary 本局计分板读取情况(对局结束的诊断汇总用)
func tabSummary() (reads, picks int) {
	tabState.Lock()
	defer tabState.Unlock()
	for _, id := range tabState.picks {
		if id != "" {
			picks++
		}
	}
	return tabState.reads, picks
}
