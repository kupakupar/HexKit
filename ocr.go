// ocr.go — 调用 Windows 自带 OCR(Windows.Media.Ocr)识别海克斯卡片上的中文名字
//
// 零依赖: 起一个常驻的隐藏 PowerShell 进程加载 WinRT OCR, 通过 stdin 传图片路径、stdout 回 JSON。
// 需要系统装有中文 OCR 语言组件(中文 Windows 默认就有); 没有则自动退回纯图标识别。
package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode"
)

const ocrScript = `
$ErrorActionPreference = 'Stop'
[Console]::InputEncoding = [Text.Encoding]::UTF8
[Console]::OutputEncoding = [Text.Encoding]::UTF8
Add-Type -AssemblyName System.Runtime.WindowsRuntime
$null = [Windows.Storage.StorageFile, Windows.Storage, ContentType = WindowsRuntime]
$null = [Windows.Media.Ocr.OcrEngine, Windows.Foundation, ContentType = WindowsRuntime]
$null = [Windows.Graphics.Imaging.BitmapDecoder, Windows.Graphics, ContentType = WindowsRuntime]
$null = [Windows.Globalization.Language, Windows.Globalization, ContentType = WindowsRuntime]
$asTask = ([System.WindowsRuntimeSystemExtensions].GetMethods() | Where-Object { $_.Name -eq 'AsTask' -and $_.GetParameters().Count -eq 1 -and $_.GetParameters()[0].ParameterType.Name -eq 'IAsyncOperation` + "`" + `1' })[0]
function Await($op, [type]$t) { $task = $asTask.MakeGenericMethod($t).Invoke($null, @($op)); $null = $task.Wait(-1); $task.Result }
$eng = [Windows.Media.Ocr.OcrEngine]::TryCreateFromLanguage([Windows.Globalization.Language]::new('zh-Hans-CN'))
if (-not $eng) { [Console]::Out.WriteLine('NOZH'); exit 2 }
[Console]::Out.WriteLine('READY')
while ($null -ne ($p = [Console]::In.ReadLine())) {
  $s = $null; $b = $null
  try {
    $f = Await ([Windows.Storage.StorageFile]::GetFileFromPathAsync($p)) ([Windows.Storage.StorageFile])
    $s = Await ($f.OpenAsync([Windows.Storage.FileAccessMode]::Read)) ([Windows.Storage.Streams.IRandomAccessStream])
    $d = Await ([Windows.Graphics.Imaging.BitmapDecoder]::CreateAsync($s)) ([Windows.Graphics.Imaging.BitmapDecoder])
    $b = Await ($d.GetSoftwareBitmapAsync()) ([Windows.Graphics.Imaging.SoftwareBitmap])
    $r = Await ($eng.RecognizeAsync($b)) ([Windows.Media.Ocr.OcrResult])
    $out = @(); $li = 0
    foreach ($l in $r.Lines) {
      foreach ($w in $l.Words) { $bb = $w.BoundingRect
        $out += @{ t = $w.Text; l = $li; x = [int]$bb.X; y = [int]$bb.Y; w = [int]$bb.Width; h = [int]$bb.Height } }
      $li++
    }
    [Console]::Out.WriteLine((ConvertTo-Json -Compress -Depth 4 @{ ok = $true; lines = @($out) }))
  } catch { [Console]::Out.WriteLine((ConvertTo-Json -Compress @{ ok = $false; err = $_.Exception.Message })) }
  finally {
    if ($b) { try { $b.Dispose() } catch {} }
    if ($s) { try { $s.Dispose() } catch {} }
  }
}
`

// ocrLine 一个识别出的词(中文通常一个字一个词); L 为所在行号
type ocrLine struct {
	T string `json:"t"`
	L int    `json:"l"`
	X int    `json:"x"`
	Y int    `json:"y"`
	W int    `json:"w"`
	H int    `json:"h"`
}

