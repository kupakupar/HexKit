// relic.go — 血包计时(极地大乱斗 / 海克斯大乱斗): 小地图上每个血包的位置贴一个倒计时
//
// 规则: 靠近地图中间的一对 1:45 首次刷新, 靠近两边防御塔的一对 2:30; 被吃后 2.5 秒落光束, 从光束落下起 90 秒重生。
// (10-18 用两张实战截图核对: 按 Tab 时屏幕顶部有游戏自带的 4 个血包计时, 和同一帧小地图上的绿色十字一一对得上;
// 之前按 Wiki「外侧 1:45」理解成远的一对先刷, 是反的。)
// 计分板(Tab)本身就显示这些计时, 是游戏里有的信息, 不属于 Riot 禁止的「游戏客户端里没有的信息」;
// DPM.LOL / Blitz / OP.GG 桌面版都有同类功能(都是闭源, 没有能直接用的开源实现)。
//
// 识别(不读内存; 用三选一识别本来就在截的游戏画面, 不额外截图):
//
//	小地图上的血包是绿色十字。位置/大小按每个人的小地图缩放和地图自己学: 首次刷新前几秒和刷新后几秒,
//	在画面右下/左下角各取几帧「绿度」(G - (R+B)/2)的逐点中位数(滤掉移动的英雄图标), 后减前多出来的两个绿色块就是这一对血包。
//	学到的位置按 分辨率+地图 存进数据目录, 下局开局就能显示首次刷新倒计时; 每局刷新时再核对, 对不上就重学。
//
// 状态: 每帧算每个血包位置「图标区绿度 - 周围一圈绿度」: 接近刷新后的值 = 在, 接近刷新前的值 = 不在, 中间 = 看不清。
//
//	在 → 连续 3 帧(约 1.5 秒)不在: 开始计时, 重生 = 第一次不在的时刻 + 92.5 秒;
//	计时中又看到它在、离重生还早 → 刚才只是被英雄图标挡住, 取消。三选一界面(画面变暗)的帧不用。
package main

import (
	"encoding/json"
	"fmt"
	"image"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"hexkit/internal/atomicfile"
)

const (
	relicRespawn = 92.5 // 被吃后到重生: 2.5 秒光束 + 90 秒
	relicStep    = 2    // 绿度图采样步长(像素)
)

var relicSpawns = []float64{105, 150} // 近中间一对 1:45、远的一对 2:30

type relicSpot struct {
	X, Y   int     // 中心(游戏画面像素坐标)
	R      int     // 图标半径
	Spawn  float64 // 首次刷新(秒)
	FP, FA float64 // 刷新后/前的特征值(图标区绿度 - 周围绿度)
	// 运行时
	state     int // 0 没刷新/不知道 1 在 2 不在(计时中)
	absentN   int
	firstAbs  float64
	respawn   float64
	lastObs   float64 // 上一次有效观察的对局时间(隔太久连续计数作废)
	cached    bool    // 来自上一局存下的位置, 本局还没核对
	learned   bool    // 本局刚学到的(还没和另一批互相印证)
	fallback  bool    // 未学到位置时按标准小地图推算的低置信兜底位置(不落盘, 学到真实位置后自动覆盖)
	tabPend   float64 // 计分板顶部计时读到的、和已有计时对不上的重生时刻(再读到一次一样的才改)
	tabPendAt time.Time
}

type relicSaved struct {
	X, Y, R int
	Spawn   float64
	FP, FA  float64
}

var relic struct {
	sync.Mutex
	game     int64
	key      string // 分辨率+地图
	spots    []*relicSpot
	verified map[float64]bool // 这一局已核对/学过的刷新批次
	pre      map[float64][]relicFrame
	post     map[float64][]relicFrame
	w, h     int
	lastT    float64
	failLog  int  // 本局记过几次认不出的候选
	failShot bool // 本局存过认不出时的截图
	mapN     int  // 地图编号(12 = 嚎哭深渊; 只有它知道两对的比例)
	saveSeq  uint64
}

var (
	relicSaveMu   sync.Mutex
	relicSavedSeq uint64
)

type relicSaveReq struct {
	seq   uint64
	key   string
	spots []relicSaved
}

func relicPrepareSaveLocked(key string, spots []*relicSpot) *relicSaveReq {
	var l []relicSaved
	for _, s := range spots {
		if s == nil || s.fallback {
			continue
		}
		l = append(l, relicSaved{s.X, s.Y, s.R, s.Spawn, math.Round(s.FP), math.Round(s.FA)})
	}
	if len(l) == 0 && len(spots) > 0 { // 全是低置信兜底点位时不覆写磁盘上的已验证缓存
		return nil
	}
	relic.saveSeq++
	return &relicSaveReq{seq: relic.saveSeq, key: key, spots: l}
}

type relicFrame struct {
	regions [2]relicGrid // 0 右下 1 左下
}

type relicGrid struct {
	x0, y0, gw, gh int
	v              []int16
}

// relicGameTime 截图时刻的对局时间(秒): 局内接口每秒一次, 中间按本机时间补; 接口超过 3 秒没更新返回 -1
func relicGameTime() float64 {
	liveAt, gt := session.RelicTime()
	if liveAt.IsZero() || time.Since(liveAt) > 3*time.Second {
		return -1
	}
	return gt + time.Since(liveAt).Seconds()
}

