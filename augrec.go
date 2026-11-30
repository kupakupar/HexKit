// augrec.go — 局内海克斯三选一识别: 截图 + 彩色图标模板匹配(不读内存, 不用 OCR)
//
// 原理: 三选一界面三张卡水平排开, 卡上的强化图标与 assets/augicons 一一对应(按稀有度着色)。
// 对每个卡位在预期位置附近做多尺度搜索, 用带透明遮罩的 RGB 零均值归一化相关(ZNCC)打分,
// 三张卡都高分且几何上对齐才算识别成功; 按本英雄海克斯 tier 给出推荐。
// 触发: 局内(海克斯大乱斗)自动轮询 + 全局热键 F8 + 手动选择 + 截图校准。
//
// 几何参数(相对游戏画面高度 H): 中卡中心 x = mid*W, 卡间距 dx*H, 图标中心 y*H, 图标边长 size*H。
// 默认值是经验估计(UNVERIFIED), 可在「海克斯 → 校准」里截图点选三张卡的图标自动生成。
package main

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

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

// ---------- 屏幕捕获(gdi32, 零依赖) ----------

// withPhysicalPixels 在当前 OS 线程上临时切到 per-monitor DPI 感知, 保证坐标/截图都是物理像素
func withPhysicalPixels(fn func()) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if procSetThreadDpiAwareC.Find() == nil {
		old, _, _ := procSetThreadDpiAwareC.Call(^uintptr(3)) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = -4
		if old != 0 {
			defer procSetThreadDpiAwareC.Call(old)
		}
	}
	fn()
}

// 按进程枚举窗口的回调只创建一次(NewCallback 槽位不释放, 每次扫描都新建会在约 40 分钟后让进程崩溃)
var (
	gwEnumMu   sync.Mutex
	gwEnumPID  uint32
	gwEnumBest uintptr
	gwEnumArea int32
	gwEnumCB   = syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
		var wp uint32
		procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&wp)))
		if wp != gwEnumPID {
			return 1
		}
		if v, _, _ := procIsVisible.Call(hwnd); v == 0 {
			return 1
		}
		var rc struct{ L, T, R, B int32 }
		procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		if a := rc.R * rc.B; a > gwEnumArea {
			gwEnumBest, gwEnumArea = hwnd, a
		}
		return 1
	})
)

// largestWindow 某进程最大的可见顶层窗口
func largestWindow(pid uint32) uintptr {
	gwEnumMu.Lock()
	defer gwEnumMu.Unlock()
	gwEnumPID, gwEnumBest, gwEnumArea = pid, 0, 0
	procEnumWindows.Call(gwEnumCB, 0)
	return gwEnumBest
}

// gameWindow 找游戏窗口: 先按进程 "League of Legends.exe" 找它最大的可见顶层窗口(国服窗口标题可能本地化),
// 再退回类名/标题
func gameWindow() uintptr {
	if _, pid := findProcess("League of Legends.exe"); pid != 0 {
		if best := largestWindow(pid); best != 0 {
			return best
		}
	}
	title, _ := syscall.UTF16PtrFromString("League of Legends (TM) Client")
	cls, _ := syscall.UTF16PtrFromString("RiotWindowClass")
	hwnd, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), uintptr(unsafe.Pointer(title)))
	if hwnd == 0 {
		hwnd, _, _ = procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), 0)
	}
	return hwnd
}

// clientRect 窗口客户区的屏幕坐标(调用方需在物理像素上下文)
func clientRect(hwnd uintptr) (x, y, w, h int, ok bool) {
	if hwnd == 0 {
		return
	}
	if ic, _, _ := procIsIconic.Call(hwnd); ic != 0 {
		return
	}
	var rc struct{ L, T, R, B int32 }
	if r, _, _ := procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc))); r == 0 {
		return
	}
	pt := struct{ X, Y int32 }{0, 0}
	procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
	return int(pt.X), int(pt.Y), int(rc.R), int(rc.B), rc.R > 320 && rc.B > 240
}

func gameRectH() (x, y, w, h int, src string, hwnd uintptr) {
	hwnd = gameWindow()
	if hwnd != 0 {
		if ic, _, _ := procIsIconic.Call(hwnd); ic == 0 {
			var rc struct{ L, T, R, B int32 }
			procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
			pt := struct{ X, Y int32 }{0, 0}
			procClientToScreen.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
			if rc.R > 320 && rc.B > 240 {
				return int(pt.X), int(pt.Y), int(rc.R), int(rc.B), "game", hwnd
			}
		}
	}
	return 0, 0, GetSystemMetrics(0), GetSystemMetrics(1), "screen", 0
}

