// publish.go — 发布端(服务器 cmd/hexpub 调用): 把生成结果写成内容寻址文件 + 签名 manifest
package dbpub

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"hexkit/internal/atomicfile"
	"hexkit/internal/dbgen"
)

// Publish 把 out 里的 reco_db.json + 图标发布到 dir, 最后写 manifest.json
func Publish(out, dir string, priv ed25519.PrivateKey, app string) (*Payload, error) {
	raw, err := os.ReadFile(filepath.Join(out, "reco_db.json"))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	var head struct {
		Version    int                        `json:"version"`
		GenVer     int                        `json:"genVer"`
		Generated  string                     `json:"generated_at"`
		Patch      string                     `json:"patch"`
		AugWRPatch string                     `json:"augWrPatch"`
		Champions  map[string]json.RawMessage `json:"champions"`
		Items      map[string]json.RawMessage `json:"items"`
		Augments   map[string]struct {
			Icon string `json:"icon"`
		} `json:"augments"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return nil, fmt.Errorf("reco_db.json 解析失败: %v", err)
	}
	if head.Version != 2 || head.GenVer != dbgen.GenVersion || head.Generated == "" {
		return nil, fmt.Errorf("reco_db.json 版本不对(version %d genVer %d)", head.Version, head.GenVer)
	}
	if len(head.Champions) < 100 || len(head.Items) < 100 || len(head.Augments) < 100 {
		return nil, fmt.Errorf("reco_db.json 内容太少(英雄 %d 装备 %d 海克斯 %d)", len(head.Champions), len(head.Items), len(head.Augments))
	}
	// 生成时间就是客户端判断新旧的依据: 必须比已发布的晚(时钟回拨/重复发布同一份都拒绝)
	prev := readPublished(dir, priv.Public().(ed25519.PublicKey))
	if prev != nil && head.Generated <= prev.Generated {
		return nil, fmt.Errorf("生成时间 %s 不晚于已发布的 %s", head.Generated, prev.Generated)
	}

	var gz bytes.Buffer
	zw, _ := gzip.NewWriterLevel(&gz, gzip.BestCompression)
	if _, err := zw.Write(raw); err != nil {
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	sum := SumHex(raw)
	dbName := "reco_db-" + sum[:12] + ".json.gz"
	if err := putFile(filepath.Join(dir, dbName), gz.Bytes()); err != nil {
		return nil, err
	}

	// 图标包: 库里每个有图标的海克斯; 条目按 id 排序、固定时间戳, 图标没变时包也逐字节相同(文件名不变)
	ids := make([]string, 0, len(head.Augments))
	for id, a := range head.Augments {
		if a.Icon != "" {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	sums := map[string]string{}
	var zb bytes.Buffer
	zwr := zip.NewWriter(&zb)
	for _, id := range ids {
		fn, ok := IconName(id)
		if !ok || head.Augments[id].Icon != "augicons/"+fn {
			log.Printf("  跳过图标路径不规范的海克斯 %s(%s)", id, head.Augments[id].Icon)
			continue
		}
		png, err := os.ReadFile(filepath.Join(out, "assets", "augicons", fn))
		if err != nil {
			log.Printf("  海克斯 %s 没有图标文件", id)
			continue
		}
		w, err := zwr.CreateHeader(&zip.FileHeader{Name: fn, Method: zip.Store, Modified: time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)})
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(png); err != nil {
			return nil, err
		}
		sums[id] = SumHex(png)
	}
	if err := zwr.Close(); err != nil {
		return nil, err
	}
	zsum := SumHex(zb.Bytes())
	zipName := "augicons-" + zsum[:12] + ".zip"
	if err := putFile(filepath.Join(dir, zipName), zb.Bytes()); err != nil {
		return nil, err
	}

	p := &Payload{Schema: Schema, Channel: fmt.Sprintf("v%d", dbgen.GenVersion), GenVer: dbgen.GenVersion,
		Generated: head.Generated, Published: time.Now().Format(time.RFC3339), Patch: head.Patch, AugWRPatch: head.AugWRPatch,
		DB:       File{Name: dbName, Size: int64(gz.Len()), SHA256: sum, Raw: int64(len(raw))},
		Icons:    File{Name: zipName, Size: int64(zb.Len()), SHA256: zsum},
		IconSums: sums, AppLatest: app}
	man, err := Sign(priv, p)
	if err != nil {
		return nil, err
	}
	if _, err := Verify(man, []ed25519.PublicKey{priv.Public().(ed25519.PublicKey)}); err != nil {
		return nil, fmt.Errorf("自检验签失败: %v", err)
	}
	// 旧 manifest 引用的文件从现在起退役: 刷新修改时间, 清理的 2 天宽限从退役算起(刚拿到旧 manifest 的客户端还能下)
	if prev != nil {
		now := time.Now()
		for _, f := range []string{prev.DB.Name, prev.Icons.Name} {
			if f != "" {
				_ = os.Chtimes(filepath.Join(dir, f), now, now)
			}
		}
	}
	if err := putFile(filepath.Join(dir, "manifest.json"), man); err != nil {
		return nil, err
	}
	cleanup(dir, map[string]bool{dbName: true, zipName: true, "manifest.json": true})
	return p, nil
}

// putFile 原子写入并确认 nginx(其他用户)可读; 内容寻址的文件已存在且内容相同就不重写
func putFile(path string, b []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, b) && !strings.HasSuffix(path, "manifest.json") {
		return nil
	}
	if err := atomicfile.Write(path, b); err != nil {
		return err
	}
	if err := os.Chmod(path, 0o644); err != nil {
		return err
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil { // 改名也刷盘(Linux)
		_ = d.Sync()
		d.Close()
	}
	return nil
}

var pubFile = regexp.MustCompile(`^(reco_db-[0-9a-f]{12}\.json\.gz|augicons-[0-9a-f]{12}\.zip|.*\.tmp-\d+(?:-\d+)?)$`)

// cleanup 删掉不再被引用、且超过 2 天的旧发布文件(正在下载旧 manifest 的客户端还能拿到文件)
func cleanup(dir string, keep map[string]bool) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if keep[e.Name()] || !pubFile.MatchString(e.Name()) {
			continue
		}
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > 48*time.Hour {
			if os.Remove(filepath.Join(dir, e.Name())) == nil {
				log.Printf("  清理旧文件 %s", e.Name())
			}
		}
	}
}

func readPublished(dir string, pub ed25519.PublicKey) *Payload {
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return nil
	}
	p, err := Verify(b, []ed25519.PublicKey{pub})
	if err != nil {
		log.Printf("  现有 manifest 无法验证(%v), 当作没有", err)
		return nil
	}
	return p
}
