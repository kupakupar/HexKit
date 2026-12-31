// gui_draw.go — 原生界面的绘图基础: 预乘 alpha 画布、圆角矩形、GDI 文字栅格、图标加载缓存、分层窗口更新
package main

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"math"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

type rgba4 struct{ r, g, b, a float32 }

func hexc(c uint32, a float32) rgba4 {
	return rgba4{float32(c>>16&0xff) / 255, float32(c>>8&0xff) / 255, float32(c&0xff) / 255, a}
}

// LoL 客户端配色
var (
	cGold1  = hexc(0xF0E6D2, 1)
	cGold2  = hexc(0xC8AA6E, 1)
	cGold3  = hexc(0xC89B3C, 1)
	cGold4  = hexc(0x785A28, 1)
	cGold5  = hexc(0x463714, 1)
	cGrey1  = hexc(0xA09B8C, 1)
	cGrey15 = hexc(0x5B5A56, 1)
	cGrey2  = hexc(0x3C3C41, 1)
	cBlue1  = hexc(0xCDFAFA, 1)
	cBlue2  = hexc(0x0AC8B9, 1)
	cBlack  = hexc(0x010A13, 1)
	cRed    = hexc(0xE84057, 1)
)

// ---------- 画布 ----------

type canvas struct {
	w, h int
	px   []float32 // r,g,b,a 预乘, 0..1
}

func newCanvas(w, h int) *canvas { return &canvas{w: w, h: h, px: make([]float32, w*h*4)} }

func (c *canvas) put(x, y int, col rgba4, cov float32) {
	if x < 0 || y < 0 || x >= c.w || y >= c.h || cov <= 0 {
		return
	}
	if cov > 1 {
		cov = 1
	}
	k := col.a * cov
	i := (y*c.w + x) * 4
	c.px[i] = col.r*k + c.px[i]*(1-k)
	c.px[i+1] = col.g*k + c.px[i+1]*(1-k)
	c.px[i+2] = col.b*k + c.px[i+2]*(1-k)
	c.px[i+3] = k + c.px[i+3]*(1-k)
}

// sdRound 点到圆角矩形边界的有符号距离(内部为负)
func sdRound(px, py, x0, y0, x1, y1, rad float64) float64 {
	cx, cy := (x0+x1)/2, (y0+y1)/2
	hx, hy := (x1-x0)/2-rad, (y1-y0)/2-rad
	dx, dy := math.Abs(px-cx)-hx, math.Abs(py-cy)-hy
	return math.Hypot(math.Max(dx, 0), math.Max(dy, 0)) + math.Min(math.Max(dx, dy), 0) - rad
}

func (c *canvas) fillRound(x0, y0, x1, y1, rad float64, col rgba4) {
	for y := int(y0) - 1; y <= int(y1)+1; y++ {
		for x := int(x0) - 1; x <= int(x1)+1; x++ {
			d := sdRound(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad)
			c.put(x, y, col, float32(0.5-d))
		}
	}
}

func (c *canvas) strokeRound(x0, y0, x1, y1, rad, th float64, col rgba4) {
	for y := int(y0 - th - 1); y <= int(y1+th+1); y++ {
		for x := int(x0 - th - 1); x <= int(x1+th+1); x++ {
			d := math.Abs(sdRound(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad))
			c.put(x, y, col, float32(th/2+0.5-d))
		}
	}
}

func (c *canvas) fillRect(x0, y0, x1, y1 float64, col rgba4) { c.fillRound(x0, y0, x1, y1, 0, col) }

// diamond 小菱形装饰
func (c *canvas) diamond(cx, cy, r float64, col rgba4) {
	for y := int(cy - r - 1); y <= int(cy+r+1); y++ {
		for x := int(cx - r - 1); x <= int(cx+r+1); x++ {
			d := math.Abs(float64(x)+0.5-cx) + math.Abs(float64(y)+0.5-cy) - r
			c.put(x, y, col, float32(0.5-d))
		}
	}
}

