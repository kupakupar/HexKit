// mkres — 生成 rsrc_windows_amd64.syso(程序图标 + 清单), go build 会自动链接进 exe
//
// 用法(项目根目录): go run ./cmd/mkres
// 零依赖: 图标用代码画(海克斯六边形 + 青色晶体), 手写 COFF .rsrc 节。
package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/color"
	"image/png"
	"log"
	"math"

	"hexkit/internal/atomicfile"
)

const manifest = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>
<assembly xmlns="urn:schemas-microsoft-com:asm.v1" manifestVersion="1.0" xmlns:asmv3="urn:schemas-microsoft-com:asm.v3">
  <assemblyIdentity type="win32" name="HexKit.HexAssistant" version="1.0.0.0" processorArchitecture="amd64"/>
  <description>HexKit 海克斯助手</description>
  <trustInfo xmlns="urn:schemas-microsoft-com:asm.v3">
    <security><requestedPrivileges><requestedExecutionLevel level="asInvoker" uiAccess="false"/></requestedPrivileges></security>
  </trustInfo>
  <compatibility xmlns="urn:schemas-microsoft-com:compatibility.v1">
    <application><supportedOS Id="{8e0f7a12-bfb3-4fe8-b9a5-48fd50a15a9a}"/></application>
  </compatibility>
  <asmv3:application>
    <asmv3:windowsSettings>
      <dpiAware xmlns="http://schemas.microsoft.com/SMI/2005/WindowsSettings">true/pm</dpiAware>
      <dpiAwareness xmlns="http://schemas.microsoft.com/SMI/2016/WindowsSettings">PerMonitorV2</dpiAwareness>
    </asmv3:windowsSettings>
  </asmv3:application>