func greenAt(img *image.RGBA, x, y int) int {
	o := (y-img.Rect.Min.Y)*img.Stride + (x-img.Rect.Min.X)*4
	p := img.Pix[o : o+3 : o+3]
	return int(p[1]) - (int(p[0])+int(p[2]))/2
}

func relicGridOf(img *image.RGBA, x0, y0, w, h int) relicGrid {
	g := relicGrid{x0: x0, y0: y0, gw: w / relicStep, gh: h / relicStep}
	g.v = make([]int16, g.gw*g.gh)
	for j := 0; j < g.gh; j++ {
		for i := 0; i < g.gw; i++ {
			g.v[j*g.gw+i] = int16(greenAt(img, x0+i*relicStep, y0+j*relicStep))
		}
	}
	return g
}

// relicFeature 图标区绿度 - 周围一圈绿度(按 relicStep 采样)
func relicFeature(get func(x, y int) int, cx, cy, r int) float64 {
	var in, ring float64
	var nIn, nRing int
	rr := int(float64(r) * 2.0)
	for dy := -rr; dy <= rr; dy += relicStep {
		for dx := -rr; dx <= rr; dx += relicStep {
			d := math.Hypot(float64(dx), float64(dy))
			v := float64(get(cx+dx, cy+dy))
			switch {
			case d <= 0.6*float64(r):
				in += v
				nIn++
			case d >= 1.3*float64(r) && d <= 2.0*float64(r):
				ring += v
				nRing++
			}
		}
	}
	if nIn == 0 || nRing == 0 {
		return 0
	}
	return in/float64(nIn) - ring/float64(nRing)
}

// relicObserve 每次三选一识别截到游戏画面后调用(offer = 三选一界面开着, 画面变暗, 不用)
func relicObserve(img *image.RGBA, offer bool) {
	if img == nil || offer || lcuAutoGet().NoRelic {
		return
	}
	t := relicGameTime()
	if t < 0 {
		return
	}
	game, mode, mapN := session.RelicObserveContext()
	if mode != "KIWI" && mode != "ARAM" {
		return
	}
	W, H := img.Rect.Dx(), img.Rect.Dy()
	if W < 400 || H < 300 || relicGreyFrame(img) {
		return
	}
	key := fmt.Sprintf("%dx%d|map%d", W, H, mapN)
	var preloaded []*relicSpot
	var preloadedKey string
	for {
		relic.Lock()
		reset := relic.game != game || relic.key != key || t+5 < relic.lastT
		if !reset || preloadedKey == key {
			saveReq := relicObserveLocked(img, t, game, mapN, W, H, key, reset, preloaded)
			relic.Unlock()
			relicPersist(saveReq)
			return
		}
		relic.Unlock()
		preloaded = relicNormalize(relicLoad(key), W, mapN)
		preloadedKey = key
	}
}

func relicObserveLocked(img *image.RGBA, t float64, game int64, mapN, W, H int, key string, reset bool, preloaded []*relicSpot) *relicSaveReq {
	if reset { // 新对局/换分辨率/重连回到更早的时间
		relic.game, relic.key, relic.w, relic.h, relic.mapN = game, key, W, H, mapN
		relic.spots = preloaded
		for _, sp := range relic.spots {
			sp.cached = true
		}
		relic.verified = map[float64]bool{}
		relic.pre, relic.post = map[float64][]relicFrame{}, map[float64][]relicFrame{}
		relic.failLog, relic.failShot = 0, false
	}
	relic.lastT = t
	// 首次刷新前后: 攒帧学位置 / 核对存下来的位置
	var saveReq *relicSaveReq
	for _, T := range relicSpawns {
		if relic.verified[T] {
			continue
		}
		switch {
		case t >= T-8 && t <= T-0.5 && len(relic.pre[T]) < 8:
			relic.pre[T] = append(relic.pre[T], relicFrameOf(img))
		case t >= T+3 && t <= T+12 && len(relic.post[T]) < 8:
			relic.post[T] = append(relic.post[T], relicFrameOf(img))
		case t > T+12:
			if req := relicLearn(T, img); req != nil {
				saveReq = req
			}
			relic.verified[T] = true
			relic.pre[T], relic.post[T] = nil, nil
		}
	}
	// 每个血包的状态
	get := func(x, y int) int {
		if x < 0 || y < 0 || x >= W || y >= H {
			return 0
		}
		return greenAt(img, img.Rect.Min.X+x, img.Rect.Min.Y+y)
	}
	for _, s := range relic.spots {
		if s.fallback { // 低置信兜底点位不做小地图像素判定, 保留计分板校准出的倒计时直至过期
			if t < s.Spawn || (s.state == 2 && t >= s.respawn+2) {
				s.state, s.absentN = 0, 0
			}
			continue
		}
		span := s.FP - s.FA
		if t < s.Spawn || span < 6 {
			s.state, s.absentN = 0, 0
			continue
		}
		if t-s.lastObs > 2.5 { // 中间有一段没看到(三选一/阵亡/切出): 之前的连续计数不算
			s.absentN = 0
		}
		s.lastObs = t
		f := relicFeature(get, s.X, s.Y, s.R)
		present, absent := f >= s.FA+0.65*span, f <= s.FA+0.35*span
		switch {
		case present:
			if s.state == 2 && t < s.respawn-3 {
				logf("relic: (%d,%d) 计时取消(刚才是被挡住了)", s.X, s.Y)
			}
			s.state, s.absentN = 1, 0
		case absent && s.state == 1 && t >= s.Spawn+3: // 只有亲眼看到「在 → 不在」才计时(刚刷新那几秒图标可能还没出来)
			if s.absentN == 0 {
				s.firstAbs = t
			}
			s.absentN++
			if s.absentN >= 3 && t-s.firstAbs >= 1 {
				s.state, s.respawn, s.absentN = 2, s.firstAbs+relicRespawn, 0
				logf("relic: (%d,%d) 被吃了(%s), %s 重生", s.X, s.Y, relicClock(s.firstAbs), relicClock(s.respawn))
			}
		case !absent:
			s.absentN = 0 // 看不清: 不改状态
		}
		if s.state == 2 && t >= s.respawn+2 { // 过了重生时间还没看到: 不知道(可能一直被挡着), 等看到再说
			s.state, s.absentN = 0, 0
		}
	}
	return saveReq
}

