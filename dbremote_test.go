package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"hexkit/internal/dbpub"
)

// TestRemoteUpdate 发布端 → HTTP → 客户端 全流程: 错钥匙拒绝、正常更新、只补变了的图标、已是最新、篡改拒绝、发布不倒退
func TestRemoteUpdate(t *testing.T) {
	out, pubRoot, data := t.TempDir(), t.TempDir(), t.TempDir()
	raw, err := recoAssets.ReadFile("reco_db.json")
	if err != nil {
		t.Fatal(err)
	}
	old := dbGeneratedOf(raw)
	if old == "" {
		t.Fatal("内置库没有生成时间")
	}
	newGen := "2099-01-01T04:40:00"
	raw2 := bytes.Replace(raw, []byte(`"generated_at":"`+old+`"`), []byte(`"generated_at":"`+newGen+`"`), 1)
	if bytes.Equal(raw, raw2) {
		t.Fatal("没换掉生成时间")
	}
	if err := os.WriteFile(filepath.Join(out, "reco_db.json"), raw2, 0o644); err != nil {
		t.Fatal(err)
	}
	// 图标: 和内置一样, 只改一张(模拟服务器上图标更新了)
	iconDir := filepath.Join(out, "assets", "augicons")
	_ = os.MkdirAll(iconDir, 0o755)
	ents, _ := augAssets.ReadDir("assets/augicons")
	changed := ""
	for _, e := range ents {
		b, _ := augAssets.ReadFile("assets/augicons/" + e.Name())
		if changed == "" {
			img, err := png.Decode(bytes.NewReader(b))
			if err != nil {
				t.Fatal(err)
			}
			m := image.NewNRGBA(img.Bounds())
			for y := 0; y < m.Rect.Dy(); y++ {
				for x := 0; x < m.Rect.Dx(); x++ {
					r, g, bb, a := img.At(x, y).RGBA()
					m.Pix[m.PixOffset(x, y)+0] = uint8(255 - r>>8)
					m.Pix[m.PixOffset(x, y)+1] = uint8(g >> 8)
					m.Pix[m.PixOffset(x, y)+2] = uint8(bb >> 8)
					m.Pix[m.PixOffset(x, y)+3] = uint8(a >> 8)
				}
			}
			var buf bytes.Buffer
			_ = png.Encode(&buf, m)
			b = buf.Bytes()
			changed = e.Name()
		}
		_ = os.WriteFile(filepath.Join(iconDir, e.Name()), b, 0o644)
	}

	pub, priv, _ := ed25519.GenerateKey(nil)
	otherPub, _, _ := ed25519.GenerateKey(nil)
	ch := filepath.Join(pubRoot, "v5")
	p, err := dbpub.Publish(out, ch, priv, "2099.1.1")
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("发布 %s 库 %d KB 图标包 %d KB 图标 %d", p.Generated, p.DB.Size/1024, p.Icons.Size/1024, len(p.IconSums))
	srv := httptest.NewServer(http.FileServer(http.Dir(pubRoot)))
	defer srv.Close()
	base := srv.URL + "/v5/"

	if _, err := remoteUpdate(base, data, []ed25519.PublicKey{otherPub}, t.Logf); err == nil || !strings.Contains(err.Error(), "签名") {
		t.Fatalf("错钥匙应拒绝, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "reco_db.json")); err == nil {
		t.Fatal("验签失败却写了库")
	}

	code, err := remoteUpdate(base, data, []ed25519.PublicKey{pub}, t.Logf)
	if err != nil || code != genOK {
		t.Fatalf("更新失败 code=%d err=%v", code, err)
	}
	got, _ := os.ReadFile(filepath.Join(data, "reco_db.json"))
	if !bytes.Equal(got, raw2) {
		t.Fatal("写入的库和发布的不一致")
	}
	icons, _ := os.ReadDir(filepath.Join(data, "assets", "augicons"))
	if len(icons) != 1 || icons[0].Name() != changed {
		t.Fatalf("应只补改过的那张图标 %s, 实际 %v", changed, icons)
	}
	if b, _ := augAssetReadFrom(data, "assets/augicons/"+changed); dbpub.SumHex(b) != p.IconSums[strings.TrimSuffix(changed, ".png")] {
		t.Fatal("读到的图标不是新版")
	}
	var ri remoteInfo
	b, _ := os.ReadFile(remoteInfoFile(data))
	if json.Unmarshal(b, &ri) != nil || ri.AppLatest != "2099.1.1" || newerApp(ri.AppLatest) == "" {
		t.Fatalf("remote.json 不对: %s", b)
	}

	if code, err := remoteUpdate(base, data, []ed25519.PublicKey{pub}, t.Logf); err != nil || code != genLatest {
		t.Fatalf("第二次应已是最新 code=%d err=%v", code, err)
	}
	// 库已是最新但图标坏了: 也要补回来
	ip := filepath.Join(data, "assets", "augicons", changed)
	_ = os.WriteFile(ip, []byte("not a png"), 0o644)
	if code, err := remoteUpdate(base, data, []ed25519.PublicKey{pub}, t.Logf); err != nil || code != genLatest {
		t.Fatalf("修图标时 code=%d err=%v", code, err)
	}
	if b, _ := os.ReadFile(ip); dbpub.SumHex(b) != p.IconSums[strings.TrimSuffix(changed, ".png")] {
		t.Fatal("坏图标没有补回")
	}
	// 数据目录里有个结构不完整、时间戳很靠后的库: 不能把更新挡住
	data3 := t.TempDir()
	_ = os.WriteFile(filepath.Join(data3, "reco_db.json"), []byte(`{"version":2,"genVer":5,"generated_at":"2100-01-01T00:00:00","champions":{}}`), 0o644)
	if code, err := remoteUpdate(base, data3, []ed25519.PublicKey{pub}, t.Logf); err != nil || code != genOK {
		t.Fatalf("坏库挡住了更新 code=%d err=%v", code, err)
	}
	if b, _ := os.ReadFile(filepath.Join(data3, "reco_db.json.prev")); len(b) > 0 {
		t.Fatal("不完整的库不该被留成备份")
	}

	// 篡改库文件(大小不变): 新数据目录下载时应拒绝, 不写库
	dbp := filepath.Join(ch, p.DB.Name)
	gz, _ := os.ReadFile(dbp)
	bad := append([]byte{}, gz...)
	bad[len(bad)/2] ^= 0xFF
	_ = os.WriteFile(dbp, bad, 0o644)
	data2 := t.TempDir()
	if _, err := remoteUpdate(base, data2, []ed25519.PublicKey{pub}, t.Logf); err == nil {
		t.Fatal("篡改的库应拒绝")
	}
	if _, err := os.Stat(filepath.Join(data2, "reco_db.json")); err == nil {
		t.Fatal("篡改的库被写入了")
	}
	_ = os.WriteFile(dbp, gz, 0o644)

	// 篡改 manifest 内容(签名不变)
	mp := filepath.Join(ch, "manifest.json")
	man, _ := os.ReadFile(mp)
	_ = os.WriteFile(mp, bytes.Replace(man, []byte(`2099.1.1`), []byte(`2099.1.2`), 1), 0o644)
	if _, err := remoteUpdate(base, t.TempDir(), []ed25519.PublicKey{pub}, t.Logf); err == nil {
		t.Fatal("改过的 manifest 应拒绝")
	}
	_ = os.WriteFile(mp, man, 0o644)

	// 同一份再发布: 生成时间不晚于已发布的, 拒绝
	if _, err := dbpub.Publish(out, ch, priv, ""); err == nil {
		t.Fatal("重复发布同一生成时间应拒绝")
	}
}

func TestVerLess(t *testing.T) {
	for _, c := range []struct {
		a, b string
		less bool
	}{{"2026.10.15", "2026.10.15.2", true}, {"2026.10.9", "2026.10.15", true}, {"2026.10.15", "2026.10.15", false}, {"2026.11.1", "2026.10.30", false}} {
		if verLess(c.a, c.b) != c.less {
			t.Errorf("verLess(%s,%s) 应为 %v", c.a, c.b, c.less)
		}
	}
}

// TestRemoteUpdateFallback 多源回退: 主源 HTTP 500 或篡改签名, 应安全跳过并从备用源成功更新; 全部失败不落盘
func TestRemoteUpdateFallback(t *testing.T) {
	out, pubRoot := t.TempDir(), t.TempDir()
	raw, err := recoAssets.ReadFile("reco_db.json")
	if err != nil {
		t.Fatal(err)
	}
	old := dbGeneratedOf(raw)
	if old == "" {
		t.Fatal("内置库没有生成时间")
	}
	raw2 := bytes.Replace(raw, []byte(`"generated_at":"`+old+`"`), []byte(`"generated_at":"2099-01-02T04:40:00"`), 1)
	if err := os.WriteFile(filepath.Join(out, "reco_db.json"), raw2, 0o644); err != nil {
		t.Fatal(err)
	}
	iconDir := filepath.Join(out, "assets", "augicons")
	_ = os.MkdirAll(iconDir, 0o755)
	ents, _ := augAssets.ReadDir("assets/augicons")
	for _, e := range ents {
		b, _ := augAssets.ReadFile("assets/augicons/" + e.Name())
		_ = os.WriteFile(filepath.Join(iconDir, e.Name()), b, 0o644)
	}

	pub, priv, _ := ed25519.GenerateKey(nil)
	ch := filepath.Join(pubRoot, "db-v6")
	p, err := dbpub.Publish(out, ch, priv, "2099.1.2")
	if err != nil {
		t.Fatal(err)
	}

	// 1. 先构造仅图标变化的新发布, 并验证“主源 manifest 正常但文件下载 404/图标包缺失”的半途失败能回退到好源
	srvErr := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream down", http.StatusInternalServerError)
	}))
	defer srvErr.Close()

	manBytes, _ := os.ReadFile(filepath.Join(ch, "manifest.json"))
	tampered := bytes.Replace(manBytes, []byte("2099.1.2"), []byte("2099.1.3"), 1)
	srvTamper := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(tampered)
	}))
	defer srvTamper.Close()

	// 主源能下到合法签名 manifest, 但具体文件 404 (模拟下载半途失败/文件还没到位)
	srvPartial := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "manifest.json") {
			w.Write(manBytes)
			return
		}
		http.NotFound(w, r)
	}))
	defer srvPartial.Close()

	srvGood := httptest.NewServer(http.FileServer(http.Dir(pubRoot)))
	defer srvGood.Close()

	// 改掉一张内嵌图标再发布到 ch2, 验证回退后既写入 reco_db.json 也补全变化图标
	changed := ""
	for _, e := range ents {
		if changed == "" {
			b, _ := augAssets.ReadFile("assets/augicons/" + e.Name())
			img, _ := png.Decode(bytes.NewReader(b))
			m := image.NewNRGBA(img.Bounds())
			for y := 0; y < m.Rect.Dy(); y++ {
				for x := 0; x < m.Rect.Dx(); x++ {
					r, g, bb, a := img.At(x, y).RGBA()
					m.Pix[m.PixOffset(x, y)+0] = uint8(255 - r>>8)
					m.Pix[m.PixOffset(x, y)+1] = uint8(g >> 8)
					m.Pix[m.PixOffset(x, y)+2] = uint8(bb >> 8)
					m.Pix[m.PixOffset(x, y)+3] = uint8(a >> 8)
				}
			}
			var buf bytes.Buffer
			_ = png.Encode(&buf, m)
			_ = os.WriteFile(filepath.Join(iconDir, e.Name()), buf.Bytes(), 0o644)
			changed = e.Name()
			break
		}
	}
	raw3 := bytes.Replace(raw, []byte(`"generated_at":"`+old+`"`), []byte(`"generated_at":"2099-01-03T04:40:00"`), 1)
	_ = os.WriteFile(filepath.Join(out, "reco_db.json"), raw3, 0o644)
	p2, err := dbpub.Publish(out, ch, priv, "2099.1.4")
	if err != nil {
		t.Fatal(err)
	}
	man2Bytes, _ := os.ReadFile(filepath.Join(ch, "manifest.json"))
	srvPartialIcon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, p2.Icons.Name) {
			http.Error(w, "icons zip missing", http.StatusNotFound)
			return
		}
		if strings.HasSuffix(r.URL.Path, "manifest.json") {
			w.Write(man2Bytes)
			return
		}
		http.FileServer(http.Dir(pubRoot)).ServeHTTP(w, r)
	}))
	defer srvPartialIcon.Close()

	// 前三个源分别 HTTP500 / 篡改签名 / 仅返回新 manifest 缺图标包, 应安全回退到 srvGood 并写入库与新图标
	data := t.TempDir()
	bases := []string{srvErr.URL + "/db-v6/", srvTamper.URL + "/db-v6/", srvPartial.URL + "/db-v6/", srvPartialIcon.URL + "/db-v6/", srvGood.URL + "/db-v6/"}
	code, err := remoteUpdateAny(bases, data, []ed25519.PublicKey{pub}, t.Logf)
	if err != nil || code != genOK {
		t.Fatalf("多源回退更新失败 code=%d err=%v", code, err)
	}
	got, _ := os.ReadFile(filepath.Join(data, "reco_db.json"))
	if !bytes.Equal(got, raw3) {
		t.Fatal("回退下载写入的库和发布的不一致")
	}
	icons, _ := os.ReadDir(filepath.Join(data, "assets", "augicons"))
	if len(icons) != 1 || icons[0].Name() != changed {
		t.Fatalf("回退下载应补上变化的图标 %s, 实际 %v", changed, icons)
	}
	if b, _ := os.ReadFile(remoteInfoFile(data)); !strings.Contains(string(b), p2.Generated) {
		t.Fatalf("remote.json 应记录成功源的生成时间: %s", b)
	}

	// 2. 全部源失败(含图标包缺损)应返回错误且不写库
	dataBad := t.TempDir()
	if _, err := remoteUpdateAny([]string{srvErr.URL + "/db-v6/", srvTamper.URL + "/db-v6/", srvPartialIcon.URL + "/db-v6/"}, dataBad, []ed25519.PublicKey{pub}, t.Logf); err == nil {
		t.Fatal("全部源失败应报错")
	}
	if _, err := os.Stat(filepath.Join(dataBad, "reco_db.json")); err == nil {
		t.Fatal("全部源失败不应该写 reco_db.json")
	}

	// 3. HEXKIT_DB_URL 逗号分隔与默认源顺序(含 db-v6-cdn 避免 tag 同名冲突)检查
	t.Setenv("HEXKIT_DB_URL", "https://a.example/x, https://b.example/y/ ")
	gotURLs := dbRemoteURLs()
	if len(gotURLs) != 2 || gotURLs[0] != "https://a.example/x/" || gotURLs[1] != "https://b.example/y/" {
		t.Fatalf("HEXKIT_DB_URL 解析不对: %v", gotURLs)
	}
	t.Setenv("HEXKIT_DB_URL", "")
	defURLs := dbRemoteURLs()
	if len(defURLs) != 3 || !strings.Contains(defURLs[0], "/releases/download/db-v6/") || !strings.Contains(defURLs[1], "cdn.jsdelivr.net/") || !strings.Contains(defURLs[1], "@db-v6-cdn/") || !strings.Contains(defURLs[2], "fastly.jsdelivr.net/") {
		t.Fatalf("默认多源列表不对: %v", defURLs)
	}
	_ = p
}