// vgrad 竖向渐变填充(圆角)
func (c *canvas) vgrad(x0, y0, x1, y1, rad float64, top, bot rgba4) {
	for y := int(y0) - 1; y <= int(y1)+1; y++ {
		t := float32(math.Max(0, math.Min(1, (float64(y)-y0)/math.Max(1, y1-y0))))
		col := rgba4{top.r + (bot.r-top.r)*t, top.g + (bot.g-top.g)*t, top.b + (bot.b-top.b)*t, top.a + (bot.a-top.a)*t}
		for x := int(x0) - 1; x <= int(x1)+1; x++ {
			d := sdRound(float64(x)+0.5, float64(y)+0.5, x0, y0, x1, y1, rad)
			c.put(x, y, col, float32(0.5-d))
		}
	}
}

func (c *canvas) toBGRA(dst []byte) {
	for i := 0; i < c.w*c.h; i++ {
		p := c.px[i*4 : i*4+4]
		dst[i*4] = byte(math.Min(255, float64(p[2])*255+0.5))
		dst[i*4+1] = byte(math.Min(255, float64(p[1])*255+0.5))
		dst[i*4+2] = byte(math.Min(255, float64(p[0])*255+0.5))
		dst[i*4+3] = byte(math.Min(255, float64(p[3])*255+0.5))
	}
}

// ---------- 文字 ----------

type textMask struct {
	w, h int
	cov  []uint8
}

type textKey struct {
	s    string
	px   int
	bold bool
}

var textCache = struct {
	sync.Mutex
	m map[textKey]*textMask
}{m: map[textKey]*textMask{}}

func rasterText(s string, px int, bold bool) *textMask {
	k := textKey{s, px, bold}
	textCache.Lock()
	if m := textCache.m[k]; m != nil {
		textCache.Unlock()
		return m
	}
	textCache.Unlock()
	m := rasterTextGDI(s, px, bold)
	textCache.Lock()
	if len(textCache.m) > 3000 {
		textCache.m = map[textKey]*textMask{}
	}
	textCache.m[k] = m
	textCache.Unlock()
	return m
}