// captureScreen 截取屏幕区域(调用方须在 withPhysicalPixels 内)。
// 直接 BitBlt 进 32 位 DIB 读像素: 不经过 CreateCompatibleBitmap + GetDIBits 的格式转换
// (别人电脑上实测每局都报「GetDIBits 失败」, HDR/10 位色深的屏幕上兼容位图转不了 32 位)
func captureScreen(x, y, w, h int) (*image.RGBA, error) {
	return captureDIB(w, h, func(hdc, memdc uintptr) bool {
		r, _, _ := procBitBlt.Call(memdc, 0, 0, uintptr(w), uintptr(h), hdc, uintptr(x), uintptr(y), 0x00CC0020)
		return r != 0
	}, "截图失败(游戏可能是全屏独占模式, 请改成无边框)")
}

// captureWindow 让游戏窗口自己把客户区画出来(PW_CLIENTONLY|PW_RENDERFULLCONTENT): 屏幕截图失败/黑屏/认不出时的退路,
// DirectX 窗口也能取到画面(Windows 8.1+)。会等游戏窗口线程处理, 只能经 captureWindowTimed 调用
func captureWindow(hwnd uintptr, w, h int) (*image.RGBA, error) {
	if hwnd == 0 || procPrintWindow.Find() != nil {
		return nil, fmt.Errorf("没有游戏窗口")
	}
	return captureDIB(w, h, func(_, memdc uintptr) bool {
		r, _, _ := procPrintWindow.Call(hwnd, memdc, 0x1|0x2)
		return r != 0
	}, "PrintWindow 失败")
}

// 窗口自画要等游戏窗口线程处理, 游戏加载/卡住时可能迟迟不返回: 放在独立 goroutine, 同一时间只有一个,
// 等不到就先放弃(那个 goroutine 返回后自己释放资源); 失败/超时后冷却 10 秒
var pwState struct {
	busy  atomic.Bool
	until atomic.Int64 // 冷却到(unix 纳秒)
}

func captureWindowTimed(hwnd uintptr, w, h int, timeout time.Duration) (*image.RGBA, error) {
	if time.Now().UnixNano() < pwState.until.Load() {
		return nil, fmt.Errorf("窗口自画冷却中")
	}
	if !pwState.busy.CompareAndSwap(false, true) {
		return nil, fmt.Errorf("上一次窗口自画还没返回")
	}
	type result struct {
		img *image.RGBA
		err error
	}
	ch := make(chan result, 1)
	go func() {
		defer pwState.busy.Store(false)
		var r result
		withPhysicalPixels(func() { r.img, r.err = captureWindow(hwnd, w, h) })
		if r.err != nil || blackFrame(r.img) {
			pwState.until.Store(time.Now().Add(10 * time.Second).UnixNano())
		}
		ch <- r
	}()
	select {
	case r := <-ch:
		return r.img, r.err
	case <-time.After(timeout):
		pwState.until.Store(time.Now().Add(10 * time.Second).UnixNano())
		return nil, fmt.Errorf("窗口自画超时")
	}
}

