package dbgen

import (
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestGeneratorStateIsolation(t *testing.T) {
	srv429 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "rate limited", http.StatusTooManyRequests)
	}))
	defer srv429.Close()

	srvOK := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`["16.23.1"]`))
	}))
	defer srvOK.Close()

	var wg sync.WaitGroup
	errs := make(chan string, 4)

	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			gBlocked := newGenerator(Options{Cache: t.TempDir(), Out: t.TempDir(), Refresh: true, AramggKey: "bad-key", Light: time.Minute})
			if _, err := gBlocked.fetch(srv429.URL + "/blocked"); err != errBlocked {
				errs <- "blocked generator did not set errBlocked"
				return
			}
			if !gBlocked.blocked {
				errs <- "gBlocked.blocked should be true"
				return
			}
			gBlocked.aramggKeyBad = true
			gBlocked.aramggUsedAPI = true
			gBlocked.am.patch = "16.19"
			gBlocked.cd.all = map[string]bool{"1": true}

			// 独立实例不得受上面的 blocked/aramgg/am/cd 状态污染
			gClean := newGenerator(Options{Cache: t.TempDir(), Out: t.TempDir(), Refresh: true, Light: time.Minute})
			var vers []string
			if err := gClean.fetchJSON(srvOK.URL+"/ok", &vers); err != nil {
				errs <- "clean generator polluted: " + err.Error()
				return
			}
			if len(vers) != 1 || vers[0] != "16.23.1" {
				errs <- "unexpected versions from clean generator"
				return
			}
			if gClean.blocked || gClean.aramggKeyBad || gClean.aramggUsedAPI || gClean.am.patch != "" || len(gClean.cd.all) != 0 {
				errs <- "clean generator state leaked from other instance"
				return
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for msg := range errs {
		t.Fatal(msg)
	}
}
