package main

import (
	"crypto/ed25519"
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"hexkit/internal/dbpub"
)

// TestAppCheckPinnedAndRetry 验证 releases/latest 重定向后会固定到具体 tag 目录下载 exe, 且下载失败不会吞掉 LastCheck
func TestAppCheckPinnedAndRetry(t *testing.T) {
	t.Setenv("HEXKIT_DATADIR", t.TempDir())
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	origKeys := appPubKeys
	appPubKeys = []string{base64.StdEncoding.EncodeToString(pub)}
	appUpd.Lock()
	origSt, origNote, origWorking, origNextRetry, origFails := appUpd.st, appUpd.note, appUpd.working, appUpd.nextRetry, appUpd.fails
	appUpd.st = appUpdState{}
	appUpd.note, appUpd.working, appUpd.nextRetry, appUpd.fails = "", false, time.Time{}, 0
	appUpd.Unlock()
	defer func() {
		appPubKeys = origKeys
		appUpd.Lock()
		appUpd.st = origSt
		appUpd.note = origNote
		appUpd.working = origWorking
		appUpd.nextRetry = origNextRetry
		appUpd.fails = origFails
		appUpd.Unlock()
	}()

	exeBytes := []byte("MZ-fake-hexkit-binary-for-test")
	man, err := dbpub.SignApp(priv, &dbpub.AppPayload{
		Version:   "2099.1.1",
		File:      "HexKit-2099.1.1.exe",
		Size:      int64(len(exeBytes)),
		SHA256:    dbpub.SumHex(exeBytes),
		Published: time.Now().Format(time.RFC3339),
	})
	if err != nil {
		t.Fatal(err)
	}

	var serveExe atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest/download/manifest.json":
			http.Redirect(w, r, "/releases/download/v2099.1.1/manifest.json", http.StatusFound)
		case "/releases/download/v2099.1.1/manifest.json":
			w.Write(man)
		case "/releases/download/v2099.1.1/HexKit-2099.1.1.exe":
			if !serveExe.Load() {
				http.Error(w, "temporary fail", http.StatusServiceUnavailable)
				return
			}
			w.Write(exeBytes)
		default:
			// /latest/download/HexKit-2099.1.1.exe 如果未固定 tag 会落到这里并失败
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("HEXKIT_APP_URL", srv.URL+"/latest/download/")

	if err := appCheck(false); err == nil {
		t.Fatal("exe 503 时 appCheck 应该返回错误")
	}
	appUpd.Lock()
	if !appUpd.st.LastCheck.IsZero() {
		appUpd.Unlock()
		t.Fatal("下载失败时不该写入 LastCheck")
	}
	if appUpd.nextRetry.IsZero() || appUpd.fails != 1 {
		appUpd.Unlock()
		t.Fatalf("下载失败应记录退避时间: fails=%d nextRetry=%v", appUpd.fails, appUpd.nextRetry)
	}
	appUpd.Unlock()

	serveExe.Store(true)
	if err := appCheck(false); err != nil {
		t.Fatalf("固定 tag 后下载应成功: %v", err)
	}
	appUpd.Lock()
	defer appUpd.Unlock()
	if appUpd.st.LastCheck.IsZero() || !appUpd.nextRetry.IsZero() || appUpd.fails != 0 {
		t.Fatalf("成功后应记录 LastCheck 并清退避: %+v fails=%d", appUpd.st, appUpd.fails)
	}
	if appUpd.st.Version != "2099.1.1" || appUpd.st.SHA256 != dbpub.SumHex(exeBytes) {
		t.Fatalf("暂存状态不对: %+v", appUpd.st)
	}
}

// TestAppLive 从远程发布源取程序更新(设 HEXKIT_LIVE=1): 用内置的程序更新公钥验签, 下载 exe 核对大小和哈希
func TestAppLive(t *testing.T) {
	if os.Getenv("HEXKIT_LIVE") == "" {
		t.Skip("设 HEXKIT_LIVE=1")
	}
	man, err := remoteGetWith(manifestHTTP, appRemoteURL()+"manifest.json", dbpub.MaxManifest)
	if err != nil {
		t.Fatal(err)
	}
	p, err := dbpub.VerifyApp(man, appTrustedKeys())
	if err != nil {
		t.Fatal(err)
	}
	exe, err := remoteGetWith(appHTTP, appRemoteURL()+p.File, dbpub.MaxAppExe)
	if err != nil {
		t.Fatal(err)
	}
	if int64(len(exe)) != p.Size || dbpub.SumHex(exe) != p.SHA256 {
		t.Fatalf("大小/哈希不符: %d/%d", len(exe), p.Size)
	}
	t.Logf("最新程序 %s(%d KB), 签名和哈希都对; 说明: %s", p.Version, p.Size/1024, p.Notes)
	// 数据签名的钥匙不能冒充程序更新
	if _, err := dbpub.VerifyApp(man, dbTrustedKeys()); err == nil {
		t.Fatal("数据签名公钥竟然验过了程序更新")
	}
}
