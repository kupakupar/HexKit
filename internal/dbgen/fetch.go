// fetch.go — 上游数据源 HTTP 客户端、Alt-DNS 拨号与磁盘缓存
package dbgen

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"hexkit/internal/atomicfile"
)

const (
	iesBase   = "https://data.v2.iesdev.com/api/v1/query_objects/prod/lol/"
	ddBase    = "https://ddragon.leagueoflegends.com/"
	cdBase    = "https://raw.communitydragon.org/latest/game/assets/ux/"
	aramggJS  = "https://aramgg.com/data/aram-mayhem-augments.zh_cn.json"
	opggBase  = "https://op.gg/lol/modes/aram-mayhem/"
	aramggAPI = "https://data.dtodo.cn/api/v1/zh-CN/data/"
)

// maxBody 单个响应的上限(最大的是 Data Dragon 的装备/英雄表, 几 MB)
const maxBody = 32 << 20

var (
	// errBlocked 源站限流/拒绝: 本次立刻停, 不重试
	errBlocked = fmt.Errorf("源站限流或拒绝访问(429/403), 本次停止更新")
	// errAramggAPI aramgg 官方接口拒绝(Key 无效 401 / 额度或频率 429): 退回公开数据文件, 不算整体被封
	errAramggAPI = fmt.Errorf("aramgg 官方接口拒绝(Key 无效或额度用完)")
	// errArammetaBlocked arammeta 拒绝(429/403): 只停这一个来源, 不算整体被封
	errArammetaBlocked = fmt.Errorf("arammeta 拒绝访问")
)

func newHTTPClients() (fast, slow *http.Client) {
	t := http.DefaultTransport.(*http.Transport).Clone() // 保留默认的代理/超时设置, 只换拨号
	t.DialContext = dialAltDNS
	fast = &http.Client{Timeout: 30 * time.Second, Transport: t}
	// arammeta 在 GitHub Pages 上, 从国内服务器下载很慢(2026-10-17 阿里云上海: tier-list 压缩后 211KB 要 2.5 秒,
	// 不压缩 30 秒下不完), 单个请求放宽到 2 分钟
	slow = &http.Client{Timeout: 2 * time.Minute, Transport: t}
	return fast, slow
}

// iesdev(Blitz 数据接口, Bunny CDN)在国内解析成 127.0.0.1: 2026-10-15 在阿里云上海实测, 系统 DNS、223.5.5.5、
// 119.29.29.29、8.8.8.8、国内 DoH 都是这样; 用 Quad9(不带客户端网段)解析能拿到真实边缘节点, 直连正常。
// 只对这个主机、且系统解析没有可用地址时才改用备用 DNS(走代理时拨的是代理地址, 不会进这里)
func dialAltDNS(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	host, port, err := net.SplitHostPort(addr)
	if err != nil || host != "data.v2.iesdev.com" {
		return d.DialContext(ctx, network, addr)
	}
	usable := func(ip net.IP) bool { return !ip.IsLoopback() && !ip.IsUnspecified() }
	if ips, err := net.DefaultResolver.LookupIPAddr(ctx, host); err == nil {
		for _, ip := range ips {
			if usable(ip.IP) {
				return d.DialContext(ctx, network, addr)
			}
		}
	}
	var last error
	for _, srv := range []string{"9.9.9.9:53", "149.112.112.112:53"} {
		r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, nw, _ string) (net.Conn, error) {
			return d.DialContext(ctx, nw, srv)
		}}
		ips, err := r.LookupIPAddr(ctx, host)
		if err != nil {
			last = err
			continue
		}
		for _, ip := range ips {
			if !usable(ip.IP) {
				continue
			}
			c, err := d.DialContext(ctx, network, net.JoinHostPort(ip.IP.String(), port))
			if err == nil {
				return c, nil
			}
			last = err
		}
	}
	return nil, fmt.Errorf("%s: 本机 DNS 只给了回环地址, 备用 DNS 也连不上: %v", host, last)
}

func (g *generator) fetch(url string) ([]byte, error) { return g.fetchH(url, nil) }