func captureDIB(w, h int, fill func(hdc, memdc uintptr) bool, failMsg string) (img *image.RGBA, err error) {
	if w <= 0 || h <= 0 || w > 16384 || h > 16384 {
		return nil, fmt.Errorf("截图区域无效")
	}
	hdc, _, _ := procGetDC.Call(0)
	if hdc == 0 {
		return nil, fmt.Errorf("GetDC 失败")
	}
	defer procReleaseDC.Call(0, hdc)
	memdc, _, _ := procCreateCompDC.Call(hdc)
	if memdc == 0 {
		return nil, fmt.Errorf("CreateCompatibleDC 失败")
	}
	var bi bitmapInfoHeader
	bi.Size = int32(unsafe.Sizeof(bi))
	bi.Width, bi.Height, bi.Planes, bi.BitCount = int32(w), int32(-h), 1, 32
	var bits unsafe.Pointer
	bm, _, _ := procCreateDIBSection.Call(hdc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bm == 0 || bits == nil {
		procDeleteDC.Call(memdc)
		return nil, fmt.Errorf("CreateDIBSection 失败")
	}
	old, _, _ := procSelectObject.Call(memdc, bm)
	if old == 0 || old == ^uintptr(0) { // NULL / HGDI_ERROR
		procDeleteDC.Call(memdc)
		procDeleteObject.Call(bm)
		return nil, fmt.Errorf("SelectObject 失败")
	}
	ok := fill(hdc, memdc)
	flushed, _, _ := procGdiFlush.Call() // 批处理里的绘制真正执行完; 失败也算截图失败
	procSelectObject.Call(memdc, old)
	procDeleteDC.Call(memdc) // 先删 DC(就算没选出来, 位图也随之解除), 再删位图
	defer procDeleteObject.Call(bm)
	if !ok || flushed == 0 {
		return nil, fmt.Errorf("%s", failMsg)
	}
	raw := unsafe.Slice((*byte)(bits), w*h*4)
	img = image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(raw); i += 4 {
		img.Pix[i] = raw[i+2]
		img.Pix[i+1] = raw[i+1]
		img.Pix[i+2] = raw[i]
		img.Pix[i+3] = 255
	}
	return img, nil
}

// grabGame 截游戏画面(物理像素), 同时返回画面左上角的屏幕坐标(给覆盖层定位)
func grabGame() (*image.RGBA, string, error) {
	img, src, _, _, _, err := grabGameAt()
	return img, src, err
}

// 本局屏幕截图认不出、窗口自画认出过三选一: 本局一直先用窗口自画(局外清掉)
var capPrefWindow atomic.Bool

func grabGameAt() (img *image.RGBA, src string, ox, oy int, hwnd uintptr, err error) {
	withPhysicalPixels(func() {
		var w, h int
		ox, oy, w, h, src, hwnd = gameRectH()
		if hwnd != 0 && capPrefWindow.Load() {
			if wi, werr := captureWindowTimed(hwnd, w, h, 1500*time.Millisecond); werr == nil && !blackFrame(wi) {
				img, src = wi, src+"/printwindow"
				return
			}
		}
		img, err = captureScreen(ox, oy, w, h)
		// 屏幕截图失败或整张黑: 让游戏窗口自己画一张(独立翻转/全屏优化时屏幕 DC 可能拿不到游戏画面)
		if hwnd != 0 && (err != nil || blackFrame(img)) {
			if wi, werr := captureWindowTimed(hwnd, w, h, 1500*time.Millisecond); werr == nil && !blackFrame(wi) {
				img, err, src = wi, nil, src+"/printwindow"
			}
		}
	})
	return
}

// grabWindowAt 只用窗口自画截一张(屏幕截图一直认不出三选一时试试)
func grabWindowAt() (img *image.RGBA, src string, ox, oy int, hwnd uintptr, err error) {
	withPhysicalPixels(func() {
		var w, h int
		ox, oy, w, h, src, hwnd = gameRectH()
		src += "/printwindow"
		if hwnd == 0 {
			err = fmt.Errorf("没有游戏窗口")
			return
		}
		img, err = captureWindowTimed(hwnd, w, h, 1500*time.Millisecond)
		if err == nil && blackFrame(img) {
			img, err = nil, fmt.Errorf("窗口自画是黑的")
		}
	})
	return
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

// ---------- 识别状态 ----------

var augState struct {
	sync.Mutex
	Active  bool
	Source  string // auto / f8 / manual / test
	Choices []augChoice
	At      time.Time
	Note    string
	ScanMs  int64
	champ   int
	pending string       // 上次全扫的结果签名(连续两次一致才激活)
	gen     int          // 清除/手动选择时 +1, 进行中的旧扫描据此作废
	slots   [3]slotTrack // 本次三选一的卡位跟踪(augtrack.go)
	warm    int          // 还没显示时只读到两张的次数(再确认一次才显示, 免得先画两张再跳成三张)
	orgX    int          // 截图左上角屏幕坐标(覆盖层定位)
	orgY    int
	orgW    int // 截图时的游戏客户区大小(窗口变了覆盖层就收起)
	orgH    int
	hwnd    uintptr // 截图时的游戏窗口(0 = 主屏)
	scans   int     // 本局扫描次数(诊断)
}

var scanBusy atomic.Bool // 同一时间只跑一个扫描(F8 连按/接口并发不会堆积)

func sigOf(cs []augChoice) string {
	var p []string
	for _, c := range cs {
		p = append(p, c.ID)
	}
	return strings.Join(p, ",")
}

// augScanOnce 截图识别一次。immediate=true(F8/手动)一次命中就激活
// scanSkipped 上一次 augScanOnce 返回 false 是因为跳过(扫描忙/结果作废/等确认), 不是没读到卡: 监视循环不计 miss
var scanSkipped atomic.Bool

func augScanOnce(immediate bool, source string) bool {
	scanSkipped.Store(false)
	if source == "auto" { // 切出游戏(看别的窗口)时不扫: 截到的是别的窗口, 白费 CPU; 回来时三选一还在就接着标
		if h := gameWindow(); h != 0 && !gameIsForeground(h) {
			scanSkipped.Store(true)
			return false
		}
	}
	if !scanBusy.CompareAndSwap(false, true) {
		scanSkipped.Store(true)
		return false
	}
	defer scanBusy.Store(false)
	augState.Lock()
	gen := augState.gen
	augState.Unlock()
	champAtStart := session.MyChamp()
	t0 := time.Now()
	img, src, ox, oy, ghwnd, err := grabGameAt()
	if err != nil {
		augState.Lock()
		augState.Note = err.Error()
		augState.Unlock()
		return false
	}
	return augProcessShot(img, src, ox, oy, ghwnd, immediate, source, gen, champAtStart, t0)
}

// augProcessShot 一张游戏截图走完三选一识别 → 卡位跟踪 → 更新状态(和截图分开, 录像回放测试 TestOverlayReplay 也走这里)
func augProcessShot(img *image.RGBA, src string, ox, oy int, ghwnd uintptr, immediate bool, source string, gen int, champAtStart int, t0 time.Time) bool {
	lastScan.Store(&scanShot{img, src, time.Now()})
	augState.Lock()
	wide := source != "auto" || augState.scans%4 == 0 // 整块区域兜底比较费, 自动扫描每 4 次才做一次
	active := augState.Active
	augState.Unlock()
	offerShown := active || cardFramesAt(img) >= 2
	if !offerShown {
		stickerScreenGone() // 没有选卡界面: 上一屏的贴纸记录作废(heartsteel.go)
	}
	relicObserve(img, offerShown) // 血包计时顺便看小地图(三选一界面画面变暗, 不用)
	if source == "auto" && !offerShown {
		tabObserve(img) // 按着 Tab 时顺便读计分板上自己的海克斯(tabboard.go)
	}
	if source == "auto" {
		headlinerObserve(img) // 开局认本局乐队(headliner.go; 出生时第一屏三选一和公告同时在, 三选一开着也看)
	}
	// 先看画面上有没有三张卡的金边(约 3 毫秒): 没有就不做文字识别。局内大部分时间没有三选一,
	// 原来只要名字带有亮像素(特效/英雄)就去 OCR, 读不出还换两种方式再读, 每秒最多 9 次, 整局空转。
	// 每 5 次仍无条件识别一次兜底(别的分辨率/界面缩放下金边位置对不上时也能认出来, 只是慢一点)
	if source == "auto" && !active && cardFramesAt(img) < 2 && gateSkips.Add(1)%5 != 0 {
		augState.Lock()
		augState.Note = "未检测到三选一"
		augState.scans++
		augState.Unlock()
		return false
	}
	res, fresh := scanImageFull(img, true, wide)
	// 屏幕截图认不出时隔几次试一下窗口自画(录像回放的帧不换成实机截图)
	if source == "auto" && src != "replay" && !res.ok && !res.near && !strings.Contains(src, "printwindow") && !capSeenOffer.Load() {
		if capScreenMiss.Add(1)%6 == 0 {
			if wi, wsrc, wox, woy, wh, werr := grabWindowAt(); werr == nil {
				if r2, f2 := scanImageFull(wi, true, true); r2.ok {
					img, src, ox, oy, ghwnd, res, fresh = wi, wsrc, wox, woy, wh, r2, f2
					capPrefWindow.Store(true)
					logf("aug: 屏幕截图认不出三选一, 窗口自画认出来了, 本局改用窗口自画")
				}
			}
		}
	}
	if res.special == "penta" { // 五杀乐队技能卡: 不走三选一流程, 只在卡上标推荐(pentaui.go)
		notePentaOffer(img, res.penta, ox, oy, ghwnd)
	}
	if res.special != "" { // 选属性/五杀技能卡出来了 = 上一屏三选一已经结束: 马上收起(卡位一样, 晚收起的话点这屏的卡会被记成点了上一屏的海克斯)
		augState.Lock()
		on := augState.Active && (augState.Source == "auto" || augState.Source == "f8")
		augState.Unlock()
		if on {
			closeOffer()
		}
	}
	if source == "f8" {
		queueCapture(img, "f8")
		logf("aug: F8 识别(%s %dx%d) ok=%v %s %v", src, res.w, res.h, res.ok, res.reason, res.ocrText)
	} else if res.near {
		queueCapture(img, "near")
	}
	augState.Lock()
	defer augState.Unlock()
	augState.scans++
	if augState.gen != gen { // 扫描期间用户清除/手动选择/三选一收起了, 结果作废
		scanSkipped.Store(true)
		return false
	}
	if (augState.Source == "manual" || augState.Source == "test") && augState.Active && source == "auto" {
		scanSkipped.Store(true)
		return false // 不覆盖手动结果
	}
	augState.ScanMs = time.Since(t0).Milliseconds()
	// 卡位跟踪(augtrack.go): 读到名字的更新进卡位记忆, 显示的是稳定的那份
	now := time.Now()
	nFresh := 0
	byOCR := false
	for _, c := range res.choices {
		if c.By == "ocr" && c.Slot >= 0 && c.Slot < 3 && fresh[c.Slot] {
			nFresh++
			byOCR = true
		}
	}
	activeOCR := augState.Active && len(augState.Choices) > 0 && augState.Choices[0].By == "ocr"
	if byOCR || activeOCR { // 图标路线(没有中文 OCR 的电脑)不走跟踪
		merged := trackOffer(&augState.slots, augState.Active, res.choices, fresh, img.Bounds().Dy(), now)
		switch {
		case nFresh == 0: // 一张都没读到: 当作没有(连续两次收起; 卡片还在时至少能读到一张)
			res.ok = false
			if res.reason == "" {
				res.reason = "未检测到三选一"
			}
		case len(merged) < 2:
			res.ok = false
			if res.reason == "" {
				res.reason = "只读到 1 张卡"
			}
		case !augState.Active && len(merged) < 3 && augState.warm < 1:
			augState.warm++ // 刚弹出只读到两张: 再确认一次
			augState.Note = "只读到两张, 再确认一次"
			scanSkipped.Store(true)
			return false
		default:
			res.choices, res.ok, res.reason = merged, true, ""
		}
		if !res.ok && !augState.Active {
			augState.warm = 0
		}
	}
	if !res.ok {
		augState.Note = res.reason
		augState.pending = ""
		return false
	}
	sig := sigOf(res.choices)
	byOCR = byOCR || (len(res.choices) > 0 && res.choices[0].By == "ocr")
	if !immediate && !byOCR && !augState.Active && augState.pending != sig {
		augState.pending = sig // 只靠图标时等下一次确认; 读到名字的直接采信
		return false
	}
	if sig != augState.pending || !augState.Active {
		names := []string{}
		for _, c := range res.choices {
			n := c.Name
			if c.Best {
				n += "(推荐)"
			}
			names = append(names, n)
		}
		logf("aug: 识别到三选一[%s/%s] %s", source, res.choices[0].By, strings.Join(names, " / "))
		queueCapture(img, "offer")
	}
	augState.pending = sig
	augState.Active, augState.Source, augState.Choices = true, source, res.choices
	augState.At, augState.Note = time.Now(), ""
	augState.champ = champAtStart
	augState.orgX, augState.orgY = ox, oy
	augState.orgW, augState.orgH, augState.hwnd = img.Bounds().Dx(), img.Bounds().Dy(), ghwnd
	return true
}

// augInit 启动时同步载入几何与模板(必须在 HTTP/热键/轮询开始前完成, 之后只读)
func augInit() {
	augLoadGeometry()
	loadAugTemplates()
}

// augWatchLoop 局内(海克斯大乱斗或模式未知)自动识别
// scanShot 最近一次自动扫描的截图(诊断截图用)
type scanShot struct {
	img *image.RGBA
	src string
	at  time.Time
}

var (
	lastScan      atomic.Pointer[scanShot]
	capSeenOffer  atomic.Bool  // 本局认出过三选一
	capScreenMiss atomic.Int64 // 本局屏幕截图连续认不出的次数
)

// 诊断截图: 进游戏(局内接口可用)后这几个时刻还没认出过三选一就存一张。
// 第一次三选一在出生时就弹出, 别人电脑上「没有海克斯推荐」时这几张能看出截到的到底是什么
var diagShotAt = []time.Duration{3 * time.Second, 10 * time.Second, 25 * time.Second}

func augWatchLoop() {
	miss := 0
	diag := map[string]bool{} // 本局记过日志的未识别原因
	black, blackTold := 0, false
	var liveSince time.Time // 本局局内接口第一次可用的时刻
	shots, seenOffer := 0, false
	go augClickLoop()
	for {
		augState.Lock()
		on := augState.Active
		augState.Unlock()
		if on { // 三选一开着时扫快一点(重掷后尽快更新标注)
			time.Sleep(600 * time.Millisecond)
		} else {
			time.Sleep(500 * time.Millisecond) // 没有三选一时只截图看金边(很便宜), 卡片弹出来更快标上
		}
		inGame, mayhem, liveOK, me := session.AugWatchContext()

		augState.Lock()
		src := augState.Source
		active := augState.Active
		// 手动/测试结果保留 5 分钟, 换英雄则失效
		if active && (src == "manual" || src == "test") {
			if time.Since(augState.At) > 5*time.Minute || (augState.champ != 0 && me != 0 && augState.champ != me) {
				augState.Active = false
			}
			augState.Unlock()
			continue
		}
		augState.Unlock()

		if !inGame || !mayhem {
			if active {
				closeOffer()
			}
			miss = 0
			if len(diag) > 0 || black > 0 || blackTold || !liveSince.IsZero() {
				diag, black, blackTold = map[string]bool{}, 0, false
				liveSince, shots, seenOffer = time.Time{}, 0, false
				capPrefWindow.Store(false)
				capSeenOffer.Store(false)
				capScreenMiss.Store(0)
			}
			continue
		}
		if liveOK && liveSince.IsZero() {
			liveSince = time.Now()
		}
		if augScanOnce(false, "auto") {
			miss, black, seenOffer = 0, 0, true
			capSeenOffer.Store(true)
			continue
		}
		augState.Lock()
		act := augState.Active
		note := augState.Note
		augState.Unlock()
		augDiag(note, diag, &black, &blackTold)
		if !seenOffer && !liveSince.IsZero() && shots < len(diagShotAt) && time.Since(liveSince) >= diagShotAt[shots] {
			// 只用本局、这几秒内的截图(截图一直失败时不占名额, 也不拿上一局的)
			if sh := lastScan.Load(); sh != nil && sh.at.After(liveSince) && time.Since(sh.at) < 3*time.Second {
				shots++
				queueCapture(sh.img, "diag")
				logf("aug: 诊断截图 %d/%d(%s %dx%d, 未识别: %s)", shots, len(diagShotAt), sh.src, sh.img.Bounds().Dx(), sh.img.Bounds().Dy(), note)
			} else if time.Since(liveSince) >= diagShotAt[shots]+5*time.Second {
				shots++ // 一直截不到图: 放弃这一张(原因已经记在日志里)
			}
		}
		if act && !scanSkipped.Load() {
			miss++
			if miss >= 2 { // 连续两次一张都读不到 = 已选完/关掉了
				closeOffer()
				miss = 0
			}
		}
	}
}

// augDiag 自动扫描没认出来时: 每种原因每局记一次日志(别人电脑上不出标注时, 日志能看出卡在截图/文字识别/找卡哪一步);
// 截图持续黑屏(全屏模式)弹一次提示, 不然玩家只会觉得「没有海克斯推荐」
func augDiag(note string, seen map[string]bool, black *int, told *bool) {
	if note == "" {
		return
	}
	if strings.Contains(note, "黑屏") {
		*black++
		if *black >= 8 && !*told {
			*told = true
			guiNotify("三选一识别不了", "游戏截图是黑的(多半是全屏模式)。游戏设置 → 视频 → 窗口模式改成「无边框」。")
		}
	} else {
		*black = 0
	}
	key := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' || r == '.' {
			return -1
		}
		return r
	}, note)
	if !seen[key] && len(seen) < 15 {
		seen[key] = true
		logf("aug: 本局首次出现的未识别原因: %s", note)
	}
}