func relicFrameOf(img *image.RGBA) relicFrame {
	W, H := img.Rect.Dx(), img.Rect.Dy()
	R := min(int(0.36*float64(H)), W/2)
	x0, y0 := img.Rect.Min.X, img.Rect.Min.Y
	return relicFrame{regions: [2]relicGrid{
		relicGridOf(img, x0+W-R, y0+H-R, R, R),
		relicGridOf(img, x0, y0+H-R, R, R),
	}}
}

func relicMedian(frames []relicFrame, reg int) []int16 {
	n := len(frames[0].regions[reg].v)
	out := make([]int16, n)
	buf := make([]int16, len(frames))
	for i := 0; i < n; i++ {
		for k, f := range frames {
			buf[k] = f.regions[reg].v[i]
		}
		sort.Slice(buf, func(a, b int) bool { return buf[a] < buf[b] })
		out[i] = buf[len(buf)/2]
	}
	return out
}

// relicLearn 首次刷新 T 之后: 核对已有位置, 对不上(或没有)就从刷新前后的差里找这一对血包
func relicLearn(T float64, img *image.RGBA) *relicSaveReq {
	pre, post := relic.pre[T], relic.post[T]
	if len(pre) < 3 || len(post) < 3 {
		logf("relic: %s 刷新前后截图不够(前 %d 后 %d 帧, 三选一或切出游戏时不截), 这批先用存下来的位置", relicClock(T), len(pre), len(post))
		return nil
	}
	type cand struct {
		reg, x, y, r int
		fp, fa       float64
		strength     float64
	}
	var best []cand
	H := img.Rect.Dy()
	for reg := 0; reg < 2; reg++ {
		g0 := pre[0].regions[reg]
		mPre, mPost := relicMedian(pre, reg), relicMedian(post, reg)
		gw, gh := g0.gw, g0.gh
		d := make([]int, len(mPre))
		maxD := 0
		for i := range d {
			d[i] = int(mPost[i]) - int(mPre[i])
			maxD = max(maxD, d[i])
		}
		thr := max(8, maxD/4) // 画面里别处的大块变化(镜头移动)也会抬高最大值, 门槛别跟着抬太高; 靠下面的几何条件筛
		seen := make([]bool, len(d))
		var cs []cand
		for i := range d {
			if seen[i] || d[i] < thr {
				continue
			}
			stack, area, sx, sy, sum := []int{i}, 0, 0, 0, 0
			minX, maxX, minY, maxY := gw, 0, gh, 0
			seen[i] = true
			for len(stack) > 0 {
				k := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				x, y := k%gw, k/gw
				area++
				sx, sy, sum = sx+x*d[k], sy+y*d[k], sum+d[k]
				minX, maxX, minY, maxY = min(minX, x), max(maxX, x), min(minY, y), max(maxY, y)
				for _, nb := range [][2]int{{1, 0}, {-1, 0}, {0, 1}, {0, -1}} {
					nx, ny := x+nb[0], y+nb[1]
					if nx >= 0 && ny >= 0 && nx < gw && ny < gh {
						if j := ny*gw + nx; !seen[j] && d[j] >= thr {
							seen[j] = true
							stack = append(stack, j)
						}
					}
				}
			}
			if area < 2 || area > 400 || sum <= 0 {
				continue
			}
			cx := g0.x0 - img.Rect.Min.X + sx*relicStep/sum
			cy := g0.y0 - img.Rect.Min.Y + sy*relicStep/sum
			r := max(3, (max(maxX-minX, maxY-minY)+1)*relicStep/2)
			gpre := func(x, y int) int { return relicGridAt(g0, mPre, x+img.Rect.Min.X, y+img.Rect.Min.Y) }
			gpost := func(x, y int) int { return relicGridAt(g0, mPost, x+img.Rect.Min.X, y+img.Rect.Min.Y) }
			cs = append(cs, cand{reg, cx, cy, r, relicFeature(gpost, cx, cy, r), relicFeature(gpre, cx, cy, r), float64(sum)})
		}
		sort.Slice(cs, func(a, b int) bool { return cs[a].strength > cs[b].strength })
		if len(cs) > 10 {
			cs = cs[:10]
		}
		// 一对血包关于小地图中心对称, 小地图是贴着画面角落的正方形 → 中点在从角落出发的 45° 对角线上
		W := img.Rect.Dx()
		rmax := max(4, int(0.02*float64(H)))
		for i := 0; i < len(cs); i++ {
			for j := i + 1; j < len(cs); j++ {
				c0, c1 := cs[i], cs[j]
				dist := math.Hypot(float64(c0.x-c1.x), float64(c0.y-c1.y))
				mx, my := float64(c0.x+c1.x)/2, float64(c0.y+c1.y)/2
				dx, dy := float64(W)-mx, float64(H)-my // 到右下角
				if reg == 1 {
					dx = mx // 小地图在左下角
				}
				ok := math.Min(c0.strength, c1.strength) >= 0.35*math.Max(c0.strength, c1.strength) &&
					c0.fp-c0.fa >= 6 && c1.fp-c1.fa >= 6 && c0.fp >= 12 && c1.fp >= 12 && // 刷新后确实是明显的绿色图标
					c0.r <= rmax && c1.r <= rmax && float64(max(c0.r, c1.r)) <= 1.8*float64(min(c0.r, c1.r)) && // 一样大的小图标
					dist >= 0.02*float64(H) && dist <= 0.40*float64(H) && // 两边血包隔着一段(实测嚎哭深渊近中间一对只隔 0.039H), 又都在小地图里
					math.Abs(dx-dy) <= math.Max(8, 0.025*float64(H)) && dx <= 0.2*float64(H) // 中点在角落对角线上、离角落不远
				if ok && (best == nil || c0.strength+c1.strength > best[0].strength+best[1].strength) {
					best = []cand{c0, c1}
				}
			}
		}
		if best == nil && len(cs) > 0 && relic.failLog < 3 { // 认不出时记下最强的几个候选, 方便对照截图调参数
			relic.failLog++
			var desc []string
			for k, c := range cs {
				if k >= 5 {
					break
				}
				desc = append(desc, fmt.Sprintf("(%d,%d r%d 强%.0f 后%.0f 前%.0f)", c.x, c.y, c.r, c.strength, c.fp, c.fa))
			}
			logf("relic: %s 区域%d 候选 %s", relicClock(T), reg, strings.Join(desc, " "))
		}
	}
	var old []*relicSpot
	for _, s := range relic.spots {
		if s.Spawn == T && !s.fallback {
			old = append(old, s)
		}
	}
	// 存下来的位置在这批刷新里对不对得上: 对得上就用这局的颜色更新; 对不上又没学到新的 → 看旧位置在刷新前后有没有变化
	if len(old) == 2 {
		match := 0
		for _, s := range old {
			for _, c := range best {
				if math.Hypot(float64(s.X-c.x), float64(s.Y-c.y)) <= float64(max(s.R, c.r)) {
					s.R, s.FP, s.FA = c.r, c.fp, c.fa
					match++
				}
			}
		}
		if match == 2 {
			for _, s := range old {
				s.cached = false
			}
			req := relicPrepareSaveLocked(relic.key, relic.spots)
			logf("relic: %s 这批血包和存下来的位置对得上", relicClock(T))
			return req
		}
		if best == nil {
			conf := 0
			for _, s := range old {
				for reg := 0; reg < 2; reg++ {
					g := pre[0].regions[reg]
					mPre, mPost := relicMedian(pre, reg), relicMedian(post, reg)
					fpre := relicFeature(func(x, y int) int { return relicGridAt(g, mPre, x+img.Rect.Min.X, y+img.Rect.Min.Y) }, s.X, s.Y, s.R)
					fpost := relicFeature(func(x, y int) int { return relicGridAt(g, mPost, x+img.Rect.Min.X, y+img.Rect.Min.Y) }, s.X, s.Y, s.R)
					if fpost-fpre >= 0.5*(s.FP-s.FA) {
						conf++
						break
					}
				}
			}
			if conf == 2 {
				for _, s := range old {
					s.cached = false
				}
				logf("relic: %s 没单独认出这批血包, 但存下来的位置刷新前后有变化, 继续用", relicClock(T))
				return nil
			}
		}
	}
	if len(best) != 2 {
		var saveReq *relicSaveReq
		if len(old) > 0 { // 小地图设置可能改了: 旧位置作废(不显示、不再存)
			relicDrop(T)
			saveReq = relicSaveVerified()
			logf("relic: %s 存下来的血包位置对不上了(小地图缩放/位置改了?), 作废, 下局重学", relicClock(T))
		} else {
			logf("relic: %s 没认出这批血包(小地图可能被挡住/缩放太小), 这局这批不显示", relicClock(T))
		}
		if !relic.failShot { // 每局存一张认不出时的截图(captures/*_relicfail.jpg), 下次对照调参数
			relic.failShot = true
			queueCapture(img, "relicfail")
		}
		return saveReq
	}
	// 这一对是远的还是近中间的按几何判断, 不按在哪一批学到的(刚重生的另一对也可能在这时出现)。
	// 一对血包关于小地图中心对称, 半距 / 中心到角落的距离: 嚎哭深渊远的一对 ≈0.43、近中间一对 ≈0.18(10-17/18 实战截图量得)
	cx, cy := float64(best[0].x+best[1].x)/2, float64(best[0].y+best[1].y)/2
	cd := float64(relic.w) - cx
	if best[0].reg == 1 {
		cd = cx
	}
	half := math.Hypot(float64(best[0].x-best[1].x), float64(best[0].y-best[1].y)) / 2
	ratio, spawn, known := half/math.Max(cd, 1), T, false
	if relic.mapN == 12 {
		if t, ok := relicPairSpawn(ratio); ok {
			spawn, known = t, true
		}
	}
	relicDrop(spawn)
	for _, c := range best {
		relic.spots = append(relic.spots, &relicSpot{X: c.x, Y: c.y, R: c.r, Spawn: spawn, FP: c.fp, FA: c.fa, state: 1, lastObs: relic.lastT, learned: true})
	}
	logf("relic: %s 学到一对血包 (%d,%d) (%d,%d) 半径 %d, 半距/中心到角 %.2f → %s, 特征 刷新后 %.0f/%.0f 刷新前 %.0f/%.0f",
		relicClock(T), best[0].x, best[0].y, best[1].x, best[1].y, best[0].r, ratio, map[bool]string{true: "首次刷新 " + relicClock(spawn), false: "认不出是哪一对"}[known],
		best[0].fp, best[1].fp, best[0].fa, best[1].fa)
	queueCapture(img, "relic")
	// 嚎哭深渊: 另一对在同一条线上、同一个中心, 按固定比例推出来
	other, k := relicOther(spawn)
	have := false
	for _, s := range relic.spots {
		have = have || (s.Spawn == other && !s.fallback)
	}
	if known && !have {
		relicDrop(other) // 若另一对仍是低置信兜底位置, 用刚学到的一对按精确比例覆盖
		for _, c := range best {
			x, y := cx+(float64(c.x)-cx)*k, cy+(float64(c.y)-cy)*k
			relic.spots = append(relic.spots, &relicSpot{X: int(math.Round(x)), Y: int(math.Round(y)), R: c.r, Spawn: other, FP: c.fp, FA: c.fa, lastObs: relic.lastT, learned: true})
		}
		logf("relic: 按嚎哭深渊的固定比例推出另一对(首次刷新 %s)", relicClock(other))
	}
	return relicCrossCheck()
}

