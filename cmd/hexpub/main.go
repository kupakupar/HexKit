// hexpub — 推荐库集中生成与发布(跑在服务器上, systemd 定时器每几小时叫一次)
//
//	hexpub -genkey <私钥文件>        生成 Ed25519 签名私钥(已存在就拒绝), 打印公钥(写进客户端 dbremote.go)
//	hexpub -channel v6 -state /var/lib/hexkit -pub /var/lib/hexkit/pub \
//	       -key /etc/hexkit/aramgg_key.txt -sign /etc/hexkit/sign_ed25519.key
//
// 一次运行: 距上次成功不到 -min-age 就直接退出(省 aramgg 额度; 失败的话下次定时再试) →
// dbgen.Run 生成到 <state>/<channel>/out(缓存 <state>/<channel>/cache, 每个通道独立) →
// 发布: 库 gzip + 图标 zip 先写成内容寻址文件(写临时文件、刷盘、改名), 最后写签名 manifest.json →
// 清理 2 天前且不再被引用的旧文件。-publish-only 只把现有 out 重新发布(发布失败重试时不再抓取)。
// aramgg Key 只从文件读, 不进日志。
package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hexkit/internal/atomicfile"
	"hexkit/internal/dbgen"
	"hexkit/internal/dbpub"
)

type status struct {
	LastOK    time.Time `json:"lastOK"`
	LastTry   time.Time `json:"lastTry"`
	LastErr   string    `json:"lastErr"`
	Generated string    `json:"generated"`
	Patch     string    `json:"patch"`
	Fails     int       `json:"fails"`
}

