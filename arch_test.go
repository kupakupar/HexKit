package main

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func moduleRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("获取工作目录失败: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wd, "go.mod")); err != nil {
		t.Fatalf("未在模块根目录找到 go.mod (%s): %v", wd, err)
	}
	return wd
}

func walkGoFiles(t *testing.T, root string, includeTests bool) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" || d.Name() == "dist" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		if !includeTests && strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		out = append(out, path)
		return nil
	})
	if err != nil {
		t.Fatalf("遍历 Go 文件失败: %v", err)
	}
	return out
}

func TestArchZeroThirdPartyDeps(t *testing.T) {
	root := moduleRoot(t)
	raw, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatalf("读取 go.mod 失败: %v", err)
	}
	for i, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, "//") {
			continue
		}
		if strings.HasPrefix(trim, "require") || strings.Contains(trim, " v") {
			t.Fatalf("go.mod 第 %d 行违反零第三方依赖约束: %q", i+1, trim)
		}
	}
}

func TestArchLineEndings(t *testing.T) {
	root := moduleRoot(t)
	crlfRequired := []string{
		"ocr.go",
		"panelperf_test.go",
		filepath.Join("kb", "augments_src.json"),
	}
	for _, rel := range crlfRequired {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", rel, err)
		}
		if !bytes.Contains(b, []byte("\r\n")) {
			t.Errorf("%s 必须保持 CRLF 行尾，但未检测到 \\r\\n", rel)
		}
		withoutCRLF := bytes.ReplaceAll(b, []byte("\r\n"), nil)
		if bytes.Contains(withoutCRLF, []byte("\n")) {
			t.Errorf("%s 存在混杂的 LF 裸换行，必须全部为 CRLF", rel)
		}
	}

	wfDir := filepath.Join(root, ".github", "workflows")
	if ents, err := os.ReadDir(wfDir); err == nil {
		for _, ent := range ents {
			if !strings.HasSuffix(ent.Name(), ".yml") && !strings.HasSuffix(ent.Name(), ".yaml") {
				continue
			}
			b, err := os.ReadFile(filepath.Join(wfDir, ent.Name()))
			if err != nil {
				t.Fatalf("读取 workflow %s 失败: %v", ent.Name(), err)
			}
			if bytes.Contains(b, []byte("\r")) {
				t.Errorf(".github/workflows/%s 必须使用 LF 行尾，检测到 \\r", ent.Name())
			}
		}
	}
}

func TestArchSyscallNewCallbackBudget(t *testing.T) {
	root := moduleRoot(t)
	files := walkGoFiles(t, root, false)
	fset := token.NewFileSet()
	total := 0
	for _, fp := range files {
		rel, _ := filepath.Rel(root, fp)
		f, err := parser.ParseFile(fset, fp, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", rel, err)
		}
		var walk func(n ast.Node, loopDepth int)
		walk = func(n ast.Node, loopDepth int) {
			if n == nil {
				return
			}
			switch x := n.(type) {
			case *ast.ForStmt, *ast.RangeStmt:
				ast.Inspect(x, func(inner ast.Node) bool {
					if inner == x {
						return true
					}
					walk(inner, loopDepth+1)
					return false
				})
				return
			case *ast.CallExpr:
				if sel, ok := x.Fun.(*ast.SelectorExpr); ok {
					if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "syscall" &&
						(sel.Sel.Name == "NewCallback" || sel.Sel.Name == "NewCallbackCDecl") {
						total++
						pos := fset.Position(x.Pos())
						if loopDepth > 0 {
							t.Errorf("%s:%d 禁止在循环内调用 syscall.%s", rel, pos.Line, sel.Sel.Name)
						}
					}
				}
			}
			for _, child := range astChildren(n) {
				walk(child, loopDepth)
			}
		}
		for _, decl := range f.Decls {
			if _, isFunc := decl.(*ast.FuncDecl); !isFunc {
				// 允许包级一次性初始化 syscall.NewCallback
			}
			walk(decl, 0)
		}
	}
	if total > 2 {
		t.Errorf("全库 syscall.NewCallback 调用点过多 (%d > 2)，存在槽位耗尽风险", total)
	}
}

func astChildren(n ast.Node) []ast.Node {
	var out []ast.Node
	ast.Inspect(n, func(c ast.Node) bool {
		if c == n || c == nil {
			return true
		}
		out = append(out, c)
		return false
	})
	return out
}

func TestArchNoSecretsOrLegacyDomain(t *testing.T) {
	root := moduleRoot(t)
	files := walkGoFiles(t, root, false)
	forbidden := []struct {
		needle string
		desc   string
	}{
		{"kupakupa." + "vip", "遗留域名"},
		{"BEGIN " + "PRIVATE KEY", "明文私钥"},
		{"BEGIN OPENSSH " + "PRIVATE KEY", "SSH 私钥"},
	}
	for _, fp := range files {
		rel, _ := filepath.Rel(root, fp)
		b, err := os.ReadFile(fp)
		if err != nil {
			t.Fatalf("读取 %s 失败: %v", rel, err)
		}
		s := string(b)
		for _, item := range forbidden {
			if strings.Contains(s, item.needle) {
				t.Errorf("%s 包含禁止内容 (%s)", rel, item.desc)
			}
		}
	}
}

