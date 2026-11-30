package dbpub

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"hexkit/internal/dbgen"
)

func TestKeyParsingAndEnvelopeSignVerify(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	pubB64 := base64.StdEncoding.EncodeToString(pub)
	privB64 := base64.StdEncoding.EncodeToString(priv.Seed())

	parsedPriv, err := ParsePrivate("  " + privB64 + "\n")
	if err != nil {
		t.Fatalf("ParsePrivate 失败: %v", err)
	}
	if got := KeyID(parsedPriv.Public().(ed25519.PublicKey)); got != KeyID(pub) {
		t.Fatalf("KeyID 不一致: got=%s want=%s", got, KeyID(pub))
	}
	if _, err := ParsePrivate("bad-key"); err == nil {
		t.Fatal("无效私钥应报错")
	}

	pubs, err := ParsePublicKeys([]string{"", " " + pubB64 + " "})
	if err != nil || len(pubs) != 1 {
		t.Fatalf("ParsePublicKeys 失败: pubs=%v err=%v", pubs, err)
	}
	if _, err := ParsePublicKeys([]string{pubB64, "not-base64!"}); err == nil {
		t.Fatal("包含无效公钥时 ParsePublicKeys 应报错")
	}
	valid, errs := ParseValidPublicKeys([]string{"", pubB64, "not-base64!"})
	if len(valid) != 1 || len(errs) != 1 {
		t.Fatalf("ParseValidPublicKeys 应保留有效公钥并收集错误: valid=%d errs=%v", len(valid), errs)
	}

	p := &Payload{
		Schema:    Schema,
		Channel:   fmt.Sprintf("v%d", dbgen.GenVersion),
		GenVer:    dbgen.GenVersion,
		Generated: "2026-12-01T04:40:00",
		DB:        File{Name: "reco_db-0123456789ab.json.gz", Size: 12, SHA256: strings.Repeat("a", 64)},
		Icons:     File{Name: "augicons-0123456789ab.zip", Size: 34, SHA256: strings.Repeat("b", 64)},
	}
	man, err := Sign(priv, p)
	if err != nil {
		t.Fatalf("Sign 失败: %v", err)
	}
	got, err := Verify(man, pubs)
	if err != nil || got.Generated != p.Generated {
		t.Fatalf("Verify 失败: got=%+v err=%v", got, err)
	}

	otherPub, _, _ := ed25519.GenerateKey(nil)
	if _, err := Verify(man, []ed25519.PublicKey{otherPub}); err == nil {
		t.Fatal("错误公钥应拒绝验签")
	}
	if _, err := Verify(make([]byte, MaxManifest+1), pubs); err == nil {
		t.Fatal("超长 manifest 应拒绝")
	}
	badPath := []byte(strings.ReplaceAll(string(man), "reco_db-0123456789ab.json.gz", "../evil.gz"))
	// 签过篡改路径也必须拦截
	var env Envelope
	_ = json.Unmarshal(man, &env)
	badPayload := strings.ReplaceAll(env.Payload, "reco_db-0123456789ab.json.gz", "../evil.gz")
	var pBad Payload
	_ = json.Unmarshal([]byte(badPayload), &pBad)
	badMan, _ := Sign(priv, &pBad)
	if _, err := Verify(badMan, pubs); err == nil {
		t.Fatal("包含路径穿越文件名的 manifest 应拒绝")
	}
	_ = badPath

	// 程序更新与数据签名隔离验证
	appMan, err := SignApp(priv, &AppPayload{
		Version: "2099.1.1",
		File:    "HexKit-2099.1.1.exe",
		Size:    1024,
		SHA256:  strings.Repeat("c", 64),
	})
	if err != nil {
		t.Fatalf("SignApp 失败: %v", err)
	}
	if _, err := VerifyApp(appMan, pubs); err != nil {
		t.Fatalf("VerifyApp 失败: %v", err)
	}
	if _, err := Verify(appMan, pubs); err == nil {
		t.Fatal("程序更新 manifest 不应通过 DB Verify")
	}
	if _, err := VerifyApp(man, pubs); err == nil {
		t.Fatal("DB manifest 不应通过程序更新 VerifyApp")
	}
}