func main() {
	genkey := flag.String("genkey", "", "生成签名私钥到这个文件并打印公钥")
	channel := flag.String("channel", "", "发布通道, 必须是 v<GenVersion>")
	state := flag.String("state", "/var/lib/hexkit", "工作目录(生成输出、缓存、状态)")
	pub := flag.String("pub", "/var/lib/hexkit/pub", "发布输出目录")
	keyFile := flag.String("key", "", "aramgg 官方 API Key 文件(可选)")
	signFile := flag.String("sign", "", "签名私钥文件")
	minAge := flag.Duration("min-age", 20*time.Hour, "距上次成功发布不到这么久就跳过")
	force := flag.Bool("force", false, "忽略 -min-age")
	refresh := flag.Bool("refresh", false, "忽略 HTTP 缓存强制重拉上游数据")
	publishOnly := flag.Bool("publish-only", false, "不抓取, 只把现有生成结果重新发布")
	appLatest := flag.String("app-latest", "", "最新的 HexKit 版本号(客户端托盘提示); 空 = 读 <state>/app_latest.txt")
	publishApp := flag.String("publish-app", "", "(作者本机) 把这个 HexKit.exe 签名成程序更新, 输出到 -out")
	appVer := flag.String("version", "", "与 -publish-app 一起: 版本号, 必须和 exe 里的 appVersion 一致")
	appKey := flag.String("app-key", "", "与 -publish-app 一起: 程序更新专用私钥(只在作者本机)")
	outDir := flag.String("out", "", "与 -publish-app 一起: 输出目录")
	notes := flag.String("notes", "", "与 -publish-app 一起: 更新说明(托盘提示)")
	verifyDB := flag.String("verify-db", "", "校验发布目录(manifest Ed25519 签名 + DB 与图标哈希), 输出 verified JSON")
	verifyApp := flag.String("verify-app", "", "校验程序更新 manifest.json, 输出版本号")
	pubKeys := flag.String("pubkeys", "", "与 -verify-db/-verify-app 一起: 逗号分隔 base64 公钥")
	flag.Parse()
	log.SetFlags(0) // systemd 日志自带时间

	if *verifyDB != "" {
		if err := verifyDBDir(*verifyDB, *pubKeys); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *verifyApp != "" {
		if err := verifyAppManifest(*verifyApp, *pubKeys); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *publishApp != "" {
		if err := signApp(*publishApp, *appVer, *appKey, *outDir, *notes); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *genkey != "" {
		if err := genKey(*genkey); err != nil {
			log.Fatal(err)
		}
		return
	}
	want := fmt.Sprintf("v%d", dbgen.GenVersion)
	if *channel != want {
		log.Fatalf("通道 %q 和本程序的生成规则版本不符(应为 %s)", *channel, want)
	}
	priv, err := loadPriv(*signFile)
	if err != nil {
		log.Fatal(err)
	}
	work := filepath.Join(*state, *channel)
	out, pubDir := filepath.Join(work, "out"), filepath.Join(*pub, *channel)
	for _, d := range []string{out, filepath.Join(work, "cache"), pubDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			log.Fatal(err)
		}
	}
	stPath := filepath.Join(work, "status.json")
	var st status
	if b, err := os.ReadFile(stPath); err == nil {
		_ = json.Unmarshal(b, &st)
	}
	if !*force && !*publishOnly && time.Since(st.LastOK) < *minAge && time.Since(st.LastOK) >= 0 {
		log.Printf("上次成功 %s(%s 前), 跳过", st.LastOK.Format(time.RFC3339), time.Since(st.LastOK).Round(time.Minute))
		return
	}
	st.LastTry = time.Now()
	err = run(*publishOnly, *refresh, out, filepath.Join(work, "cache"), pubDir, *keyFile, priv, appVersion(*appLatest, *state), &st)
	if err != nil {
		st.Fails++
		st.LastErr = err.Error()
	} else {
		st.LastOK, st.Fails, st.LastErr = time.Now(), 0, ""
	}
	b, _ := json.MarshalIndent(st, "", " ")
	_ = atomicfile.Write(stPath, b)
	if err != nil {
		log.Fatalf("失败: %v", err)
	}
}

func run(publishOnly, refresh bool, out, cache, pubDir, keyFile string, priv ed25519.PrivateKey, app string, st *status) error {
	if !publishOnly {
		key := ""
		if keyFile != "" {
			b, err := os.ReadFile(keyFile)
			if err != nil {
				return fmt.Errorf("读 aramgg Key 文件失败: %v", err)
			}
			key = strings.TrimSpace(string(b))
		}
		log.Printf("开始生成(规则版本 %d, aramgg 官方接口: %v, 强刷缓存: %v)", dbgen.GenVersion, key != "", refresh)
		if err := dbgen.Run(dbgen.Options{Out: out, Cache: cache, Refresh: refresh, Guard: true, AramggKey: key}); err != nil {
			return err
		}
	}
	p, err := dbpub.Publish(out, pubDir, priv, app)
	if err != nil {
		return fmt.Errorf("发布: %v", err)
	}
	st.Generated, st.Patch = p.Generated, p.Patch
	log.Printf("已发布 %s: 库 %s(%d KB), 图标 %d 张, 统计 %s, 海克斯胜率 %s",
		p.Generated, p.DB.Name, p.DB.Size/1024, len(p.IconSums), p.Patch, p.AugWRPatch)
	return nil
}

func appVersion(flagV, state string) string {
	if flagV != "" {
		return flagV
	}
	b, _ := os.ReadFile(filepath.Join(state, "app_latest.txt"))
	return strings.TrimSpace(string(b))
}

// signApp 作者本机: exe 里必须有这个版本号(防止 manifest 写 v5、exe 实际还是 v4 导致反复更新),
// 输出 HexKit-<版本>.exe + manifest.json(程序更新专用钥匙签名), 再由作者上传到服务器 app/ 目录
func signApp(exe, ver, keyFile, out, notes string) error {
	if ver == "" || keyFile == "" || out == "" {
		return fmt.Errorf("需要 -version -app-key -out")
	}
	b, err := os.ReadFile(exe)
	if err != nil {
		return err
	}
	if !hasExactVersion(b, ver) {
		return fmt.Errorf("%s 里找不到版本号 %s(是不是没重新编译?)", exe, ver)
	}
	if len(b) < 2 || b[0] != 'M' || b[1] != 'Z' {
		return fmt.Errorf("%s 不是 Windows 程序", exe)
	}
	priv, err := loadPriv(keyFile)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	name := "HexKit-" + ver + ".exe"
	if err := atomicfile.Write(filepath.Join(out, name), b); err != nil {
		return err
	}
	p := &dbpub.AppPayload{Version: ver, File: name, Size: int64(len(b)), SHA256: dbpub.SumHex(b),
		Published: time.Now().Format(time.RFC3339), Notes: notes}
	man, err := dbpub.SignApp(priv, p)
	if err != nil {
		return err
	}
	if _, err := dbpub.VerifyApp(man, []ed25519.PublicKey{priv.Public().(ed25519.PublicKey)}); err != nil {
		return fmt.Errorf("自检验签失败: %v", err)
	}
	if err := atomicfile.Write(filepath.Join(out, "manifest.json"), man); err != nil {
		return err
	}
	fmt.Printf("已签名 %s(%d 字节, sha256 %s…), 输出到 %s\n", name, len(b), p.SHA256[:16], out)
	return nil
}

// hasExactVersion exe 里有完整的版本号(前后不是数字或点: 2026.10.16 不能匹配到 2026.10.16.5 里)
func hasExactVersion(b []byte, ver string) bool {
	s := string(b)
	isVer := func(c byte) bool { return c == '.' || c >= '0' && c <= '9' }
	for i := 0; ; {
		j := strings.Index(s[i:], ver)
		if j < 0 {
			return false
		}
		k := i + j
		if (k == 0 || !isVer(s[k-1])) && (k+len(ver) >= len(s) || !isVer(s[k+len(ver)])) {
			return true
		}
		i = k + 1
	}
}

func loadPriv(path string) (ed25519.PrivateKey, error) {
	if path == "" {
		return nil, fmt.Errorf("需要 -sign 签名私钥文件")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("读签名私钥失败: %v", err)
	}
	return dbpub.ParsePrivate(string(b))
}

func genKey(path string) error {
	if _, err := os.Stat(path); err == nil {
		return fmt.Errorf("%s 已存在, 不覆盖", path)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(base64.StdEncoding.EncodeToString(priv.Seed()) + "\n"); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Printf("公钥 %s (kid %s)\n", base64.StdEncoding.EncodeToString(pub), dbpub.KeyID(pub))
	return nil
}

func parsePublicKeys(csv string) ([]ed25519.PublicKey, error) {
	pubs, err := dbpub.ParsePublicKeys(strings.Split(csv, ","))
	if err != nil {
		return nil, err
	}
	if len(pubs) == 0 {
		return nil, fmt.Errorf("需要 -pubkeys")
	}
	return pubs, nil
}

func verifyAppManifest(path, pubKeys string) error {
	pubs, err := parsePublicKeys(pubKeys)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	p, err := dbpub.VerifyApp(b, pubs)
	if err != nil {
		return err
	}
	fmt.Println(p.Version)
	return nil
}

func verifyDBDir(dir, pubKeys string) error {
	pubs, err := parsePublicKeys(pubKeys)
	if err != nil {
		return err
	}
	man, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return err
	}
	p, err := dbpub.Verify(man, pubs)
	if err != nil {
		return err
	}
	if p.GenVer != dbgen.GenVersion {
		return fmt.Errorf("genVer %d != %d", p.GenVer, dbgen.GenVersion)
	}
	gz, err := os.ReadFile(filepath.Join(dir, p.DB.Name))
	if err != nil {
		return err
	}
	if int64(len(gz)) != p.DB.Size {
		return fmt.Errorf("DB size mismatch %d != %d", len(gz), p.DB.Size)
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(zr, dbpub.MaxDBRaw+1))
	zr.Close()
	if err != nil || int64(len(raw)) > dbpub.MaxDBRaw {
		return fmt.Errorf("DB decompress failed or too large: %v", err)
	}
	if p.DB.Raw > 0 && int64(len(raw)) != p.DB.Raw {
		return fmt.Errorf("DB raw size mismatch %d != %d", len(raw), p.DB.Raw)
	}
	if dbpub.SumHex(raw) != p.DB.SHA256 {
		return fmt.Errorf("DB sha256 mismatch")
	}

	zb, err := os.ReadFile(filepath.Join(dir, p.Icons.Name))
	if err != nil {
		return err
	}
	if int64(len(zb)) != p.Icons.Size || dbpub.SumHex(zb) != p.Icons.SHA256 {
		return fmt.Errorf("icons zip size/sha256 mismatch")
	}
	zipR, err := zip.NewReader(bytes.NewReader(zb), int64(len(zb)))
	if err != nil {
		return err
	}
	if len(zipR.File) > dbpub.MaxIcons {
		return fmt.Errorf("too many icons %d", len(zipR.File))
	}
	seen := map[string]bool{}
	for _, f := range zipR.File {
		id := strings.TrimSuffix(f.Name, ".png")
		fn, ok := dbpub.IconName(id)
		if !ok || f.Name != fn || seen[id] || f.UncompressedSize64 > dbpub.MaxIconFile {
			return fmt.Errorf("invalid icon entry %q", f.Name)
		}
		seen[id] = true
		rc, err := f.Open()
		if err != nil {
			return err
		}
		ib, rerr := io.ReadAll(io.LimitReader(rc, dbpub.MaxIconFile+1))
		rc.Close()
		if rerr != nil || len(ib) > dbpub.MaxIconFile || p.IconSums[id] == "" || dbpub.SumHex(ib) != p.IconSums[id] {
			return fmt.Errorf("icon %s sha256 mismatch", id)
		}
	}
	if len(seen) != len(p.IconSums) {
		return fmt.Errorf("icon count mismatch %d != %d", len(seen), len(p.IconSums))
	}
	out, _ := json.Marshal(p)
	fmt.Println(string(out))
	return nil
}
