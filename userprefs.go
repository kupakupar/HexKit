// userprefs.go — 按英雄持久化的用户出装偏好（锁流派、偏好鞋、屏蔽情境装）
//
// 持久化文件: %LOCALAPPDATA%\HexKit\user_prefs.json，统一经 internal/atomicfile 原子落盘，
// 严格遵守锁外写盘（userPrefs.mu 只保护内存副本，落盘由独立 saveMu 串行）。
package main

import (
	"path/filepath"
	"slices"
	"strconv"
	"sync"

	"hexkit/internal/atomicfile"
)

type champPrefs struct {
	LockVariant string   `json:"lockVariant,omitempty"` // 锁定流派 ID（禁止跟买方向漂移）
	PrefBoot    string   `json:"prefBoot,omitempty"`    // 偏好二级鞋 ID
	BanItems    []string `json:"banItems,omitempty"`    // 屏蔽的情境装/反制装 ID
}

type userPrefsFile struct {
	Version int                   `json:"version"`
	Champs  map[string]champPrefs `json:"champs"`
}

var userPrefs struct {
	mu        sync.Mutex
	saveMu    sync.Mutex
	loadedDir string
	champs    map[string]champPrefs
}

func userPrefsPath() string { return filepath.Join(dataDir(), "user_prefs.json") }

func cloneChampPrefs(p champPrefs) champPrefs {
	p.BanItems = slices.Clone(p.BanItems)
	return p
}

func cleanChampPrefs(p champPrefs) champPrefs {
	var bans []string
	seen := map[string]bool{}
	for _, id := range p.BanItems {
		if id != "" && !seen[id] {
			seen[id] = true
			bans = append(bans, id)
		}
	}
	p.BanItems = bans
	return p
}

func (p champPrefs) empty() bool {
	return p.LockVariant == "" && p.PrefBoot == "" && len(p.BanItems) == 0
}

func userPrefsEnsureLoadedLocked() {
	dir := dataDir()
	if userPrefs.loadedDir == dir && userPrefs.champs != nil {
		return
	}
	userPrefs.loadedDir = dir
	userPrefs.champs = map[string]champPrefs{}
	var f userPrefsFile
	if err := atomicfile.ReadJSON(filepath.Join(dir, "user_prefs.json"), &f); err == nil && f.Champs != nil {
		for k, v := range f.Champs {
			v = cleanChampPrefs(v)
			if !v.empty() {
				userPrefs.champs[k] = v
			}
		}
	}
}

func userPrefsSnapshotLocked() userPrefsFile {
	out := userPrefsFile{Version: 1, Champs: make(map[string]champPrefs, len(userPrefs.champs))}
	for k, v := range userPrefs.champs {
		out.Champs[k] = cloneChampPrefs(v)
	}
	return out
}

func userPrefsSave(path string, snap userPrefsFile) error {
	userPrefs.saveMu.Lock()
	defer userPrefs.saveMu.Unlock()
	return atomicfile.WriteJSON(path, snap, "  ")
}

// getChampPrefs 返回指定英雄的出装偏好深拷贝。
func getChampPrefs(champID int) champPrefs {
	if champID <= 0 {
		return champPrefs{}
	}
	userPrefs.mu.Lock()
	defer userPrefs.mu.Unlock()
	userPrefsEnsureLoadedLocked()
	return cloneChampPrefs(userPrefs.champs[strconv.Itoa(champID)])
}

// setChampPrefs 覆写指定英雄的出装偏好并原子落盘（全空时自动删除该英雄条目）。
func setChampPrefs(champID int, p champPrefs) error {
	if champID <= 0 {
		return nil
	}
	p = cleanChampPrefs(p)
	key := strconv.Itoa(champID)
	userPrefs.mu.Lock()
	userPrefsEnsureLoadedLocked()
	if p.empty() {
		delete(userPrefs.champs, key)
	} else {
		userPrefs.champs[key] = cloneChampPrefs(p)
	}
	snap := userPrefsSnapshotLocked()
	path := userPrefsPath()
	userPrefs.mu.Unlock()
	return userPrefsSave(path, snap)
}

// setChampLockVariant 设置或清除指定英雄的锁定流派（空串解除锁定）。
func setChampLockVariant(champID int, vid string) error {
	p := getChampPrefs(champID)
	p.LockVariant = vid
	return setChampPrefs(champID, p)
}

// setChampPrefBoot 设置或清除指定英雄的偏好鞋（空串清除）。
func setChampPrefBoot(champID int, bootID string) error {
	p := getChampPrefs(champID)
	p.PrefBoot = bootID
	return setChampPrefs(champID, p)
}

// toggleChampBanItem 切换指定英雄屏蔽某件情境装的状态，返回切换后是否处于屏蔽态。
func toggleChampBanItem(champID int, itemID string) (bool, error) {
	if champID <= 0 || itemID == "" {
		return false, nil
	}
	p := getChampPrefs(champID)
	idx := slices.Index(p.BanItems, itemID)
	banned := false
	if idx >= 0 {
		p.BanItems = slices.Delete(p.BanItems, idx, idx+1)
	} else {
		p.BanItems = append(p.BanItems, itemID)
		banned = true
	}
	return banned, setChampPrefs(champID, p)
}

func resetChampPrefsForTest() {
	userPrefs.mu.Lock()
	userPrefs.loadedDir = ""
	userPrefs.champs = nil
	userPrefs.mu.Unlock()
}