// TestRemoteLive 连真实发布源(设 HEXKIT_LIVE=1 才跑): 测试多源自动回退并逐源核对 manifest 验签与库文件可达性
func TestRemoteLive(t *testing.T) {
	if os.Getenv("HEXKIT_LIVE") == "" {
		t.Skip("设 HEXKIT_LIVE=1 才连真实发布源")
	}
	dir := t.TempDir()
	urls := dbRemoteURLs()
	code, err := remoteUpdateAny(urls, dir, dbTrustedKeys(), t.Logf)
	if err != nil || (code != genOK && code != genLatest) {
		t.Fatalf("remoteUpdateAny code=%d err=%v", code, err)
	}
	raw, rerr := recoAssets.ReadFile("reco_db.json")
	if rerr != nil {
		t.Fatal(rerr)
	}
	embedGen := dbGeneratedOf(raw)
	for _, base := range urls {
		man, err := remoteGetWith(manifestHTTP, base+"manifest.json", dbpub.MaxManifest)
		if err != nil {
			t.Errorf("%s manifest 下载失败: %v", base, err)
			continue
		}
		p, err := dbpub.Verify(man, dbTrustedKeys())
		if err != nil {
			t.Errorf("%s manifest 验签失败: %v", base, err)
			continue
		}
		gz, err := remoteGet(base+p.DB.Name, dbpub.MaxDBGz)
		if err != nil {
			t.Errorf("%s 库文件 %s 下载失败: %v", base, p.DB.Name, err)
			continue
		}
		if int64(len(gz)) != p.DB.Size {
			t.Errorf("%s 线上库文件大小不符: got %d want %d", base, len(gz), p.DB.Size)
			continue
		}
		t.Logf("源 %s 核对通过: generated=%s patch=%s db=%s(%d KB) inlineSync=%v",
			base, p.Generated, p.Patch, p.DB.Name, p.DB.Size/1024, p.Generated == embedGen)
	}
	if code == genOK {
		x := validDBFile(filepath.Join(dir, "reco_db.json"))
		if x == nil {
			t.Fatal("下载的库不能用")
		}
		t.Logf("下载生成 %s 英雄 %d 装备 %d 海克斯 %d 统计 %s", x.Generated, len(x.Champions), len(x.Items), len(x.Augments), x.Patch)
		if code2, err := remoteUpdateAny(urls, dir, dbTrustedKeys(), t.Logf); err != nil || code2 != genLatest {
			t.Fatalf("第二次 code=%d err=%v", code2, err)
		}
	}
}