func rasterTextGDI(s string, px int, bold bool) *textMask {
	if s == "" {
		return &textMask{}
	}
	hdc, _, _ := procGetDC.Call(0)
	defer procReleaseDC.Call(0, hdc)
	mdc, _, _ := procCreateCompDC.Call(hdc)
	defer procDeleteDC.Call(mdc)
	weight := 400
	if bold {
		weight = 700
	}
	font, _, _ := procCreateFontW.Call(uintptr(-px), 0, 0, 0, uintptr(weight), 0, 0, 0, 1 /*DEFAULT_CHARSET*/, 0, 0,
		4 /*ANTIALIASED_QUALITY*/, 0, uintptr(unsafe.Pointer(utf16p("Microsoft YaHei UI"))))
	defer procDeleteObject.Call(font)
	oldFont, _, _ := procSelectObject.Call(mdc, font)
	defer procSelectObject.Call(mdc, oldFont)
	u, err := syscall.UTF16FromString(strings.ReplaceAll(s, "\x00", ""))
	if err != nil || len(u) < 2 {
		return &textMask{}
	}
	n := len(u) - 1
	var sz struct{ CX, CY int32 }
	procGetTextExtent.Call(mdc, uintptr(unsafe.Pointer(&u[0])), uintptr(n), uintptr(unsafe.Pointer(&sz)))
	w, h := int(sz.CX)+2, int(sz.CY)+2
	if w <= 2 || h <= 2 || w > 4000 || h > 400 {
		return &textMask{}
	}
	var bi bitmapInfoHeader
	bi.Size = int32(unsafe.Sizeof(bi))
	bi.Width, bi.Height, bi.Planes, bi.BitCount = int32(w), int32(-h), 1, 32
	var bits unsafe.Pointer
	dib, _, _ := procCreateDIBSection.Call(mdc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if dib == 0 || bits == nil {
		return &textMask{}
	}
	defer procDeleteObject.Call(dib)
	oldBmp, _, _ := procSelectObject.Call(mdc, dib)
	defer procSelectObject.Call(mdc, oldBmp)
	procSetBkMode.Call(mdc, 1 /*TRANSPARENT*/)
	procSetTextColor.Call(mdc, 0x00FFFFFF)
	procTextOutW.Call(mdc, 1, 1, uintptr(unsafe.Pointer(&u[0])), uintptr(n))
	procGdiFlush.Call()
	raw := unsafe.Slice((*byte)(bits), w*h*4)
	m := &textMask{w: w, h: h, cov: make([]uint8, w*h)}
	for i := 0; i < w*h; i++ {
		m.cov[i] = raw[i*4+1]
	}
	return m
}

func (c *canvas) mask(x, y int, m *textMask, col rgba4) {
	if c.h <= 0 { // 只量高度的画布(drawItems)
		return
	}
	for j := 0; j < m.h; j++ {
		for i := 0; i < m.w; i++ {
			if v := m.cov[j*m.w+i]; v > 0 {
				c.put(x+i, y+j, col, float32(v)/255)
			}
		}
	}
}

// text 画文字, 返回宽高
func (c *canvas) text(x, y int, s string, px int, bold bool, col rgba4) (int, int) {
	m := rasterText(s, px, bold)
	c.mask(x, y, m, col)
	return m.w, m.h
}

// textOutlined 带黑色描边的文字(局内覆盖层, 任何背景下都看得清)
func (c *canvas) textOutlined(x, y int, s string, px int, bold bool, col rgba4) (int, int) {
	m := rasterText(s, px, bold)
	sh := rgba4{0, 0, 0, 0.85 * col.a}
	for _, d := range [][2]int{{-1, 0}, {1, 0}, {0, -1}, {0, 1}, {-1, -1}, {1, 1}, {-1, 1}, {1, -1}, {0, 2}} {
		c.mask(x+d[0], y+d[1], m, sh)
	}
	c.mask(x, y, m, col)
	return m.w, m.h
}

func textSize(s string, px int, bold bool) (int, int) {
	m := rasterText(s, px, bold)
	return m.w, m.h
}

// ---------- 图标加载与缓存 ----------
// 来源: "dd:<path>" ddragon / "cd:<path>" communitydragon(都走本地磁盘缓存) / "aug:<id>" 内嵌强化图标

type scaledImg struct {
	w, h int
	px   []float32 // 预乘
}

var imgCache = struct {
	sync.Mutex
	raw     map[string]image.Image
	loading map[string]bool
	failed  map[string]time.Time // 下载失败的时刻: 过一会儿再试(国服连 ddragon 时常超时, 以前失败一次整局都是空框)
	tries   map[string]int
	scaled  map[string]*scaledImg
	gen     int // 每加载完一张 +1, 界面据此重绘
}{raw: map[string]image.Image{}, loading: map[string]bool{}, failed: map[string]time.Time{}, tries: map[string]int{}, scaled: map[string]*scaledImg{}}

func imgGen() int {
	imgCache.Lock()
	defer imgCache.Unlock()
	return imgCache.gen
}

func itemSrc(id string) string { return "dd:" + curDB().DDragon + "/img/item/" + id + ".png" }
func champSrc(c *dbChamp) string {
	return "dd:" + curDB().DDragon + "/img/champion/" + c.Key + ".png"
}
func augSrc(id string) string { return "aug:" + id }
func spellSrc(img string) string {
	return "dd:" + curDB().DDragon + "/img/spell/" + img
}
func runeSrc(r *dbRune) string {
	switch {
	case strings.HasPrefix(r.Icon, "img:"):
		return "dd:img/" + strings.TrimPrefix(r.Icon, "img:")
	case strings.HasPrefix(r.Icon, "cd:"):
		return "cd:plugins/rcp-be-lol-game-data/global/default/v1/perk-images/statmods/" + strings.TrimPrefix(r.Icon, "cd:")
	}
	return ""
}

// getIcon 取缩放好的图标; 还没加载就后台加载并返回 nil(加载完 imgCache.gen 变化, 界面会重绘)
func getIcon(src string, size int) *scaledImg {
	if src == "" || size <= 0 {
		return nil
	}
	key := src + "@" + itoa(size)
	imgCache.Lock()
	if s := imgCache.scaled[key]; s != nil {
		imgCache.Unlock()
		return s
	}
	raw := imgCache.raw[src]
	if raw == nil {
		if iconLoadDueLocked(src) {
			imgCache.loading[src] = true
			go loadIcon(src)
		}
		imgCache.Unlock()
		return nil
	}
	imgCache.Unlock()
	s := scaleImage(raw, size)
	imgCache.Lock()
	if len(imgCache.scaled) > 600 { // 缩放缓存上限(换分辨率/DPI 后旧尺寸不再用)
		imgCache.scaled = map[string]*scaledImg{}
	}
	if len(imgCache.raw) > 1500 {
		imgCache.raw = map[string]image.Image{}
	}
	imgCache.scaled[key] = s
	imgCache.Unlock()
	return s
}

var skipAsyncIcons bool // 单测离线模式: 跳过后台图标下载/读盘, 避免并发写入 t.TempDir()/imgcache 导致清理竞态

// iconLoadDueLocked 这张图该不该(再)去加载: 没在加载, 且没失败过或离上次失败够久(20 秒、40 秒…最多 5 分钟)。调用方持 imgCache 锁
func iconLoadDueLocked(src string) bool {
	if skipAsyncIcons {
		return false
	}
	if imgCache.loading[src] {
		return false
	}
	at, bad := imgCache.failed[src]
	return !bad || time.Since(at) > min(5*time.Minute, time.Duration(imgCache.tries[src])*20*time.Second)
}

func loadIcon(src string) {
	var b []byte
	var err error
	switch {
	case strings.HasPrefix(src, "aug:"):
		b, err = augAssetRead("assets/augicons/" + strings.TrimPrefix(src, "aug:") + ".png")
	case strings.HasPrefix(src, "dd:"):
		b, err = fetchCached("dd", strings.TrimPrefix(src, "dd:"))
	case strings.HasPrefix(src, "cd:"):
		b, err = fetchCached("cd", strings.TrimPrefix(src, "cd:"))
	}
	var im image.Image
	if err == nil {
		if bytes.HasPrefix(b, []byte("\x89PNG")) {
			im, err = png.Decode(bytes.NewReader(b))
		} else {
			im, err = jpeg.Decode(bytes.NewReader(b))
		}
	}
	imgCache.Lock()
	delete(imgCache.loading, src)
	if err != nil || im == nil {
		imgCache.failed[src] = time.Now()
		imgCache.tries[src]++
		// 到重试时间时让界面重画一次(界面只在内容变了才重画, 不推一下就没人再来取这张图)
		time.AfterFunc(min(5*time.Minute, time.Duration(imgCache.tries[src])*20*time.Second)+time.Second, func() {
			imgCache.Lock()
			imgCache.gen++
			imgCache.Unlock()
		})
		if imgCache.tries[src] == 1 || imgCache.tries[src]%5 == 0 {
			logf("img: 图标下载失败(第 %d 次, 稍后重试) %s: %v", imgCache.tries[src], src, err)
		}
	} else {
		imgCache.raw[src] = im
		delete(imgCache.failed, src)
	}
	imgCache.gen++
	imgCache.Unlock()
}

// scaleImage 区域平均缩放到 size×size(预乘 alpha)
func scaleImage(src image.Image, size int) *scaledImg {
	b := src.Bounds()
	out := &scaledImg{w: size, h: size, px: make([]float32, size*size*4)}
	for y := 0; y < size; y++ {
		y0, y1 := b.Min.Y+y*b.Dy()/size, b.Min.Y+(y+1)*b.Dy()/size
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < size; x++ {
			x0, x1 := b.Min.X+x*b.Dx()/size, b.Min.X+(x+1)*b.Dx()/size
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bb, a, n float64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					pr, pg, pb, pa := src.At(sx, sy).RGBA()
					r += float64(pr)
					g += float64(pg)
					bb += float64(pb)
					a += float64(pa)
					n++
				}
			}
			i := (y*size + x) * 4
			out.px[i] = float32(r / n / 65535)
			out.px[i+1] = float32(g / n / 65535)
			out.px[i+2] = float32(bb / n / 65535)
			out.px[i+3] = float32(a / n / 65535)
		}
	}
	return out
}

