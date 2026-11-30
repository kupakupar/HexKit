// Package atomicfile 提供同目录临时文件 + 落盘改名的原子持久化原语（零外部依赖）。
package atomicfile

import (
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"
)

var (
	tempSeq      atomic.Uint64
	replaceLocks [64]sync.Mutex
)

// Write 将 data 原子写入 path（同目录临时文件 → fsync → 重命名覆盖）。
func Write(path string, data []byte) error {
	return writeFile(path, data, true)
}

// WriteNoSync 将 data 原子写入 path，跳过 fsync（适用于可重建的高频缓存）。
func WriteNoSync(path string, data []byte) error {
	return writeFile(path, data, false)
}

func writeFile(path string, data []byte, sync bool) error {
	tmp, err := WriteTemp(path, data, sync)
	if err != nil {
		return err
	}
	if err := Replace(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// Replace 将临时文件改名覆盖到 dst；同进程内对同一目标路径串行化改名，并对 Windows 安全软件瞬时拒绝做短暂退避重试。
func Replace(tmp, dst string) error {
	h := fnv.New32a()
	_, _ = h.Write([]byte(filepath.Clean(dst)))
	mu := &replaceLocks[h.Sum32()%uint32(len(replaceLocks))]
	mu.Lock()
	defer mu.Unlock()

	backoffs := []time.Duration{5 * time.Millisecond, 15 * time.Millisecond, 30 * time.Millisecond, 60 * time.Millisecond}
	var err error
	for attempt := 0; ; attempt++ {
		if err = os.Rename(tmp, dst); err == nil {
			return nil
		}
		if attempt >= len(backoffs) {
			return err
		}
		time.Sleep(backoffs[attempt])
	}
}

// WriteTemp 在 path 同目录创建唯一临时文件并写入 data；成功返回临时文件路径。
func WriteTemp(path string, data []byte, sync bool) (string, error) {
	tmp := fmt.Sprintf("%s.tmp-%d-%d", path, os.Getpid(), tempSeq.Add(1))
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return "", err
	}
	_, werr := f.Write(data)
	var serr error
	if werr == nil && sync {
		serr = f.Sync()
	}
	cerr := f.Close()
	if werr != nil || serr != nil || cerr != nil {
		_ = os.Remove(tmp)
		return "", fmt.Errorf("写临时文件失败: %v %v %v", werr, serr, cerr)
	}
	return tmp, nil
}

// WriteJSON 将 v 序列化为 JSON（indent 为空时紧凑输出）后原子写入 path。
func WriteJSON(path string, v any, indent string) error {
	var (
		b   []byte
		err error
	)
	if indent == "" {
		b, err = json.Marshal(v)
	} else {
		b, err = json.MarshalIndent(v, "", indent)
	}
	if err != nil {
		return err
	}
	return Write(path, b)
}

// ReadJSON 从 path 读取并反序列化 JSON 到 dst。
func ReadJSON(path string, dst any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, dst)
}