</assembly>
`

// drawIcon 画 size×size 的图标(非预乘 RGBA)
func drawIcon(size int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	s := float64(size)
	cx, cy := s/2, s/2
	hexD := func(x, y, r float64) float64 { // 尖顶正六边形的有符号距离(近似)
		dx, dy := math.Abs(x-cx), math.Abs(y-cy)
		k := math.Sqrt(3) / 2
		return math.Max(dx*k+dy*0.5, dy) - r
	}
	diaD := func(x, y, r float64) float64 { return math.Abs(x-cx) + math.Abs(y-cy) - r }
	type layer struct {
		d   func(x, y float64) float64
		col [3]float64
	}
	gold := [3]float64{200, 170, 110}
	dark := [3]float64{1, 10, 19}
	teal := [3]float64{10, 200, 185}
	pale := [3]float64{205, 250, 250}
	layers := []layer{
		{func(x, y float64) float64 { return hexD(x, y, s*0.47) }, gold},
		{func(x, y float64) float64 { return hexD(x, y, s*0.39) }, dark},
		{func(x, y float64) float64 { return diaD(x, y, s*0.26) }, teal},
		{func(x, y float64) float64 { return diaD(x, y, s*0.11) }, pale},
	}
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			var r, g, b, a float64
			for _, l := range layers {
				// 4×4 超采样抗锯齿
				cov := 0.0
				for sy := 0; sy < 4; sy++ {
					for sx := 0; sx < 4; sx++ {
						if l.d(float64(x)+(float64(sx)+0.5)/4, float64(y)+(float64(sy)+0.5)/4) < 0 {
							cov++
						}
					}
				}
				cov /= 16
				if cov == 0 {
					continue
				}
				r = l.col[0]*cov + r*(1-cov)
				g = l.col[1]*cov + g*(1-cov)
				b = l.col[2]*cov + b*(1-cov)
				a = cov + a*(1-cov)
			}
			if a > 0 {
				img.SetNRGBA(x, y, color.NRGBA{uint8(r / a * a), uint8(g / a * a), uint8(b / a * a), uint8(a * 255)})
				// 上面 r/g/b 已是按覆盖率混合后的颜色(相当于预乘), 还原成非预乘
				img.SetNRGBA(x, y, color.NRGBA{uint8(math.Min(255, r/a)), uint8(math.Min(255, g/a)), uint8(math.Min(255, b/a)), uint8(a * 255)})
			}
		}
	}
	return img
}

// dibIcon 32 位 BMP 格式的图标图像(高度×2, 自下而上, 带 AND 掩码)
func dibIcon(img *image.NRGBA) []byte {
	n := img.Bounds().Dx()
	var buf bytes.Buffer
	hdr := struct {
		Size, Width, Height    int32
		Planes, BitCount       uint16
		Compression, SizeImage uint32
		XPels, YPels           int32
		ClrUsed, ClrImportant  uint32
	}{40, int32(n), int32(n * 2), 1, 32, 0, 0, 0, 0, 0, 0}
	binary.Write(&buf, binary.LittleEndian, hdr)
	for y := n - 1; y >= 0; y-- {
		for x := 0; x < n; x++ {
			c := img.NRGBAAt(x, y)
			buf.Write([]byte{c.B, c.G, c.R, c.A})
		}
	}
	rowMask := ((n + 31) / 32) * 4
	buf.Write(make([]byte, rowMask*n)) // AND 掩码全 0(用 alpha)
	return buf.Bytes()
}

type res struct {
	typ, id uint32
	data    []byte
}

func main() {
	sizes := []int{16, 24, 32, 48, 64, 256}
	var resources []res
	var group bytes.Buffer
	binary.Write(&group, binary.LittleEndian, []uint16{0, 1, uint16(len(sizes))})
	for i, sz := range sizes {
		img := drawIcon(sz)
		var data []byte
		if sz >= 256 {
			var b bytes.Buffer
			png.Encode(&b, img)
			data = b.Bytes()
		} else {
			data = dibIcon(img)
		}
		resources = append(resources, res{3 /*RT_ICON*/, uint32(i + 1), data})
		w := byte(sz)
		if sz >= 256 {
			w = 0
		}
		group.Write([]byte{w, w, 0, 0})
		binary.Write(&group, binary.LittleEndian, uint16(1))
		binary.Write(&group, binary.LittleEndian, uint16(32))
		binary.Write(&group, binary.LittleEndian, uint32(len(data)))
		binary.Write(&group, binary.LittleEndian, uint16(i+1))
	}
	resources = append(resources, res{14 /*RT_GROUP_ICON*/, 1, group.Bytes()})
	resources = append(resources, res{24 /*RT_MANIFEST*/, 1, []byte(manifest)})

	sec, relocs := buildRsrc(resources)
	out := buildCOFF(sec, relocs)
	if err := atomicfile.Write("rsrc_windows_amd64.syso", out); err != nil {
		log.Fatal(err)
	}
	log.Printf("OK rsrc_windows_amd64.syso %d 字节(%d 个资源)", len(out), len(resources))
}

// buildRsrc 资源目录树: 类型 → ID → 语言(0) → 数据项; 返回节内容与需要重定位的偏移(数据项里的 RVA)
func buildRsrc(rs []res) ([]byte, []uint32) {
	// 按类型分组(类型、ID 都已是升序)
	types := []uint32{}
	byType := map[uint32][]res{}
	for _, r := range rs {
		if _, ok := byType[r.typ]; !ok {
			types = append(types, r.typ)
		}
		byType[r.typ] = append(byType[r.typ], r)
	}
	dirSize := func(n int) int { return 16 + 8*n }
	// 布局: 根目录 | 各类型目录 | 各 ID 目录 | 数据项 | 数据
	off := dirSize(len(types))
	typeOff := map[uint32]int{}
	for _, t := range types {
		typeOff[t] = off
		off += dirSize(len(byType[t]))
	}
	idOff := map[[2]uint32]int{}
	for _, t := range types {
		for _, r := range byType[t] {
			idOff[[2]uint32{t, r.id}] = off
			off += dirSize(1)
		}
	}
	entryOff := map[[2]uint32]int{}
	for _, t := range types {
		for _, r := range byType[t] {
			entryOff[[2]uint32{t, r.id}] = off
			off += 16
		}
	}
	dataOff := map[[2]uint32]int{}
	for _, t := range types {
		for _, r := range byType[t] {
			off = (off + 7) &^ 7
			dataOff[[2]uint32{t, r.id}] = off
			off += len(r.data)
		}
	}
	buf := make([]byte, (off+7)&^7)
	le := binary.LittleEndian
	writeDir := func(at int, ids []uint32, targets []int, sub bool) {
		le.PutUint16(buf[at+14:], uint16(len(ids))) // NumberOfIdEntries
		for i, id := range ids {
			e := at + 16 + 8*i
			le.PutUint32(buf[e:], id)
			t := uint32(targets[i])
			if sub {
				t |= 0x80000000
			}
			le.PutUint32(buf[e+4:], t)
		}
	}
	var tgt []int
	for _, t := range types {
		tgt = append(tgt, typeOff[t])
	}
	writeDir(0, types, tgt, true)
	var relocs []uint32
	for _, t := range types {
		var ids []uint32
		var tg []int
		for _, r := range byType[t] {
			ids = append(ids, r.id)
			tg = append(tg, idOff[[2]uint32{t, r.id}])
		}
		writeDir(typeOff[t], ids, tg, true)
		for _, r := range byType[t] {
			k := [2]uint32{t, r.id}
			writeDir(idOff[k], []uint32{0}, []int{entryOff[k]}, false) // 语言 0(中性)
			e := entryOff[k]
			le.PutUint32(buf[e:], uint32(dataOff[k])) // RVA: 链接器按 .rsrc 节基址重定位
			le.PutUint32(buf[e+4:], uint32(len(r.data)))
			relocs = append(relocs, uint32(e))
			copy(buf[dataOff[k]:], r.data)
		}
	}
	return buf, relocs
}

// buildCOFF 包成只有一个 .rsrc 节的 COFF 目标文件(amd64)
func buildCOFF(sec []byte, relocs []uint32) []byte {
	le := binary.LittleEndian
	var b bytes.Buffer
	const fileHdr, secHdr = 20, 40
	secData := fileHdr + secHdr
	relocAt := secData + len(sec)
	symAt := relocAt + 10*len(relocs)
	// 文件头
	binary.Write(&b, le, uint16(0x8664)) // AMD64
	binary.Write(&b, le, uint16(1))      // 节数
	binary.Write(&b, le, uint32(0))      // 时间戳
	binary.Write(&b, le, uint32(symAt))  // 符号表位置
	binary.Write(&b, le, uint32(1))      // 符号数
	binary.Write(&b, le, uint16(0))      // 可选头大小
	binary.Write(&b, le, uint16(0x0004)) // LINE_NUMS_STRIPPED
	// 节头
	b.Write([]byte(".rsrc\x00\x00\x00"))
	binary.Write(&b, le, uint32(0)) // VirtualSize
	binary.Write(&b, le, uint32(0)) // VirtualAddress
	binary.Write(&b, le, uint32(len(sec)))
	binary.Write(&b, le, uint32(secData))
	binary.Write(&b, le, uint32(relocAt))
	binary.Write(&b, le, uint32(0)) // 行号
	binary.Write(&b, le, uint16(len(relocs)))
	binary.Write(&b, le, uint16(0))
	binary.Write(&b, le, uint32(0x40000040)) // INITIALIZED_DATA | MEM_READ
	b.Write(sec)
	for _, r := range relocs {
		binary.Write(&b, le, r)
		binary.Write(&b, le, uint32(0))      // 符号 0(.rsrc)
		binary.Write(&b, le, uint16(0x0003)) // IMAGE_REL_AMD64_ADDR32NB
	}
	// 符号表: .rsrc 节符号
	b.Write([]byte(".rsrc\x00\x00\x00"))
	binary.Write(&b, le, uint32(0)) // Value
	binary.Write(&b, le, int16(1))  // SectionNumber
	binary.Write(&b, le, uint16(0)) // Type
	b.WriteByte(3)                  // IMAGE_SYM_CLASS_STATIC
	b.WriteByte(0)                  // 辅助符号数
	binary.Write(&b, le, uint32(4)) // 字符串表(空)
	return b.Bytes()
}