// closeOffer 三选一结束: 收起标注, 根据最后点击的卡记录选中的海克斯
func closeOffer() {
	augState.Lock()
	choices := append([]augChoice(nil), augState.Choices...)
	latest := slotLatestIDs(&augState.slots)
	src := augState.Source
	augState.Active = false
	augState.gen++ // 在途的扫描作废(收起后不会被旧截图画回来)
	augState.slots, augState.warm = [3]slotTrack{}, 0
	augState.Unlock()
	stickerOfferClosed()
	if src == "auto" || src == "f8" {
		augOfferClosed(choices, latest)
	}
}

func augOrigin() (orgX, orgY int) {
	augState.Lock()
	defer augState.Unlock()
	return augState.orgX, augState.orgY
}

func augOverlaySnapshot(allowTest bool) (ok bool, hideWhy string, hwnd uintptr, orgX, orgY, orgW, orgH, champ int, cs []augChoice) {
	augState.Lock()
	defer augState.Unlock()
	ok = augState.Active && (augState.Source == "auto" || augState.Source == "f8" || (allowTest && augState.Source == "test"))
	if ok && augState.Source != "test" && time.Since(augState.At) > 6*time.Second {
		ok, hideWhy = false, "超过 6 秒没扫到卡"
	}
	hwnd, orgX, orgY, orgW, orgH, champ = augState.hwnd, augState.orgX, augState.orgY, augState.orgW, augState.orgH, augState.champ
	if ok {
		for _, c := range augState.Choices {
			if c.CardR > c.CardL && c.CardB > c.CardT {
				c.Best = false
				cs = append(cs, c)
			}
		}
	}
	return ok, hideWhy, hwnd, orgX, orgY, orgW, orgH, champ, cs
}