func (g *generator) fetchH(url string, hdr map[string]string) ([]byte, error) {
	sum := sha1.Sum([]byte(url))
	p := filepath.Join(g.opt.Cache, hex.EncodeToString(sum[:8]))
	if !g.opt.Refresh {
		if st, err := os.Stat(p); err == nil && time.Since(st.ModTime()) < g.maxAgeFor(url) && time.Since(st.ModTime()) >= 0 {
			return os.ReadFile(p)
		}
	}
	if g.blocked {
		return nil, errBlocked
	}
	var last error
	for try := 0; try < 3; try++ {
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("User-Agent", "Mozilla/5.0 (HexKit gendb)")
		for k, v := range hdr {
			req.Header.Set(k, v)
		}
		cli := g.httpc
		if strings.HasPrefix(url, arammetaBase) {
			cli = g.httpcSlow
		}
		resp, err := cli.Do(req)
		if err != nil {
			last = err
			time.Sleep(time.Duration(try+1) * time.Second)
			continue
		}
		b, rerr := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
		resp.Body.Close()
		if resp.StatusCode == 404 {
			return nil, fmt.Errorf("404 %s", url)
		}
		if strings.HasPrefix(url, aramggAPI) && (resp.StatusCode == 401 || resp.StatusCode == 429) {
			rem := resp.Header.Get("x-credits-remaining")
			ra := resp.Header.Get("Retry-After")
			if retry, wait := aramggAPIAction(resp.StatusCode, rem, ra, try); retry {
				log.Printf("aramgg 官方接口 HTTP 429(剩余额度 %s, Retry-After=%q), 退避 %s 后重试一次", rem, ra, wait)
				time.Sleep(wait)
				continue
			}
			log.Printf("aramgg 官方接口 HTTP %d(剩余额度 %s), 改用公开数据文件", resp.StatusCode, rem)
			return nil, errAramggAPI
		}
		if strings.HasPrefix(url, arammetaBase) && (resp.StatusCode == 429 || resp.StatusCode == 403) {
			log.Printf("arammeta 拒绝 HTTP %d, 本次不再请求它(其它来源照常)", resp.StatusCode)
			return nil, errArammetaBlocked
		}
		if resp.StatusCode == 429 || resp.StatusCode == 403 {
			g.blocked = true
			log.Printf("源站拒绝 HTTP %d %s(Retry-After=%q), 本次停止", resp.StatusCode, url, resp.Header.Get("Retry-After"))
			return nil, errBlocked
		}
		if resp.StatusCode != 200 {
			last = fmt.Errorf("HTTP %d %s", resp.StatusCode, url)
			time.Sleep(time.Duration(try+1) * time.Second)
			continue
		}
		if rerr != nil { // 读到一半断了: 不能把半份内容当成功(更不能进缓存)
			last = fmt.Errorf("读取 %s: %v", url, rerr)
			time.Sleep(time.Duration(try+1) * time.Second)
			continue
		}
		if len(b) > maxBody {
			return nil, fmt.Errorf("响应超过 %d MB: %s", maxBody>>20, url)
		}
		_ = atomicfile.WriteNoSync(p, b)
		if strings.HasPrefix(url, iesBase) {
			time.Sleep(150 * time.Millisecond) // 对 iesdev 客气点
		}
		if strings.HasPrefix(url, opggBase) {
			time.Sleep(500 * time.Millisecond) // 网页比接口重, 更慢一点
		}
		if strings.HasPrefix(url, aramggAPI) {
			time.Sleep(1100 * time.Millisecond) // 官方接口每个 Key 每分钟 60 次
		}
		if strings.HasPrefix(url, arammetaBase) {
			time.Sleep(250 * time.Millisecond)
		}
		return b, nil
	}
	return nil, last
}

// aramggAPIAction 区分 401(坏 Key 立即降级) 与 429(余额为 0 立即降级; 有余额且首次遇到则退避重试一次)
func aramggAPIAction(status int, creditsRemaining, retryAfter string, try int) (retry bool, wait time.Duration) {
	if status != 429 {
		return false, 0
	}
	if strings.TrimSpace(creditsRemaining) == "0" {
		return false, 0
	}
	if try > 0 {
		return false, 0
	}
	wait = 3 * time.Second
	if secs, err := strconv.Atoi(strings.TrimSpace(retryAfter)); err == nil && secs > 0 {
		wait = time.Duration(secs) * time.Second
		if wait < 2*time.Second {
			wait = 2 * time.Second
		}
		if wait > 15*time.Second {
			wait = 15 * time.Second
		}
	}
	return true, wait
}

func (g *generator) fetchJSON(url string, v any) error {
	b, err := g.fetch(url)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, v); err != nil {
		g.dropCache(url) // 坏内容不留在缓存里等过期
		return err
	}
	return nil
}

// dropCache 删掉某个地址的缓存(内容解析失败时调用)
func (g *generator) dropCache(url string) {
	sum := sha1.Sum([]byte(url))
	_ = os.Remove(filepath.Join(g.opt.Cache, hex.EncodeToString(sum[:8])))
}

// maxAgeFor 按来源分档的缓存有效期: 统计页/静态数据变化慢, 胜率/档位每天更新
func (g *generator) maxAgeFor(url string) time.Duration {
	switch {
	case strings.HasPrefix(url, opggBase), strings.Contains(url, "champion_builds"),
		strings.HasPrefix(url, ddBase+"cdn/"), strings.HasPrefix(url, cdBase):
		return g.opt.Heavy
	}
	return g.opt.Light
}

// pruneCache 删掉太旧的缓存文件(换过几次补丁后不再用的)
func (g *generator) pruneCache(age time.Duration) {
	ents, err := os.ReadDir(g.opt.Cache)
	if err != nil {
		return
	}
	for _, e := range ents {
		if info, err := e.Info(); err == nil && time.Since(info.ModTime()) > age {
			_ = os.Remove(filepath.Join(g.opt.Cache, e.Name()))
		}
	}
}
