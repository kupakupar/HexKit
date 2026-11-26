// dbremote.go — 推荐库从 GitHub Releases / jsDelivr 下载(GitHub Actions 每天集中生成并签名, 见 cmd/hexpub、internal/dbpub)
//
// 为什么不在每个人电脑上生成: 完整抓取耗时 10~20 分钟, 部分统计源对国内网络不稳定,
// 且 aramgg 官方接口有每日额度限制。
// 子进程(-gen-db)里跑: 下载 manifest → 内置公钥验签 → 比本机库新才下载 → 校验哈希/大小/结构 →
// 先补图标(缺的或内容不对的) → 最后替换 reco_db.json。验签/哈希不对就保留现有数据, 绝不退回未签名的来源。
package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hexkit/internal/dbgen"
	"hexkit/internal/dbpub"
)

// dbRemoteRepo 推荐库发布的 GitHub 仓库(编译期可用 -ldflags "-X main.dbRemoteRepo=owner/repo" 替换)
var dbRemoteRepo = "kupakupar/HexKit"

// dbPubKeys 发布签名公钥(私钥仅在发布流水线和离线备份)。换钥匙时新旧一起放, 等老版本 exe 都升级了再删旧的
var dbPubKeys = []string{
	"pxJw6oiT3x0nyhlqTMVAf3Z5egfR4UEYvvYT1Jb7VrY=", // kid 8f7d5b3b, 2026-10-15
}

// dbRemoteURLs 推荐库发布通道地址列表(先 GitHub Releases, 失败再走 jsDelivr 缓存分支;
// 测试或自定义源可用环境变量 HEXKIT_DB_URL 指定多个逗号分隔地址, 仍然必须通过 Ed25519 验签)
func dbRemoteURLs() []string {
	if u := os.Getenv("HEXKIT_DB_URL"); u != "" {
		var out []string
		for _, p := range strings.Split(u, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, strings.TrimRight(p, "/")+"/")
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	tag := fmt.Sprintf("db-v%d", dbgen.GenVersion)
	branch := tag + "-cdn"
	return []string{
		fmt.Sprintf("https://github.com/%s/releases/download/%s/", dbRemoteRepo, tag),
		fmt.Sprintf("https://cdn.jsdelivr.net/gh/%s@%s/", dbRemoteRepo, branch),
		fmt.Sprintf("https://fastly.jsdelivr.net/gh/%s@%s/", dbRemoteRepo, branch),
	}
}

// dbRemoteURL 返回首选推荐库通道地址
func dbRemoteURL() string {
	urls := dbRemoteURLs()
	if len(urls) == 0 {
		return ""
	}
	return urls[0]
}

func dbTrustedKeys() []ed25519.PublicKey {
	var ks []ed25519.PublicKey
	for _, s := range dbPubKeys {
		if k, err := dbpub.ParsePublic(s); err == nil {
			ks = append(ks, k)
		}
	}
	return ks
}

var (
	manifestHTTP = &http.Client{Timeout: 15 * time.Second} // manifest ~20 KB: 15 秒连不上及时切备用源
	remoteHTTP   = &http.Client{Timeout: 60 * time.Second}
)

func remoteGet(url string, max int64) ([]byte, error) { return remoteGetWith(remoteHTTP, url, max) }

func remoteGetWith(cli *http.Client, url string, max int64) ([]byte, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "HexKit/"+appVersion)
	req.Header.Set("Accept-Encoding", "identity") // .gz 是文件本身, 不要传输层再解一次
	resp, err := cli.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d %s", resp.StatusCode, url)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, fmt.Errorf("下载 %s: %v", url, err)
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%s 超过大小上限", url)
	}
	return b, nil
}

// remoteInfo 子进程留给主进程的发布信息(托盘显示有没有新版本)
type remoteInfo struct {
	Checked   time.Time `json:"checked"`
	Generated string    `json:"generated"`
	Published string    `json:"published"`
	AppLatest string    `json:"appLatest"`
}

func remoteInfoFile(dir string) string { return filepath.Join(dir, "remote.json") }

// dbGeneratedOf 一份库的生成时间(只认同一生成规则版本、结构完整的)
func dbGeneratedOf(b []byte) string {
	var h struct {
		Version   int    `json:"version"`
		GenVer    int    `json:"genVer"`
		Generated string `json:"generated_at"`
	}
	if json.Unmarshal(b, &h) != nil || h.Version != 2 || h.GenVer != dbgen.GenVersion {
		return ""
	}
	return h.Generated
}