func augClickTargets() (active bool, rects [][4]int, ids []string, slots []int) {
	augState.Lock()
	defer augState.Unlock()
	active = augState.Active && (augState.Source == "auto" || augState.Source == "f8")
	for _, c := range augState.Choices {
		rects = append(rects, [4]int{augState.orgX + c.CardL, augState.orgY + c.CardT, augState.orgX + c.CardR, augState.orgY + c.CardB})
		ids = append(ids, c.ID)
		slots = append(slots, c.Slot)
	}
	return active, rects, ids, slots
}

func augCurrentGen() int {
	augState.Lock()
	defer augState.Unlock()
	return augState.gen
}

func augIsActive() bool {
	augState.Lock()
	defer augState.Unlock()
	return augState.Active
}

func augTestSetOffer(choices []augChoice, orgW, orgH, champ int) {
	augState.Lock()
	defer augState.Unlock()
	augState.gen++
	augState.Active, augState.Source, augState.Choices, augState.At = true, "test", append([]augChoice(nil), choices...), time.Now()
	augState.orgX, augState.orgY, augState.orgW, augState.orgH, augState.hwnd, augState.champ = 0, 0, orgW, orgH, 0, champ
}

// ---------- 全局热键 F8 ----------

func augHotkeyLoop() {
	runtime.LockOSThread()
	const vkF8 = 0x77
	if r, _, _ := procRegHotKey.Call(0, 1, 0x4000 /*MOD_NOREPEAT*/, vkF8); r == 0 {
		logf("aug: F8 热键注册失败(可能被别的程序占用)")
		return
	}
	logf("aug: F8 热键已注册")
	var msg struct {
		HWnd    uintptr
		Message uint32
		WParam  uintptr
		LParam  uintptr
		Time    uint32
		Pt      struct{ X, Y int32 }
		Private uint32
	}
	for {
		r, _, _ := procGetMessage.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if v := int32(r); v == 0 || v == -1 { // BOOL 是 32 位, -1 = 出错
			break
		}
		if msg.Message == 0x0312 { // WM_HOTKEY
			go augScanOnce(true, "f8")
		}
	}
}