var ocr struct {
	sync.Mutex
	cmd      *exec.Cmd
	in       io.WriteCloser
	out      *bufio.Reader
	lines    chan string
	seq      int
	prev     string // 上一张临时图(PowerShell 可能还映射着, 下次再删)
	broken   bool   // 启动失败(没装中文 OCR 等), 不再重试
	note     string // 状态说明
	started  time.Time
	stderr   *capBuf // PowerShell 的错误输出(启动失败时写进日志)
	timeouts int     // 启动超时次数(安全软件拦截/机器很慢)
}

// capBuf 只留前 2KB 的输出
type capBuf struct {
	mu sync.Mutex
	b  []byte
}

func (c *capBuf) Write(p []byte) (int, error) {
	c.mu.Lock()
	if n := 2048 - len(c.b); n > 0 {
		c.b = append(c.b, p[:min(len(p), n)]...)
	}
	c.mu.Unlock()
	return len(p), nil
}

func (c *capBuf) String() string {
	if c == nil {
		return ""
	}
	c.mu.Lock()
	s := strings.Join(strings.Fields(string(c.b)), " ")
	c.mu.Unlock()
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300])
	}
	return s
}

// ocrGiveUp 文字识别用不了: 记日志、提示一次, 之后只用图标识别
func ocrGiveUp(note, detail string) {
	ocr.broken, ocr.note = true, note
	logf("ocr: %s (%s)", note, detail)
	guiNotify("三选一识别会变差", note)
}

func ocrStart() error {
	if ocr.cmd != nil {
		return nil
	}
	if ocr.broken {
		return fmt.Errorf("%s", ocr.note)
	}
	if old, _ := filepath.Glob(filepath.Join(dataDir(), "ocr_tmp*.png")); len(old) > 0 {
		for _, f := range old {
			os.Remove(f)
		}
	}
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", ocrScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000 /*CREATE_NO_WINDOW*/}
	ocr.stderr = &capBuf{}
	cmd.Stderr = ocr.stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	outp, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		ocrGiveUp("启动不了 PowerShell(可能被安全软件拦截), 三选一改用图标识别", err.Error())
		return err
	}
	ocr.cmd, ocr.in, ocr.out, ocr.started = cmd, in, bufio.NewReader(outp), time.Now()
	ocr.lines = make(chan string, 4)
	go func(r *bufio.Reader, ch chan string) {
		for {
			s, err := r.ReadString('\n')
			if err != nil {
				close(ch)
				return
			}
			ch <- strings.TrimSpace(strings.TrimPrefix(s, "\ufeff"))
		}
	}(ocr.out, ocr.lines)
	select {
	case s, ok := <-ocr.lines:
		if ok && s == "READY" {
			ocr.note = "系统 OCR 就绪"
			logf("ocr: Windows OCR(zh-Hans-CN) 就绪, 用时 %v", time.Since(ocr.started).Round(time.Millisecond))
			return nil
		}
		ocrKill()
		time.Sleep(200 * time.Millisecond) // 让错误输出写完
		// 别人的电脑可能没装/被拦: 提示一次, 不然只会觉得「没有海克斯推荐」
		if s == "NOZH" {
			ocrGiveUp("系统缺少中文文字识别组件, 三选一改用图标识别。设置 → 时间和语言 → 语言和区域 → 添加「中文(简体)」后重启 HexKit。", s)
		} else {
			ocrGiveUp("系统文字识别用不了, 三选一改用图标识别(准确率差一些)", s+" "+ocr.stderr.String())
		}
		return fmt.Errorf("%s", ocr.note)
	case <-time.After(15 * time.Second):
		ocrKill()
		ocr.timeouts++
		ocr.note = "系统 OCR 启动超时"
		logf("ocr: 系统文字识别 15 秒没启动起来(第 %d 次) %s", ocr.timeouts, ocr.stderr.String())
		if ocr.timeouts >= 3 {
			ocrGiveUp("系统文字识别一直启动不了(可能被安全软件拦截了 PowerShell), 三选一改用图标识别", "连续超时")
		}
		return fmt.Errorf("%s", ocr.note)
	}
}