// relicPairSpawn 嚎哭深渊按「半距 / 中心到角」认是哪一对: 远的一对(≈0.43) 2:30 首次刷新, 近中间一对(≈0.18) 1:45
func relicPairSpawn(ratio float64) (float64, bool) {
	switch {
	case ratio >= 0.35 && ratio <= 0.50:
		return relicSpawns[1], true
	case ratio >= 0.13 && ratio <= 0.24:
		return relicSpawns[0], true
	}
	return 0, false
}

// relicOther 已知一对, 另一对的首次刷新时间和半距比例(近中间一对的半距 = 远的一对 × 0.407)
func relicOther(spawn float64) (float64, float64) {
	if spawn == relicSpawns[1] {
		return relicSpawns[0], 0.407
	}
	return relicSpawns[1], 1 / 0.407
}

// relicSaveVerified 只存已经互相印证过的位置(本局新学、还没印证的不存)
func relicSaveVerified() *relicSaveReq {
	var keep []*relicSpot
	for _, s := range relic.spots {
		if !s.learned {
			keep = append(keep, s)
		}
	}
	return relicPrepareSaveLocked(relic.key, keep)
}

func relicDrop(T float64) {
	var keep []*relicSpot
	for _, s := range relic.spots {
		if s.Spawn != T {
			keep = append(keep, s)
		}
	}
	relic.spots = keep
}

