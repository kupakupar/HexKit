// imgproxy.go — 静态图片本地缓存(只访问 ddragon / communitydragon)
//
//	fetchCached("dd", path) → https://ddragon.leagueoflegends.com/cdn/<path>
//	fetchCached("cd", path) → https://raw.communitydragon.org/latest/<path>
//
// 首次下载后存 %LOCALAPPDATA%\HexKit\imgcache, 之后离线秒开(国服连 ddragon 常常很慢)。
// 开发模式另有 /img/* HTTP 路由。
package main

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var imgHTTP = &http.Client{Timeout: 12 * time.Second}

var (
	imgSem    = make(chan struct{}, 6)
	imgLockMu sync.Mutex
)

type imgLock struct {
	sync.Mutex
	refs int
}

var imgLockTab = map[string]*imgLock{}

// imgKeyLock 同一图片只下载一次; 用完引用计数归零就从表里删掉
func imgKeyLock(k string) (*imgLock, func()) {
	imgLockMu.Lock()
	m := imgLockTab[k]
	if m == nil {
		m = &imgLock{}
		imgLockTab[k] = m
	}
	m.refs++
	imgLockMu.Unlock()
	return m, func() {
		imgLockMu.Lock()
		m.refs--
		if m.refs == 0 {
			delete(imgLockTab, k)
		}
		imgLockMu.Unlock()
	}
}

func imgContentType(p string) string {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	}
	return "application/octet-stream"
}

func imgOrigin(host, path string) (string, string, error) {
	switch host {
	case "dd":
		return "https://ddragon.leagueoflegends.com/cdn/" + path, path, nil
	case "cd":
		path = strings.ToLower(path)
		return "https://raw.communitydragon.org/latest/" + path, path, nil
	}
	return "", "", fmt.Errorf("unknown host")
}

// fetchCached 取图片字节: 先读磁盘缓存, 没有就下载并写缓存
func fetchCached(host, path string) ([]byte, error) {
	if path == "" || strings.Contains(path, "..") || strings.ContainsAny(path, "?#\\") {
		return nil, fmt.Errorf("bad path")
	}
	origin, path, err := imgOrigin(host, path)
	if err != nil {
		return nil, err
	}
	sum := sha1.Sum([]byte(host + "/" + path))
	key := hex.EncodeToString(sum[:])
	file := filepath.Join(dataDir(), "imgcache", key[:2], key+filepath.Ext(path))
	// ddragon 的英雄/装备/技能图标按版本号分目录, 换版本后全要重下: 另存一份不带版本号的, 新版本下载失败时先用它
	anyFile := ""
	if host == "dd" {
		if i := strings.Index(path, "/img/"); i > 0 {
			as := sha1.Sum([]byte("dd/any" + path[i:]))
			ak := hex.EncodeToString(as[:])
			anyFile = filepath.Join(dataDir(), "imgcache", ak[:2], ak+filepath.Ext(path))
		}
	}
	if b, err := os.ReadFile(file); err == nil && len(b) > 0 {
		if anyFile != "" { // 以前版本留下的缓存也补一份不带版本号的
			if _, serr := os.Stat(anyFile); serr != nil {
				_ = os.MkdirAll(filepath.Dir(anyFile), 0o755)
				if os.WriteFile(anyFile+".tmp", b, 0o644) == nil {
					_ = os.Rename(anyFile+".tmp", anyFile)
				}
			}
		}
		return b, nil
	}
	b, err := fetchOrigin(origin, key, file)
	if err != nil {
		if anyFile != "" {
			if ab, aerr := os.ReadFile(anyFile); aerr == nil && len(ab) > 0 {
				return ab, nil
			}
		}
		return nil, err
	}
	if anyFile != "" {
		_ = os.MkdirAll(filepath.Dir(anyFile), 0o755)
		if os.WriteFile(anyFile+".tmp", b, 0o644) == nil {
			_ = os.Rename(anyFile+".tmp", anyFile)
		}
	}
	return b, nil
}

// fetchOrigin 下载一张图并写进缓存文件(同一张只下一次)
func fetchOrigin(origin, key, file string) ([]byte, error) {
	l, release := imgKeyLock(key)
	defer release()
	l.Lock()
	defer l.Unlock()
	if b, err := os.ReadFile(file); err == nil && len(b) > 0 {
		return b, nil
	}
	imgSem <- struct{}{}
	defer func() { <-imgSem }()
	resp, err := imgHTTP.Get(origin)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 6<<20))
	if err != nil || len(b) == 0 {
		return nil, fmt.Errorf("下载失败")
	}
	_ = os.MkdirAll(filepath.Dir(file), 0o755)
	tmp := file + ".tmp"
	if os.WriteFile(tmp, b, 0o644) == nil {
		_ = os.Rename(tmp, file)
	}
	return b, nil
}

// handleImg 开发模式: /img/dd/<path> /img/cd/<path>
func handleImg(w http.ResponseWriter, r *http.Request) {
	host, path, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/img/"), "/")
	b, err := fetchCached(host, path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", imgContentType(path))
	w.Header().Set("Cache-Control", "max-age=604800")
	w.Write(b)
}
