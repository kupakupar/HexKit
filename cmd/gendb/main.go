// gendb — 推荐库生成器的命令行入口(开发期): 写到项目根目录, 再随 exe 内嵌
//
// 用法(在项目根目录):
//
//	go run ./cmd/gendb            // 拉最新数据, 输出 reco_db.json + db_report.md + assets/augmap.json + assets/augicons/
//	go run ./cmd/gendb -refresh   // 忽略缓存强制重拉
//
// 生成逻辑在 internal/dbgen(运行时自更新用的是同一套代码)。
package main

import (
	"flag"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hexkit/internal/dbgen"
)

func main() {
	out := flag.String("out", ".", "项目根目录(输出 reco_db.json 与 assets/)")
	cache := flag.String("cache", filepath.Join(os.Getenv("LOCALAPPDATA"), "HexKit", "gendb_cache"), "原始数据缓存目录")
	refresh := flag.Bool("refresh", false, "忽略缓存强制重新下载")
	light := flag.Duration("light", 20*time.Hour, "轻量源(胜率/档位)缓存有效期")
	heavy := flag.Duration("heavy", 72*time.Hour, "重源(OP.GG 页面/450 出装/静态数据)缓存有效期")
	only := flag.String("only", "", "只生成这些英雄 id(逗号分隔, 调试用, 不写库)")
	noKey := flag.Bool("nokey", false, "不用 aramgg 官方接口(额度留给服务器), 只用公开数据文件")
	flag.Parse()
	// aramgg 官方接口 Key: 环境变量 HEXKIT_ARAMGG_KEY, 或 %LOCALAPPDATA%\HexKit\aramgg_key.txt(和运行时自更新共用)
	key := os.Getenv("HEXKIT_ARAMGG_KEY")
	if key == "" && !*noKey {
		b, _ := os.ReadFile(filepath.Join(os.Getenv("LOCALAPPDATA"), "HexKit", "aramgg_key.txt"))
		key = strings.TrimSpace(string(b))
	}
	log.SetFlags(log.Ltime)
	if err := dbgen.Run(dbgen.Options{Out: *out, Cache: *cache, Refresh: *refresh, Light: *light, Heavy: *heavy, Only: *only, AramggKey: key}); err != nil {
		log.Fatal(err)
	}
}