// remoteUpdateAny 按顺序尝试多个已签名更新源; 任一源成功即返回, 全部失败返回汇总错误
func remoteUpdateAny(bases []string, dir string, keys []ed25519.PublicKey, logf func(string, ...any)) (int, error) {
	if len(bases) == 0 {
		return genFail, fmt.Errorf("未配置推荐库更新源")
	}
	if len(keys) == 0 {
		return genFail, fmt.Errorf("程序里没有发布公钥")
	}
	var errs []string
	for i, base := range bases {
		code, err := remoteUpdate(base, dir, keys, logf)
		if err == nil {
			return code, nil
		}
		errs = append(errs, fmt.Sprintf("%s: %v", base, err))
		if i+1 < len(bases) && logf != nil {
			logf("更新源 %s 不可用(%v), 尝试下一个", base, err)
		}
	}
	return genFail, fmt.Errorf("全部更新源均失败(%s)", strings.Join(errs, "; "))
}

// remoteUpdate 从 base 下载服务器发布的推荐库装到 dir。返回 0 = 写了新库, 4 = 本机已是最新
func remoteUpdate(base, dir string, keys []ed25519.PublicKey, logf func(string, ...any)) (int, error) {
	if len(keys) == 0 {
		return 1, fmt.Errorf("程序里没有发布公钥")
	}
	man, err := remoteGetWith(manifestHTTP, base+"manifest.json", dbpub.MaxManifest)
	if err != nil {
		return 1, err
	}
	p, err := dbpub.Verify(man, keys)
	if err != nil {
		return 1, err
	}
	if p.GenVer != dbgen.GenVersion {
		return 1, fmt.Errorf("服务器数据的规则版本 %d 和本程序 %d 不符", p.GenVer, dbgen.GenVersion)
	}
	info, _ := json.Marshal(remoteInfo{Checked: time.Now(), Generated: p.Generated, Published: p.Published, AppLatest: p.AppLatest})
	_ = dbgen.WriteFileAtomic(remoteInfoFile(dir), info)

	// 只要比本机已有的(程序内置的、数据目录里正式库和 .prev 中能用的)都新; 一样新或更旧都不换库(防止被旧的发布回滚)。
	// 数据目录里的库要过和运行时一样的结构检查才算数: 坏库的时间戳不能把更新挡住
	have := ""
	if raw, err := recoAssets.ReadFile("reco_db.json"); err == nil {
		have = dbGeneratedOf(raw)
	}
	cur := validDBFile(filepath.Join(dir, "reco_db.json"))
	for _, x := range []*recoDB{cur, validDBFile(filepath.Join(dir, "reco_db.json.prev"))} {
		if x != nil && x.Generated > have {
			have = x.Generated
		}
	}
	if p.Generated <= have {
		logf("服务器 %s, 本机 %s, 已是最新", p.Generated, have)
		if cur != nil && cur.Generated == p.Generated { // 库是同一份: 顺便查图标有没有缺/坏
			if err := remoteFixIcons(base, dir, p, cur.Augments, logf); err != nil {
				return 1, err
			}
		}
		return 4, nil
	}

	gz, err := remoteGet(base+p.DB.Name, dbpub.MaxDBGz)
	if err != nil {
		return 1, err
	}
	if int64(len(gz)) != p.DB.Size {
		return 1, fmt.Errorf("推荐库大小不符(%d / %d)", len(gz), p.DB.Size)
	}
	zr, err := gzip.NewReader(bytes.NewReader(gz))
	if err != nil {
		return 1, fmt.Errorf("推荐库解压失败: %v", err)
	}
	raw, err := io.ReadAll(io.LimitReader(zr, dbpub.MaxDBRaw+1))
	if err != nil || int64(len(raw)) > dbpub.MaxDBRaw {
		return 1, fmt.Errorf("推荐库解压失败或过大: %v", err)
	}
	if dbpub.SumHex(raw) != p.DB.SHA256 {
		return 1, fmt.Errorf("推荐库哈希不符")
	}
	var x recoDB
	if err := json.Unmarshal(raw, &x); err != nil {
		return 1, fmt.Errorf("推荐库解析失败: %v", err)
	}
	if x.Version != 2 || x.GenVer != dbgen.GenVersion || x.Generated != p.Generated {
		return 1, fmt.Errorf("推荐库版本信息和 manifest 不一致")
	}
	if n := sanitizeDB(&x); n < 100 || len(x.Champions) < 100 || len(x.Items) < 100 || len(x.Augments) < 100 {
		return 1, fmt.Errorf("推荐库内容不完整(英雄 %d 装备 %d 海克斯 %d)", len(x.Champions), len(x.Items), len(x.Augments))
	}

	// 图标先补齐再换库(换库后新海克斯立刻有图标可画)
	if err := remoteFixIcons(base, dir, p, x.Augments, logf); err != nil {
		return 1, err
	}
	if err := dbgen.CommitFile(filepath.Join(dir, "reco_db.json"), raw); err != nil {
		return 1, err
	}
	logf("推荐库已更新到 %s(统计 %s, 海克斯胜率 %s)", p.Generated, p.Patch, p.AugWRPatch)
	return 0, nil
}