func makeMinimalRecoDBJSON(gen string) []byte {
	var champs []string
	for i := 0; i < 100; i++ {
		champs = append(champs, fmt.Sprintf(`"%d":{"name":"c%d","title":"t%d"}`, i+1, i+1, i+1))
	}
	var items []string
	for i := 0; i < 100; i++ {
		items = append(items, fmt.Sprintf(`"%d":{"name":"i%d"}`, 1000+i, i))
	}
	var augs []string
	for i := 0; i < 100; i++ {
		augs = append(augs, fmt.Sprintf(`"%d":{"icon":"augicons/%d.png"}`, 2000+i, 2000+i))
	}
	return []byte(fmt.Sprintf(
		`{"version":2,"genVer":%d,"generated_at":%q,"patch":"16.23","augWrPatch":"16.23","champions":{%s},"items":{%s},"augments":{%s}}`,
		dbgen.GenVersion, gen, strings.Join(champs, ","), strings.Join(items, ","), strings.Join(augs, ","),
	))
}

func TestPublishAndCleanupLifecycle(t *testing.T) {
	out, pubDir := t.TempDir(), t.TempDir()
	iconDir := filepath.Join(out, "assets", "augicons")
	if err := os.MkdirAll(iconDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		id := fmt.Sprintf("%d", 2000+i)
		if err := os.WriteFile(filepath.Join(iconDir, id+".png"), []byte("PNG"+id), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(out, "reco_db.json"), makeMinimalRecoDBJSON("2026-12-01T04:40:00"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 放两个旧垃圾文件用于验证 cleanup 保留期与 .tmp-<pid>-<seq> 清扫
	oldGZ := filepath.Join(pubDir, "reco_db-deadbeefcafe.json.gz")
	oldTmp := filepath.Join(pubDir, "manifest.json.tmp-999-12")
	_ = os.WriteFile(oldGZ, []byte("old"), 0o644)
	_ = os.WriteFile(oldTmp, []byte("tmp"), 0o644)
	staleTime := time.Now().Add(-72 * time.Hour)
	_ = os.Chtimes(oldGZ, staleTime, staleTime)
	_ = os.Chtimes(oldTmp, staleTime, staleTime)

	pub, priv, _ := ed25519.GenerateKey(nil)
	p1, err := Publish(out, pubDir, priv, "2026.11.27.1")
	if err != nil {
		t.Fatalf("首次 Publish 失败: %v", err)
	}
	if len(p1.IconSums) != 100 {
		t.Fatalf("期望 100 张图标校验, got=%d", len(p1.IconSums))
	}
	if _, err := os.Stat(oldGZ); !os.IsNotExist(err) {
		t.Fatal("过期旧 gz 文件未被 cleanup 清理")
	}
	if _, err := os.Stat(oldTmp); !os.IsNotExist(err) {
		t.Fatal("过期 .tmp-<pid>-<seq> 临时文件未被 cleanup 清理")
	}

	// 重复相同 generated_at 应拒绝防止回滚
	if _, err := Publish(out, pubDir, priv, "2026.11.27.1"); err == nil {
		t.Fatal("相同 generated_at 重复发布应被拒绝")
	}

	// 推进时间戳再次发布应成功，且旧文件因刚刚被重置 mtime（宽限 48h）而暂时保留
	_ = os.WriteFile(filepath.Join(out, "reco_db.json"), makeMinimalRecoDBJSON("2026-12-02T04:40:00"), 0o644)
	if _, err := Publish(out, pubDir, priv, "2026.11.27.1"); err != nil {
		t.Fatalf("第二次 Publish 失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(pubDir, p1.DB.Name)); err != nil {
		t.Fatalf("刚退役的上一版库应在 48h 宽限期内保留: %v", err)
	}

	man, err := os.ReadFile(filepath.Join(pubDir, "manifest.json"))
	if err != nil {
		t.Fatal(err)
	}
	if p2, err := Verify(man, []ed25519.PublicKey{pub}); err != nil || p2.Generated != "2026-12-02T04:40:00" {
		t.Fatalf("读取校验新 manifest 失败: %+v %v", p2, err)
	}
}