func TestArchPackageImportDAG(t *testing.T) {
	root := moduleRoot(t)
	allowedInternalDeps := map[string]map[string]bool{
		"internal/atomicfile": {},
		"internal/dbgen": {
			"hexkit/internal/atomicfile": true,
		},
		"internal/dbpub": {
			"hexkit/internal/atomicfile": true,
			"hexkit/internal/dbgen":      true,
		},
	}

	files := walkGoFiles(t, root, true)
	fset := token.NewFileSet()
	for _, fp := range files {
		rel, _ := filepath.Rel(root, fp)
		relSlash := filepath.ToSlash(rel)
		pkgDir := filepath.ToSlash(filepath.Dir(rel))
		if pkgDir == "." {
			pkgDir = "main"
		}
		f, err := parser.ParseFile(fset, fp, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("解析导入 %s 失败: %v", relSlash, err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			if !strings.HasPrefix(path, "hexkit") {
				continue
			}
			if pkgDir == "main" && relSlash == "appupdate.go" && path == "hexkit/internal/dbgen" {
				t.Errorf("appupdate.go 禁止依赖 hexkit/internal/dbgen（文件写入应使用 internal/atomicfile）")
			}
			if strings.HasPrefix(pkgDir, "internal/") {
				allowed, known := allowedInternalDeps[pkgDir]
				if !known {
					t.Errorf("未知内部包 %s (导入自 %s)，请先在 arch_test.go 声明其允许依赖边界", pkgDir, relSlash)
					continue
				}
				if !allowed[path] {
					t.Errorf("内部包 %s (%s) 禁止导入 %s", pkgDir, relSlash, path)
				}
			}
		}
	}
}

func TestArchCanonicalAtomicWrite(t *testing.T) {
	root := moduleRoot(t)
	files := walkGoFiles(t, root, false)
	fset := token.NewFileSet()
	for _, fp := range files {
		rel, _ := filepath.Rel(root, fp)
		relSlash := filepath.ToSlash(rel)
		if relSlash == "internal/atomicfile/atomicfile.go" {
			continue
		}
		f, err := parser.ParseFile(fset, fp, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", relSlash, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Name == "os" && sel.Sel.Name == "WriteFile" {
				pos := fset.Position(call.Pos())
				t.Errorf("%s:%d 禁止在生产代码直接调用 os.WriteFile，请统一使用 internal/atomicfile", relSlash, pos.Line)
			}
			return true
		})
	}
}

func TestArchDBGenNoMutableRunGlobals(t *testing.T) {
	root := moduleRoot(t)
	allowedVars := map[string]bool{
		// 哨兵错误
		"errBlocked": true, "errAramggAPI": true, "errArammetaBlocked": true,
		// 预编译正则
		"itemRefRE": true, "markupRE": true, "comboNameRE": true,
		"flightRE": true, "opggTitle": true, "opggPatch": true,
		"spellRowRE": true, "metaIDRE": true, "masteriesRE": true,
		"tagRE": true, "spaceRE": true, "iconRE": true,
		// 静态只读查找表
		"champTierCut": true, "tagMap": true, "statMap": true,
		"descKW": true, "variantTagCN": true,
	}
	files := walkGoFiles(t, filepath.Join(root, "internal", "dbgen"), false)
	fset := token.NewFileSet()
	for _, fp := range files {
		rel, _ := filepath.Rel(root, fp)
		relSlash := filepath.ToSlash(rel)
		f, err := parser.ParseFile(fset, fp, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", relSlash, err)
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, id := range vs.Names {
					if !allowedVars[id.Name] {
						pos := fset.Position(id.Pos())
						t.Errorf("%s:%d 禁止在 internal/dbgen 新增包级变量 %q（运行状态应放进 generator 结构体）", relSlash, pos.Line, id.Name)
					}
				}
			}
		}
	}
}

func TestArchStateOwnership(t *testing.T) {
	root := moduleRoot(t)
	files := walkGoFiles(t, root, false)
	fset := token.NewFileSet()
	owners := map[string]string{
		"lcuAuto":  "lcufeat.go",
		"relic":    "relic.go",
		"augState": "augrec.go",
	}
	for _, fp := range files {
		rel, _ := filepath.Rel(root, fp)
		relSlash := filepath.ToSlash(rel)
		if strings.Contains(relSlash, "/") {
			continue
		}
		f, err := parser.ParseFile(fset, fp, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", relSlash, err)
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.VAR {
				continue
			}
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, id := range vs.Names {
					if id.Name == "reco" {
						pos := fset.Position(id.Pos())
						t.Errorf("%s:%d 禁止声明已移除的包级状态变量 reco", relSlash, pos.Line)
					}
				}
			}
		}
		skip := map[*ast.Ident]bool{}
		ast.Inspect(f, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.SelectorExpr:
				skip[x.Sel] = true
				if relSlash != "session.go" {
					if recv, ok := x.X.(*ast.Ident); ok && recv.Name == "session" && recv.Obj == nil && !ast.IsExported(x.Sel.Name) {
						pos := fset.Position(x.Pos())
						t.Errorf("%s:%d 禁止跨文件访问 session.%s（仅允许调用 session 导出方法）", relSlash, pos.Line, x.Sel.Name)
					}
				}
			case *ast.KeyValueExpr:
				if k, ok := x.Key.(*ast.Ident); ok {
					skip[k] = true
				}
			case *ast.Field:
				for _, name := range x.Names {
					skip[name] = true
				}
			case *ast.Ident:
				if skip[x] {
					return true
				}
				if x.Name == "reco" && x.Obj == nil {
					pos := fset.Position(x.Pos())
					t.Errorf("%s:%d 禁止引用已淘汰全局状态 reco", relSlash, pos.Line)
				}
				if owner, bounded := owners[x.Name]; bounded && relSlash != owner && x.Obj == nil {
					pos := fset.Position(x.Pos())
					t.Errorf("%s:%d 状态变量 %s 归属 %s，禁止跨文件直接访问", relSlash, pos.Line, x.Name, owner)
				}
			}
			return true
		})
	}
}