func ocrKill() {
	if ocr.cmd != nil && ocr.cmd.Process != nil {
		ocr.cmd.Process.Kill()
		go ocr.cmd.Wait()
	}
	ocr.cmd, ocr.in, ocr.out = nil, nil, nil
}

// ocrImage 识别一张图, 返回逐词结果(坐标为该图像素)
// ocrCalls OCR 调用次数(测速/诊断)
var ocrCalls atomic.Int64

func ocrImage(img image.Image) ([]ocrLine, error) {
	ocrCalls.Add(1)
	ocr.Lock()
	defer ocr.Unlock()
	if err := ocrStart(); err != nil {
		return nil, err
	}
	// 每次换文件名: WinRT 解码后文件映射不一定马上释放, 覆盖同名文件会失败
	ocr.seq++
	p := filepath.Join(dataDir(), fmt.Sprintf("ocr_tmp%d.png", ocr.seq%8))
	if ocr.prev != "" {
		os.Remove(ocr.prev)
	}
	ocr.prev = p
	os.Remove(p)
	f, err := os.Create(p)
	if err != nil {
		return nil, err
	}
	err = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(f, img)
	f.Close()
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(ocr.in, p+"\n"); err != nil {
		ocrKill()
		return nil, err
	}
	select {
	case s, ok := <-ocr.lines:
		if !ok {
			ocrKill()
			return nil, fmt.Errorf("OCR 进程退出")
		}
		var r struct {
			OK    bool      `json:"ok"`
			Err   string    `json:"err"`
			Lines []ocrLine `json:"lines"`
		}
		if json.Unmarshal([]byte(s), &r) != nil {
			return nil, fmt.Errorf("OCR 输出异常")
		}
		if !r.OK {
			return nil, fmt.Errorf("OCR: %s", r.Err)
		}
		return r.Lines, nil
	case <-time.After(8 * time.Second):
		ocrKill()
		return nil, fmt.Errorf("OCR 超时")
	}
}

func ocrStatus() string {
	ocr.Lock()
	defer ocr.Unlock()
	if ocr.note == "" {
		return "未启动(首次识别时自动启动)"
	}
	return ocr.note
}

// ---------- 名字匹配 ----------

// normName 去空格/标点, OCR 常在汉字间插空格
func normName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) {
			continue
		}
		b.WriteRune(unicode.ToLower(r))
	}
	return b.String()
}

// nameSim 编辑距离相似度 0..1
func nameSim(a, b string) float64 {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 || len(rb) == 0 {
		return 0
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			c := 1
			if ra[i-1] == rb[j-1] {
				c = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+c)
		}
		prev, cur = cur, prev
	}
	d := prev[len(rb)]
	return 1 - float64(d)/float64(max(len(ra), len(rb)))
}

// matchAugName 文字行 → 最像的强化 id。iconHint 是图标匹配前几名对应的强化, 命中加 0.15 分
// (OCR 偶尔把一个字拆成偏旁, 如 法→氵去, 两路信号互相印证)
func matchAugName(text string, iconHint map[string]bool) (string, float64) {
	db := curDB() // 名字表属于这份库, 换库时一起换
	if db == nil {
		return "", 0
	}
	t := normName(text)
	if len([]rune(t)) < 2 {
		return "", 0
	}
	bestID, best := "", 0.0
	for _, n := range db.augNames {
		s := nameSim(t, n.norm)
		// 名字被多识别了一两个字: 名字越短允许多出的越少(「属性锻造器」不能当「属性！」, 4.0 选属性的卡下面就写着它)
		nl := len([]rune(n.norm))
		extra := 3
		switch {
		case nl <= 2:
			extra = 1
		case nl <= 4:
			extra = 2
		}
		if strings.Contains(t, n.norm) && nl >= 2 && len([]rune(t)) <= nl+extra {
			s = max(s, 0.9)
		}
		if iconHint[n.id] && s >= 0.4 {
			s += 0.15
		}
		if s > best {
			bestID, best = n.id, s
		}
	}
	if best < 0.72 {
		return "", best
	}
	return bestID, best
}