// image 把预乘图标画到 (x,y), alpha 整体透明度, gray>0 时去色(已拥有的装备变暗)
func (c *canvas) image(x, y int, s *scaledImg, alpha float32, gray bool) {
	if s == nil || c.h <= 0 {
		return
	}
	for j := 0; j < s.h; j++ {
		for i := 0; i < s.w; i++ {
			p := s.px[(j*s.w+i)*4:]
			a := p[3] * alpha
			if a <= 0 {
				continue
			}
			r, g, b := p[0], p[1], p[2]
			if gray {
				l := 0.3*r + 0.59*g + 0.11*b
				r, g, b = l, l, l
			}
			px, py := x+i, y+j
			if px < 0 || py < 0 || px >= c.w || py >= c.h {
				continue
			}
			k := (py*c.w + px) * 4
			c.px[k] = r*alpha + c.px[k]*(1-a)
			c.px[k+1] = g*alpha + c.px[k+1]*(1-a)
			c.px[k+2] = b*alpha + c.px[k+2]*(1-a)
			c.px[k+3] = a + c.px[k+3]*(1-a)
		}
	}
}

// imageRound 圆形裁切的图标(头像)
func (c *canvas) imageRound(x, y int, s *scaledImg) {
	if s == nil {
		return
	}
	r := float64(s.w) / 2
	for j := 0; j < s.h; j++ {
		for i := 0; i < s.w; i++ {
			d := math.Hypot(float64(i)+0.5-r, float64(j)+0.5-r) - r
			cov := float32(math.Max(0, math.Min(1, 0.5-d)))
			if cov <= 0 {
				continue
			}
			p := s.px[(j*s.w+i)*4:]
			a := p[3] * cov
			px, py := x+i, y+j
			if px < 0 || py < 0 || px >= c.w || py >= c.h {
				continue
			}
			k := (py*c.w + px) * 4
			c.px[k] = p[0]*cov + c.px[k]*(1-a)
			c.px[k+1] = p[1]*cov + c.px[k+1]*(1-a)
			c.px[k+2] = p[2]*cov + c.px[k+2]*(1-a)
			c.px[k+3] = a + c.px[k+3]*(1-a)
		}
	}
}