// validDBFile 数据目录里一份能用的库(结构检查同运行时加载; 规则版本必须相同), 不能用返回 nil
func validDBFile(path string) *recoDB {
	if x := loadDBFile(path); x != nil && x.GenVer == dbgen.GenVersion {
		return x
	}
	return nil
}

// remoteFixIcons 这份库要用的图标里, 实际会读到的那张(数据目录优先、再内嵌)和发布的哈希不一致或缺失的, 从图标包补上
func remoteFixIcons(base, dir string, p *dbpub.Payload, augs map[string]*dbAug, logf func(string, ...any)) error {
	need := map[string]bool{}
	for id, a := range augs {
		want := p.IconSums[id]
		fn, ok := dbpub.IconName(id)
		if a == nil || want == "" || !ok || a.Icon != "augicons/"+fn {
			continue
		}
		if b, err := augAssetReadFrom(dir, "assets/augicons/"+fn); err != nil || dbpub.SumHex(b) != want {
			need[id] = true
		}
	}
	if len(need) == 0 {
		return nil
	}
	n, err := remoteIcons(base, dir, p, need)
	if err != nil {
		return err
	}
	logf("补了 %d 张海克斯图标", n)
	return nil
}

// remoteIcons 下载图标包, 只解出需要的(名字、大小、哈希、图片尺寸都要对)
func remoteIcons(base, dir string, p *dbpub.Payload, need map[string]bool) (int, error) {
	zb, err := remoteGet(base+p.Icons.Name, dbpub.MaxIconsZip)
	if err != nil {
		return 0, err
	}
	if int64(len(zb)) != p.Icons.Size || dbpub.SumHex(zb) != p.Icons.SHA256 {
		return 0, fmt.Errorf("图标包大小/哈希不符")
	}
	zr, err := zip.NewReader(bytes.NewReader(zb), int64(len(zb)))
	if err != nil {
		return 0, fmt.Errorf("图标包打不开: %v", err)
	}
	if len(zr.File) > dbpub.MaxIcons {
		return 0, fmt.Errorf("图标包条目过多")
	}
	iconDir := filepath.Join(dir, "assets", "augicons")
	if err := os.MkdirAll(iconDir, 0o755); err != nil {
		return 0, err
	}
	seen := map[string]bool{}
	n := 0
	for _, f := range zr.File {
		id := strings.TrimSuffix(f.Name, ".png")
		fn, ok := dbpub.IconName(id)
		if !ok || f.Name != fn || seen[id] || f.UncompressedSize64 > dbpub.MaxIconFile {
			return n, fmt.Errorf("图标包里有不合规的条目 %q", f.Name)
		}
		seen[id] = true
		if !need[id] {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return n, err
		}
		b, err := io.ReadAll(io.LimitReader(rc, dbpub.MaxIconFile+1))
		rc.Close()
		if err != nil || len(b) > dbpub.MaxIconFile || dbpub.SumHex(b) != p.IconSums[id] {
			return n, fmt.Errorf("图标 %s 内容不符", id)
		}
		if c, err := png.DecodeConfig(bytes.NewReader(b)); err != nil || c.Width > 512 || c.Height > 512 {
			return n, fmt.Errorf("图标 %s 不是有效的小图", id)
		}
		if err := dbgen.WriteFileAtomic(filepath.Join(iconDir, fn), b); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// newerApp 服务器说的最新版本号比本程序新时返回它(版本号是点分数字, 如 2026.10.15.2)
func newerApp(latest string) string {
	if latest != "" && verLess(appVersion, latest) {
		return latest
	}
	return ""
}

func verLess(a, b string) bool {
	pa, pb := strings.Split(a, "."), strings.Split(b, ".")
	for i := 0; i < max(len(pa), len(pb)); i++ {
		var x, y int
		if i < len(pa) {
			x, _ = strconv.Atoi(pa[i])
		}
		if i < len(pb) {
			y, _ = strconv.Atoi(pb[i])
		}
		if x != y {
			return x < y
		}
	}
	return false
}