// ---------- 校准 ----------

var calib struct {
	sync.Mutex
	img *image.RGBA
	src string
	at  time.Time
}

func calibFile() string { return filepath.Join(dataDir(), "aug_calibrate.jpg") }

// ---------- HTTP ----------

func handleAug(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, "/aug/")
	q := r.URL.Query()
	js := func(code int, v any) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	switch path {
	case "state":
		augState.Lock()
		out := map[string]any{"active": augState.Active, "source": augState.Source, "choices": augState.Choices,
			"at": augState.At.Format("15:04:05"), "note": augState.Note, "scanMs": augState.ScanMs,
			"tmplN": len(augTmpls), "augN": len(augByID), "ocr": ocrStatus()}
		augState.Unlock()
		out["inGame"], out["mode"] = session.AugHTTPState()
		out["geo"] = geo()
		js(200, out)

	case "scan": // 手动扫描当前屏幕
		found := augScanOnce(true, "f8")
		augState.Lock()
		note := augState.Note
		augState.Unlock()
		js(200, map[string]any{"found": found, "note": note})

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
			js(400, map[string]any{"error": "没选强化"})
			return
		}
		markBest(cs)
		augState.Lock()
		augState.gen++
		augState.Active, augState.Source, augState.Choices = true, "manual", cs
		augState.At, augState.Note, augState.champ = time.Now(), "", me
		augState.Unlock()
		js(200, map[string]any{"ok": true, "choices": cs})

	case "clear":
		augState.Lock()
		augState.gen++
		augState.Active, augState.Choices, augState.Source = false, nil, ""
		augState.Unlock()
		js(200, map[string]any{"ok": true})

	case "icon":
		raw, err := augAssets.ReadFile("assets/augicons/" + filepath.Base(q.Get("id")) + ".png")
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
			js(500, map[string]any{"error": err.Error()})
			return
		}
		calib.Lock()
		calib.img, calib.src, calib.at = img, src, time.Now()
		calib.Unlock()
		if f, err := os.Create(calibFile()); err == nil {
			jpeg.Encode(f, img, &jpeg.Options{Quality: 90})
			f.Close()
		}
		js(200, map[string]any{"ok": true, "w": img.Bounds().Dx(), "h": img.Bounds().Dy(), "source": src,
			"geo": geo(), "file": calibFile()})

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
				augGeoMu.Lock()
				augGeo = augGeoDefault
				augGeoMu.Unlock()
				os.Remove(augGeoFile())
				js(200, map[string]any{"ok": true, "geo": geo()})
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
				js(400, map[string]any{"error": "参数超出范围"})
				return
			}
			g.V, g.Source = 2, "calibrated"
			augGeoMu.Lock()
			augGeo = g
			augGeoMu.Unlock()
			_ = atomicfile.WriteJSON(augGeoFile(), g, "  ")
			logf("aug: 保存校准几何 %+v", g)
		}
		js(200, map[string]any{"ok": true, "geo": geo()})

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
			js(404, map[string]any{"error": "还没有校准截图"})
			return
		}
		if !scanBusy.CompareAndSwap(false, true) {
			js(409, map[string]any{"error": "正在识别中, 稍后再试"})
			return
		}
		t0 := time.Now()
		res := scanImage(img, q.Get("ocr") != "0")
		scanBusy.Store(false)
		dbg := []map[string]any{}
		for _, h := range res.hits {
			m := map[string]any{"x": round3(h.x / float64(res.w)), "y": round3(h.y / float64(res.h)),
				"size": round3(h.size / float64(res.h)), "score": round3(h.score), "id": round3(h.id), "second": round3(h.second)}
			if h.tmpl != nil {
				m["ids"] = h.tmpl.ids
			}
			dbg = append(dbg, m)
		}
		out := map[string]any{"ok": res.ok, "reason": res.reason, "choices": res.choices, "debug": dbg, "ocr": res.ocrText,
			"ms": time.Since(t0).Milliseconds()}
		if res.ok && q.Get("apply") != "" {
			augState.Lock()
			augState.gen++
			augState.Active, augState.Source, augState.Choices, augState.At = true, "test", res.choices, time.Now()
			augState.orgX, augState.orgY = 0, 0 // 测试图按主屏左上角对齐(覆盖层调试用)
			augState.orgW, augState.orgH, augState.hwnd = img.Bounds().Dx(), img.Bounds().Dy(), 0
			augState.Unlock()
			if q.Get("preview") != "" { // 覆盖层合成到这张截图上, 核对遮挡
				p := filepath.Join(dataDir(), "aug_preview.jpg")
				if f, err := os.Create(p); err == nil {
					_ = jpeg.Encode(f, devPreview(img), &jpeg.Options{Quality: 90})
					f.Close()
					out["preview"] = p
				}
			}
		}
		js(200, out)

	default:
		http.NotFound(w, r)
	}
}