// ---------- 分层窗口更新 ----------

// layeredShow 把画布贴到分层窗口(x,y 为屏幕物理坐标)并显示
func layeredShow(hwnd uintptr, cv *canvas, x, y int, topmost bool) bool {
	if cv == nil || cv.w <= 0 || cv.h <= 0 {
		return false
	}
	hdc, _, _ := procGetDC.Call(0)
	defer procReleaseDC.Call(0, hdc)
	mdc, _, _ := procCreateCompDC.Call(hdc)
	defer procDeleteDC.Call(mdc)
	var bi bitmapInfoHeader
	bi.Size = int32(unsafe.Sizeof(bi))
	bi.Width, bi.Height, bi.Planes, bi.BitCount = int32(cv.w), int32(-cv.h), 1, 32
	var bits unsafe.Pointer
	dib, _, _ := procCreateDIBSection.Call(mdc, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if dib == 0 || bits == nil {
		return false
	}
	defer procDeleteObject.Call(dib)
	old, _, _ := procSelectObject.Call(mdc, dib)
	defer procSelectObject.Call(mdc, old)
	cv.toBGRA(unsafe.Slice((*byte)(bits), cv.w*cv.h*4))
	ptDst := winPoint{int32(x), int32(y)}
	size := struct{ CX, CY int32 }{int32(cv.w), int32(cv.h)}
	ptSrc := winPoint{}
	blend := [4]byte{0, 0, 255, 1} // AC_SRC_OVER, 常量 alpha 255, AC_SRC_ALPHA
	r, _, _ := procUpdateLayeredWindow.Call(hwnd, hdc, uintptr(unsafe.Pointer(&ptDst)), uintptr(unsafe.Pointer(&size)),
		mdc, uintptr(unsafe.Pointer(&ptSrc)), 0, uintptr(unsafe.Pointer(&blend)), 2 /*ULW_ALPHA*/)
	if r == 0 {
		return false
	}
	procShowWindow.Call(hwnd, swShowNoActivate)
	if topmost {
		procSetWindowPos.Call(hwnd, hwndTopmost, 0, 0, 0, 0, swpNoSize|swpNoMove|swpNoActivate)
	}
	return true
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}