// relicCrossCheck 两批血包都有了: 两对的中点都应该是地图中心(对称); 对得上才存盘,
// 对不上说明有一批认错了: 本局新学的都作废(不显示、不存)
func relicCrossCheck() *relicSaveReq {
	mid := map[float64][2]float64{}
	cnt := map[float64]int{}
	for _, s := range relic.spots {
		if s.fallback {
			continue
		}
		m := mid[s.Spawn]
		mid[s.Spawn] = [2]float64{m[0] + float64(s.X)/2, m[1] + float64(s.Y)/2}
		cnt[s.Spawn]++
	}
	if cnt[relicSpawns[0]] != 2 || cnt[relicSpawns[1]] != 2 {
		return nil // 只有一批: 本局先用, 不存
	}
	a, b := mid[relicSpawns[0]], mid[relicSpawns[1]]
	if d := math.Hypot(a[0]-b[0], a[1]-b[1]); d > math.Max(6, 0.012*float64(relic.h)) {
		var keep []*relicSpot
		for _, s := range relic.spots {
			if !s.learned {
				keep = append(keep, s)
			}
		}
		relic.spots = keep
		logf("relic: 两批血包的中心对不上(差 %.0f 像素), 本局新学的位置作废", d)
		return nil
	}
	for _, s := range relic.spots {
		s.learned, s.cached = false, false
	}
	req := relicPrepareSaveLocked(relic.key, relic.spots)
	logf("relic: 两批血包互相印证, 位置已保存")
	return req
}

