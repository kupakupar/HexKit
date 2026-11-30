package atomicfile

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestWriteAndJSON(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "state.json")

	type sample struct {
		A string `json:"a"`
		N int    `json:"n"`
	}
	want := sample{A: "hello", N: 42}
	if err := WriteJSON(p, want, "  "); err != nil {
		t.Fatalf("WriteJSON 失败: %v", err)
	}
	var got sample
	if err := ReadJSON(p, &got); err != nil {
		t.Fatalf("ReadJSON 失败: %v", err)
	}
	if got != want {
		t.Fatalf("内容不一致: got=%+v want=%+v", got, want)
	}

	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "\n  \"a\"") {
		t.Fatalf("期望缩进格式 JSON, got=%s", raw)
	}

	noSyncPath := filepath.Join(dir, "cache.bin")
	if err := WriteNoSync(noSyncPath, []byte("cached")); err != nil {
		t.Fatalf("WriteNoSync 失败: %v", err)
	}
	if b, err := os.ReadFile(noSyncPath); err != nil || string(b) != "cached" {
		t.Fatalf("WriteNoSync 回读失败: %q %v", b, err)
	}

	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("遗留了临时文件: %s", e.Name())
		}
	}
}

func TestWriteConcurrentNoTempCollision(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "shared.dat")

	var wg sync.WaitGroup
	errs := make(chan error, 32)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				if err := Write(p, []byte(fmt.Sprintf("w-%d-%d", id, j))); err != nil {
					errs <- err
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("并发原子写失败: %v", err)
	}
	b, err := os.ReadFile(p)
	if err != nil || !strings.HasPrefix(string(b), "w-") {
		t.Fatalf("最终文件损坏: %q %v", b, err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 || ents[0].Name() != "shared.dat" {
		t.Fatalf("目录应只保留正式文件, 实际: %v", ents)
	}
}

func TestWriteFailurePreservesTarget(t *testing.T) {
	dir := t.TempDir()
	badDir := filepath.Join(dir, "missing")
	if err := Write(filepath.Join(badDir, "x.json"), []byte("{}")); err == nil {
		t.Fatal("写入不存在的目录应失败")
	}
}