func relicGridAt(g relicGrid, v []int16, x, y int) int {
	i, j := (x-g.x0)/relicStep, (y-g.y0)/relicStep
	if x < g.x0 || y < g.y0 || i >= g.gw || j >= g.gh {
		return 0
	}
	return int(v[j*g.gw+i])
}

func relicClock(t float64) string {
	s := int(math.Max(0, t))
	return fmt.Sprintf("%d:%02d", s/60, s%60)
}

// ---------- 存/读 学到的位置(按 分辨率+地图) ----------

func relicFile() string { return filepath.Join(dataDir(), "relic_spots.json") }

func relicLoad(key string) []*relicSpot {
	b, err := os.ReadFile(relicFile())
	if err != nil {
		return nil
	}
	var all map[string][]relicSaved
	if json.Unmarshal(b, &all) != nil {
		return nil
	}
	var out []*relicSpot
	for _, s := range all[key] {
		if s.R > 0 && s.FP-s.FA >= 6 {
			out = append(out, &relicSpot{X: s.X, Y: s.Y, R: s.R, Spawn: s.Spawn, FP: s.FP, FA: s.FA})
		}
	}
	return out
}

func relicPersist(req *relicSaveReq) {
	if req == nil {
		return
	}
	relicSaveMu.Lock()
	defer relicSaveMu.Unlock()
	if req.seq <= relicSavedSeq {
		return
	}
	all := map[string][]relicSaved{}
	if b, err := os.ReadFile(relicFile()); err == nil {
		if json.Unmarshal(b, &all) != nil || all == nil { // 坏文件/内容是 null: 重新开始
			all = map[string][]relicSaved{}
		}
	}
	all[req.key] = req.spots
	if err := atomicfile.WriteJSON(relicFile(), all, " "); err == nil {
		relicSavedSeq = req.seq
	}
}

// ---------- 显示 ----------

type relicLabel struct {
	x, y int // 游戏画面坐标
	text string
	soon bool // 最后 10 秒
}

// relicLabels 现在要显示的倒计时(没刷新的显示首次刷新倒计时, 被吃的显示重生倒计时)
func relicLabels() ([]relicLabel, int, int) {
	t := relicGameTime()
	game, mode := session.RelicLabelsContext()
	relic.Lock()
	defer relic.Unlock()
	if t < 0 || len(relic.spots) == 0 || game != relic.game || (mode != "KIWI" && mode != "ARAM") || t+5 < relic.lastT {
		return nil, 0, 0
	}
	var out []relicLabel
	for _, s := range relic.spots {
		var left float64
		switch {
		case t < s.Spawn:
			left = s.Spawn - t
		case s.state == 2:
			left = s.respawn - t
		default:
			continue
		}
		if left <= 0 {
			continue
		}
		sec := int(math.Ceil(left))
		txt := fmt.Sprintf("%d", sec)
		if sec >= 60 {
			txt = fmt.Sprintf("%d:%02d", sec/60, sec%60)
		}
		out = append(out, relicLabel{s.X, s.Y, txt, left <= 10})
	}
	return out, relic.w, relic.h
}

var relicOv struct {
	sig     string
	visible bool
}

// relicOverlayTick 界面定时器(250ms): 局内、游戏在前台、有要显示的倒计时时才显示
func relicOverlayTick() {
	inGame := session.InGame()
	if !inGame || lcuAutoGet().NoRelic {
		hideWin(gui.relicWin, &relicOv.visible)
		relicOv.sig = ""
		return
	}
	hwnd, gx, gy, gw, gh, ok := gameWinNow()
	labels, iw, ih := relicLabels()
	if !ok || !gameIsForeground(hwnd) || len(labels) == 0 || iw == 0 || ih == 0 {
		hideWin(gui.relicWin, &relicOv.visible)
		relicOv.sig = ""
		return
	}
	sx, sy := float64(gw)/float64(iw), float64(gh)/float64(ih)
	fs := int(math.Max(11, 0.0115*float64(gh)))
	sig := fmt.Sprintf("%d,%d,%d,%d,%v", gx, gy, gw, gh, labels)
	if sig == relicOv.sig && relicOv.visible {
		return
	}
	minX, minY, maxX, maxY := math.MaxInt32, math.MaxInt32, math.MinInt32, math.MinInt32
	type pl struct {
		x, y, w, h int
		l          relicLabel
	}
	var ps []pl
	for _, l := range labels {
		tw, th := textSize(l.text, fs, true)
		x := gx + int(float64(l.x)*sx) - tw/2
		y := gy + int(float64(l.y)*sy) - th/2
		ps = append(ps, pl{x, y, tw, th, l})
		minX, minY = min(minX, x-3), min(minY, y-3)
		maxX, maxY = max(maxX, x+tw+3), max(maxY, y+th+3)
	}
	cv := newCanvas(maxX-minX, maxY-minY)
	for _, p := range ps {
		col := rgba4{1, 1, 1, 1}
		if p.l.soon {
			col = rgba4{0.45, 1, 0.45, 1}
		}
		cv.textOutlined(p.x-minX, p.y-minY, p.l.text, fs, true, col)
	}
	if layeredShow(gui.relicWin, cv, minX, minY, true) {
		relicOv.sig, relicOv.visible = sig, true
	}
}

// relicGreyFrame 阵亡时游戏画面变灰: 小地图的颜色可能也不可信, 这种帧不用(只看画面中上部的世界, 不看界面)
func relicGreyFrame(img *image.RGBA) bool {
	W, H := img.Rect.Dx(), img.Rect.Dy()
	var sum, n int
	for j := 0; j < 12; j++ {
		for i := 0; i < 20; i++ {
			x := img.Rect.Min.X + W/5 + i*(W*3/5)/20
			y := img.Rect.Min.Y + H/10 + j*(H/2)/12
			o := (y-img.Rect.Min.Y)*img.Stride + (x-img.Rect.Min.X)*4
			r, g, b := int(img.Pix[o]), int(img.Pix[o+1]), int(img.Pix[o+2])
			sum += abs(r-g) + abs(g-b) + abs(b-r)
			n++
		}
	}
	return sum/n < 10
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// relicNormalize 存下来的位置按几何重新认是哪一对(10-17.3 及以前把两对的首次刷新时间弄反过),
// 嚎哭深渊只有一对时按固定比例补出另一对
func relicNormalize(spots []*relicSpot, W, mapN int) []*relicSpot {
	if mapN != 12 || len(spots) == 0 {
		return spots
	}
	by := map[float64][]*relicSpot{}
	for _, s := range spots {
		by[s.Spawn] = append(by[s.Spawn], s)
	}
	var out []*relicSpot
	var pairs [][]*relicSpot
	for _, l := range by {
		if len(l) == 2 {
			pairs = append(pairs, l)
		}
	}
	if len(pairs) == 0 {
		return spots
	}
	for _, p := range pairs {
		cx := float64(p[0].X+p[1].X) / 2
		cy := float64(p[0].Y+p[1].Y) / 2
		cd := math.Min(float64(W)-cx, cx)
		ratio := math.Hypot(float64(p[0].X-p[1].X), float64(p[0].Y-p[1].Y)) / 2 / math.Max(cd, 1)
		spawn, ok := relicPairSpawn(ratio)
		if !ok {
			continue // 认不出: 这对不用
		}
		for _, s := range p {
			s.Spawn = spawn
		}
		out = append(out, p...)
		if len(pairs) == 1 { // 只有一对: 推出另一对
			other, k := relicOther(spawn)
			for _, s := range p {
				out = append(out, &relicSpot{X: int(math.Round(cx + (float64(s.X)-cx)*k)), Y: int(math.Round(cy + (float64(s.Y)-cy)*k)),
					R: s.R, Spawn: other, FP: s.FP, FA: s.FA})
			}
		}
	}
	return out
}

func relicSpotCounts() (total, cached int) {
	relic.Lock()
	defer relic.Unlock()
	for _, s := range relic.spots {
		total++
		if s.cached {
			cached++
		}
	}
	return total, cached
}

// relicMinimapOnLeft 根据已学/已载入的血包坐标判断小地图是否在屏幕左半边(供左侧出装避让左手小地图)。
func relicMinimapOnLeft() bool {
	relic.Lock()
	defer relic.Unlock()
	if len(relic.spots) == 0 || relic.w <= 0 {
		return false
	}
	var sumX float64
	n := 0
	for _, s := range relic.spots {
		if s != nil {
			sumX += float64(s.X)
			n++
		}
	}
	if n == 0 {
		return false
	}
	return sumX/float64(n) < float64(relic.w)/2
}

// relicFallbackSpots 嚎哭深渊(map 12)按默认 100% 缩放小地图比例生成的低置信兜底位置(不落盘, 后续正常学习会覆盖)。
// 实测比例取自 2560×1440 实战截图: 小地图中心距角落 0.1115H, 远对半距 0.0481H(±0.0340H), 近对 = 远对 × 0.407。
func relicFallbackSpots(W, H int, onLeft bool) []*relicSpot {
	fh := float64(H)
	cd := 0.1115 * fh
	cx := float64(W) - cd
	if onLeft {
		cx = cd
	}
	cy := fh - cd
	od := 0.0340 * fh
	id := od * 0.407
	r := max(3, int(math.Round(0.0028*fh)))
	mk := func(x, y, spawn float64) *relicSpot {
		return &relicSpot{
			X: int(math.Round(x)), Y: int(math.Round(y)), R: r,
			Spawn: spawn, learned: true, fallback: true,
		}
	}
	return []*relicSpot{
		mk(cx-od, cy+od, relicSpawns[1]), // 左下远 2:30
		mk(cx-id, cy+id, relicSpawns[0]), // 左下近 1:45
		mk(cx+id, cy-id, relicSpawns[0]), // 右上近 1:45
		mk(cx+od, cy-od, relicSpawns[1]), // 右上远 2:30
	}
}

func relicSpotsSnapshot() []relicSpot {
	relic.Lock()
	defer relic.Unlock()
	out := make([]relicSpot, len(relic.spots))
	for i, s := range relic.spots {
		if s != nil {
			out[i] = *s
		}
	}
	return out
}

func setRelicSpotsForTest(game int64, mapN, w, h int, spots []*relicSpot) {
	relic.Lock()
	defer relic.Unlock()
	relic.game, relic.mapN, relic.w, relic.h = game, mapN, w, h
	relic.spots = spots
}

// relicFromTab 用顶部计时校准小地图上学到的血包(game = 截图那一刻的对局, 读的这段时间换了局就作废)。
// 若开局团战遮挡导致尚未学到 4 个点位, 但计分板顶部清晰读到全部 4 格计时, 则按标准位置生成低置信兜底计时。
func relicFromTab(game int64, img *image.RGBA, cells []relicCell, t float64) {
	cur, mode, sessMap := session.RelicObserveContext()
	relic.Lock()
	defer relic.Unlock()
	if cur != game || len(cells) != 4 || img == nil {
		return
	}
	mapN := relic.mapN
	if relic.game != game || mapN == 0 {
		mapN = sessMap
	}
	if mapN != 12 {
		return
	}
	W, H := img.Rect.Dx(), img.Rect.Dy()
	if relic.game != game || len(relic.spots) != 4 || W != relic.w || H != relic.h {
		if (mode == "KIWI" || mode == "ARAM" || mode == "") && tabRelicCellsClear(cells) && W >= 400 && H >= 300 {
			onLeft := tabRelicGuessMinimapLeft(img, cells)
			key := fmt.Sprintf("%dx%d|map%d", W, H, mapN)
			if relic.game != game || relic.key != key {
				relic.verified = map[float64]bool{}
				relic.pre, relic.post = map[float64][]relicFrame{}, map[float64][]relicFrame{}
				relic.failLog, relic.failShot = 0, false
			}
			relic.game, relic.key, relic.w, relic.h, relic.mapN = game, key, W, H, mapN
			relic.spots = relicFallbackSpots(W, H, onLeft)
			if relic.lastT < t {
				relic.lastT = t
			}
			side := "右下"
			if onLeft {
				side = "左下"
			}
			logf("relic: 尚未学到血包位置, 按计分板 4 格清晰计时在%s标准位置生成兜底倒计时(后续学到真实位置后自动覆盖)", side)
		} else {
			return
		}
	}
	if relic.lastT < t {
		relic.lastT = t
	}
	var cx, cy float64
	for _, s := range relic.spots {
		cx, cy = cx+float64(s.X)/4, cy+float64(s.Y)/4
	}
	idx := map[*relicSpot]int{}
	used := map[int]bool{}
	for _, s := range relic.spots {
		left := float64(s.X)-cx-(float64(s.Y)-cy) < 0 // 左下(蓝色方)半边
		var k int
		switch {
		case left && s.Spawn == relicSpawns[1]:
			k = 0
		case left:
			k = 1
		case s.Spawn == relicSpawns[0]:
			k = 2
		default:
			k = 3
		}
		if used[k] {
			return // 两个血包落到同一格: 位置/远近没学对
		}
		used[k] = true
		idx[s] = k
	}
	// 同一帧小地图核对: 看得清的要和计时一致
	get := func(x, y int) int {
		if x < 0 || y < 0 || x >= W || y >= H {
			return 0
		}
		return greenAt(img, img.Rect.Min.X+x, img.Rect.Min.Y+y)
	}
	agree, clash := 0, 0
	for s, k := range idx {
		span := s.FP - s.FA
		if span < 6 || t < s.Spawn {
			continue
		}
		f := relicFeature(get, s.X, s.Y, s.R)
		present, absent := f >= s.FA+0.65*span, f <= s.FA+0.35*span
		c := cells[k]
		switch {
		case c.avail && present, !c.avail && absent:
			agree++
		case c.avail && absent, !c.avail && present:
			clash++
		}
	}
	if clash > 0 {
		logf("relic: 计分板顶部的血包计时和小地图对不上(%d 处一致 %d 处矛盾), 不用", agree, clash)
		return
	}
	var changes []string
	for s, k := range idx {
		c := cells[k]
		switch {
		case c.avail:
			if s.state == 2 {
				changes = append(changes, relicClock(s.respawn)+"→在")
			}
			s.state, s.absentN = 1, 0
		case c.secs >= 0 && c.secs <= 93 && t >= s.Spawn-1: // 重生最多 92.5 秒; 首次刷新前的不用(本来就按规则倒计时)
			r := t + float64(c.secs) + 0.5 // 显示的是取整后的秒
			if s.state == 2 && math.Abs(s.respawn-r) > 3 {
				// 和已有计时差得多: 可能是 OCR 读错一位(1:17 读成 0:17), 要再读到一次一样的才改
				if s.tabPendAt.IsZero() || time.Since(s.tabPendAt) > 20*time.Second || math.Abs(s.tabPend-r) > 3 {
					s.tabPend, s.tabPendAt = r, time.Now()
					continue
				}
			}
			if s.state != 2 || math.Abs(s.respawn-r) > 3 {
				changes = append(changes, map[bool]string{true: relicClock(s.respawn), false: "不知道"}[s.state == 2]+"→"+relicClock(r))
			}
			s.state, s.respawn, s.absentN, s.tabPendAt = 2, r, 0, time.Time{}
		}
	}
	tabRelicCalib.Add(1)
	if len(changes) > 0 {
		logf("relic: 按计分板顶部计时校准(%s, 小地图核对 %d 处一致): %s", relicClock(t), agree, strings.Join(changes, " "))
	}
}
