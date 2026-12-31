package main

import (
	"bytes"
	"fmt"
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

func checkSyscallNewCallback(fset *token.FileSet, relSlash string, f *ast.File) (int, []string) {
	scAliases := map[string]bool{}
	var errs []string
	for _, imp := range f.Imports {
		if imp.Path.Value != `"syscall"` {
			continue
		}
		if imp.Name == nil {
			scAliases["syscall"] = true
			continue
		}
		switch imp.Name.Name {
		case "_":
		case ".":
			pos := fset.Position(imp.Pos())
			errs = append(errs, fmt.Sprintf("%s:%d 禁止 dot-import \"syscall\"", relSlash, pos.Line))
		default:
			scAliases[imp.Name.Name] = true
		}
	}
	if len(scAliases) == 0 {
		return 0, errs
	}
	total := 0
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
				if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Obj == nil && scAliases[pkg.Name] &&
					(sel.Sel.Name == "NewCallback" || sel.Sel.Name == "NewCallbackCDecl") {
					total++
					if loopDepth > 0 {
						pos := fset.Position(x.Pos())
						errs = append(errs, fmt.Sprintf("%s:%d 禁止在循环内调用 %s.%s", relSlash, pos.Line, pkg.Name, sel.Sel.Name))
					}
					for _, arg := range x.Args {
						walk(arg, loopDepth)
					}
					return
				}
			}
		case *ast.SelectorExpr:
			if pkg, ok := x.X.(*ast.Ident); ok && pkg.Obj == nil && scAliases[pkg.Name] &&
				(x.Sel.Name == "NewCallback" || x.Sel.Name == "NewCallbackCDecl") {
				total++
				pos := fset.Position(x.Pos())
				errs = append(errs, fmt.Sprintf("%s:%d 禁止将 %s.%s 作为函数值逃逸", relSlash, pos.Line, pkg.Name, x.Sel.Name))
				return
			}
		}
		for _, child := range astChildren(n) {
			walk(child, loopDepth)
		}
	}
	for _, decl := range f.Decls {
		walk(decl, 0)
	}
	return total, errs
}

func TestArchSyscallNewCallbackBudget(t *testing.T) {
	root := moduleRoot(t)
	files := walkGoFiles(t, root, false)
	fset := token.NewFileSet()
	total := 0
	for _, fp := range files {
		rel, _ := filepath.Rel(root, fp)
		relSlash := filepath.ToSlash(rel)
		f, err := parser.ParseFile(fset, fp, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", relSlash, err)
		}
		cnt, errs := checkSyscallNewCallback(fset, relSlash, f)
		total += cnt
		for _, msg := range errs {
			t.Error(msg)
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

func checkCanonicalAtomicWrite(fset *token.FileSet, relSlash string, f *ast.File) []string {
	if relSlash == "internal/atomicfile/atomicfile.go" {
		return nil
	}
	osAliases := map[string]bool{}
	var errs []string
	for _, imp := range f.Imports {
		if imp.Path.Value != `"os"` {
			continue
		}
		if imp.Name == nil {
			osAliases["os"] = true
			continue
		}
		switch imp.Name.Name {
		case "_":
		case ".":
			pos := fset.Position(imp.Pos())
			errs = append(errs, fmt.Sprintf("%s:%d 禁止 dot-import \"os\"", relSlash, pos.Line))
		default:
			osAliases[imp.Name.Name] = true
		}
	}
	if len(osAliases) == 0 {
		return errs
	}
	ast.Inspect(f, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "WriteFile" {
			return true
		}
		if pkg, ok := sel.X.(*ast.Ident); ok && pkg.Obj == nil && osAliases[pkg.Name] {
			pos := fset.Position(sel.Pos())
			errs = append(errs, fmt.Sprintf("%s:%d 禁止在生产代码直接调用或逃逸引用 os.WriteFile，请统一使用 internal/atomicfile", relSlash, pos.Line))
		}
		return true
	})
	return errs
}

func TestArchCanonicalAtomicWrite(t *testing.T) {
	root := moduleRoot(t)
	files := walkGoFiles(t, root, false)
	fset := token.NewFileSet()
	for _, fp := range files {
		rel, _ := filepath.Rel(root, fp)
		relSlash := filepath.ToSlash(rel)
		f, err := parser.ParseFile(fset, fp, nil, parser.ImportsOnly)
		if err == nil {
			f, err = parser.ParseFile(fset, fp, nil, 0)
		}
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", relSlash, err)
		}
		for _, msg := range checkCanonicalAtomicWrite(fset, relSlash, f) {
			t.Error(msg)
		}
	}
}

func dbgenRootIdent(e ast.Expr) *ast.Ident {
	for {
		switch x := e.(type) {
		case *ast.ParenExpr:
			e = x.X
		case *ast.IndexExpr:
			e = x.X
		case *ast.SliceExpr:
			e = x.X
		case *ast.Ident:
			return x
		default:
			return nil
		}
	}
}

func dbgenSliceOrParenIdent(e ast.Expr) *ast.Ident {
	for {
		switch x := e.(type) {
		case *ast.ParenExpr:
			e = x.X
		case *ast.SliceExpr:
			e = x.X
		case *ast.Ident:
			return x
		default:
			return nil
		}
	}
}

func checkDBGenNoMutableRunGlobals(fset *token.FileSet, relSlash string, f *ast.File) []string {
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
	readonlyTables := map[string]bool{
		"champTierCut": true, "tagMap": true, "statMap": true,
		"descKW": true, "variantTagCN": true,
	}
	var errs []string
	pkgSpecs := map[any]bool{}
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
			pkgSpecs[vs] = true
			for _, id := range vs.Names {
				if !allowedVars[id.Name] {
					pos := fset.Position(id.Pos())
					errs = append(errs, fmt.Sprintf("%s:%d 禁止在 internal/dbgen 新增包级变量 %q（运行状态应放进 generator 结构体）", relSlash, pos.Line, id.Name))
				}
			}
		}
	}
	isPkgTable := func(id *ast.Ident) bool {
		if id == nil || !readonlyTables[id.Name] {
			return false
		}
		return id.Obj == nil || pkgSpecs[id.Obj.Decl]
	}
	for _, decl := range f.Decls {
		fd, ok := decl.(*ast.FuncDecl)
		if !ok || fd.Body == nil {
			continue
		}
		aliases := map[string]bool{}
		isRefOrAlias := func(id *ast.Ident) bool {
			return isPkgTable(id) || (id != nil && aliases[id.Name])
		}
		changed := true
		for changed {
			changed = false
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				switch x := n.(type) {
				case *ast.AssignStmt:
					for i, rhs := range x.Rhs {
						if i >= len(x.Lhs) {
							continue
						}
						if rid := dbgenSliceOrParenIdent(rhs); isRefOrAlias(rid) {
							if lid, ok := x.Lhs[i].(*ast.Ident); ok && !aliases[lid.Name] {
								aliases[lid.Name] = true
								changed = true
							}
						}
					}
				case *ast.ValueSpec:
					for i, val := range x.Values {
						if i >= len(x.Names) {
							continue
						}
						if rid := dbgenSliceOrParenIdent(val); isRefOrAlias(rid) {
							nm := x.Names[i].Name
							if !aliases[nm] {
								aliases[nm] = true
								changed = true
							}
						}
					}
				}
				return true
			})
		}
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.AssignStmt:
				for _, lhs := range x.Lhs {
					if id := dbgenRootIdent(lhs); isRefOrAlias(id) {
						pos := fset.Position(x.Pos())
						errs = append(errs, fmt.Sprintf("%s:%d 禁止写入只读查找表 %s", relSlash, pos.Line, id.Name))
					}
				}
			case *ast.IncDecStmt:
				if id := dbgenRootIdent(x.X); isRefOrAlias(id) {
					pos := fset.Position(x.Pos())
					errs = append(errs, fmt.Sprintf("%s:%d 禁止修改只读查找表 %s", relSlash, pos.Line, id.Name))
				}
			case *ast.CallExpr:
				if fn, ok := x.Fun.(*ast.Ident); ok && fn.Name == "delete" && fn.Obj == nil && len(x.Args) > 0 {
					if id := dbgenRootIdent(x.Args[0]); isRefOrAlias(id) {
						pos := fset.Position(x.Pos())
						errs = append(errs, fmt.Sprintf("%s:%d 禁止 delete 只读查找表 %s", relSlash, pos.Line, id.Name))
					}
				}
			case *ast.UnaryExpr:
				if x.Op == token.AND {
					if id := dbgenRootIdent(x.X); isRefOrAlias(id) {
						pos := fset.Position(x.Pos())
						errs = append(errs, fmt.Sprintf("%s:%d 禁止取只读查找表地址 %s", relSlash, pos.Line, id.Name))
					}
				}
			}
			return true
		})
	}
	return errs
}

func TestArchDBGenNoMutableRunGlobals(t *testing.T) {
	root := moduleRoot(t)
	files := walkGoFiles(t, filepath.Join(root, "internal", "dbgen"), false)
	fset := token.NewFileSet()
	for _, fp := range files {
		rel, _ := filepath.Rel(root, fp)
		relSlash := filepath.ToSlash(rel)
		f, err := parser.ParseFile(fset, fp, nil, 0)
		if err != nil {
			t.Fatalf("解析 %s 失败: %v", relSlash, err)
		}
		for _, msg := range checkDBGenNoMutableRunGlobals(fset, relSlash, f) {
			t.Error(msg)
		}
	}
}

func checkStateOwnership(fset *token.FileSet, relSlash string, f *ast.File) []string {
	owners := map[string]string{
		"lcuAuto":     "lcufeat.go",
		"relic":       "relic.go",
		"augState":    "augrec.go",
		"scanBusy":    "augrec.go",
		"augGeo":      "aug_match.go",
		"augGeoMu":    "aug_match.go",
		"calib":       "dev_http.go",
		"devFakeGame": "gui_gamewin.go",
	}
	var errs []string
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok {
			continue
		}
		switch gd.Tok {
		case token.VAR:
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				for _, id := range vs.Names {
					if id.Name == "reco" {
						pos := fset.Position(id.Pos())
						errs = append(errs, fmt.Sprintf("%s:%d 禁止声明已移除的包级状态变量 reco", relSlash, pos.Line))
					}
				}
			}
		case token.TYPE:
			if relSlash != "session.go" {
				continue
			}
			for _, spec := range gd.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || ts.Name.Name != "matchSession" {
					continue
				}
				st, ok := ts.Type.(*ast.StructType)
				if !ok {
					continue
				}
				for _, fld := range st.Fields.List {
					for _, nm := range fld.Names {
						if ast.IsExported(nm.Name) {
							pos := fset.Position(nm.Pos())
							errs = append(errs, fmt.Sprintf("%s:%d matchSession 不允许暴露导出字段 %s", relSlash, pos.Line, nm.Name))
						}
					}
				}
			}
		}
	}
	skip := map[*ast.Ident]bool{}
	allowedSession := map[*ast.Ident]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch x := n.(type) {
		case *ast.SelectorExpr:
			skip[x.Sel] = true
			if relSlash != "session.go" {
				if recv, ok := x.X.(*ast.Ident); ok && recv.Name == "session" && recv.Obj == nil && ast.IsExported(x.Sel.Name) {
					allowedSession[recv] = true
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
		case *ast.FuncDecl:
			if x.Recv != nil {
				skip[x.Name] = true
			}
		case *ast.LabeledStmt:
			skip[x.Label] = true
		case *ast.BranchStmt:
			if x.Label != nil {
				skip[x.Label] = true
			}
		case *ast.Ident:
			if skip[x] {
				return true
			}
			if x.Name == "reco" && x.Obj == nil {
				pos := fset.Position(x.Pos())
				errs = append(errs, fmt.Sprintf("%s:%d 禁止引用已淘汰全局状态 reco", relSlash, pos.Line))
			}
			if x.Name == "session" && relSlash != "session.go" && x.Obj == nil && !allowedSession[x] {
				pos := fset.Position(x.Pos())
				errs = append(errs, fmt.Sprintf("%s:%d 禁止跨文件访问私有成员或别名逃逸 session（仅允许直接调用其导出方法）", relSlash, pos.Line))
			}
			if owner, bounded := owners[x.Name]; bounded && relSlash != owner && x.Obj == nil {
				pos := fset.Position(x.Pos())
				errs = append(errs, fmt.Sprintf("%s:%d 状态变量 %s 归属 %s，禁止跨文件直接访问", relSlash, pos.Line, x.Name, owner))
			}
		}
		return true
	})
	return errs
}

func TestArchStateOwnership(t *testing.T) {
	root := moduleRoot(t)
	files := walkGoFiles(t, root, false)
	fset := token.NewFileSet()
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
		for _, msg := range checkStateOwnership(fset, relSlash, f) {
			t.Error(msg)
		}
	}
}

func TestArchGuardsRejectBypasses(t *testing.T) {
	fset := token.NewFileSet()
	parse := func(src string) *ast.File {
		t.Helper()
		f, err := parser.ParseFile(fset, "bad.go", src, 0)
		if err != nil {
			t.Fatalf("解析反例失败: %v", err)
		}
		return f
	}
	for name, src := range map[string]string{
		"os_alias_call": `package main; import fs "os"; func f() { _ = fs.WriteFile("a", nil, 0644) }`,
		"os_func_value": `package main; import "os"; var wf = os.WriteFile`,
	} {
		if errs := checkCanonicalAtomicWrite(fset, "other.go", parse(src)); len(errs) == 0 {
			t.Errorf("checkCanonicalAtomicWrite 未拦截反例 %s", name)
		}
	}
	for name, src := range map[string]string{
		"alias_addr":   `package main; func f() { a := &session; _ = a }`,
		"alias_val":    `package main; func f() { a := session; _ = a }`,
		"private_fld":  `package main; func f() { session.st.myChamp = 1 }`,
		"set_for_test": `package main; func f() { session.setForTest(nil) }`,
		"owner_alias":  `package main; func f() { p := &lcuAuto; _ = p }`,
	} {
		if errs := checkStateOwnership(fset, "other.go", parse(src)); len(errs) == 0 {
			t.Errorf("checkStateOwnership 未拦截反例 %s", name)
		}
	}
	for name, src := range map[string]string{
		"write_map":         `package dbgen; func f() { tagMap["x"] = "y" }`,
		"del_map":           `package dbgen; func f() { delete(tagMap, "x") }`,
		"addr_slice":        `package dbgen; func f() { _ = &champTierCut[0] }`,
		"alias_del_map":     `package dbgen; func f() { alias := tagMap; delete(alias, "x") }`,
		"alias_write_slice": `package dbgen; func f() { alias := champTierCut[:]; alias[0].Tier = 9 }`,
	} {
		if errs := checkDBGenNoMutableRunGlobals(fset, "internal/dbgen/bad.go", parse(src)); len(errs) == 0 {
			t.Errorf("checkDBGenNoMutableRunGlobals 未拦截反例 %s", name)
		}
	}
	for name, src := range map[string]string{
		"sc_alias_loop": `package main; import sc "syscall"; func f() { for { sc.NewCallback(nil) } }`,
		"sc_func_val":   `package main; import "syscall"; func f() { fn := syscall.NewCallback; _ = fn }`,
	} {
		if _, errs := checkSyscallNewCallback(fset, "bad.go", parse(src)); len(errs) == 0 {
			t.Errorf("checkSyscallNewCallback 未拦截反例 %s", name)
		}
	}
}

func TestArchLayerIsolation(t *testing.T) {
	root := moduleRoot(t)
	noHTTP := map[string]bool{
		"session.go":           true,
		"db.go":                true,
		"dbfresh.go":           true,
		"augrec.go":            true,
		"aug_match.go":         true,
		"augthink.go":          true,
		"augthink_view.go":     true,
		"bandadvice.go":        true,
		"reco.go":              true,
		"comp_role.go":         true,
		"userprefs.go":         true,
		"itemplan.go":          true,
		"itemplan_aug.go":      true,
		"itemplan_dir.go":      true,
		"itemplan_excl.go":     true,
		"itemplan_threat.go":   true,
		"augocr.go":            true,
		"auground.go":          true,
		"augtrack.go":          true,
		"deathrecap.go":        true,
		"decisions.go":         true,
		"headliner.go":         true,
		"heartsteel.go":        true,
		"pentaui.go":           true,
		"relic.go":             true,
		"review_stats.go":      true,
		"style.go":             true,
		"tabboard.go":          true,
		"tabrelic.go":          true,
		"gui_gamewin.go":       true,
		"gui_items_overlay.go": true,
		"gui_aug_overlay.go":   true,
		"gui_panel.go":         true,
		"gui_panel_browse.go":  true,
		"gui_panel_review.go":  true,
	}
	noPlatform := map[string]bool{
		"session.go":           true,
		"db.go":                true,
		"dbfresh.go":           true,
		"augrec.go":            true,
		"aug_match.go":         true,
		"augthink.go":          true,
		"augthink_view.go":     true,
		"bandadvice.go":        true,
		"reco.go":              true,
		"comp_role.go":         true,
		"userprefs.go":         true,
		"itemplan.go":          true,
		"itemplan_aug.go":      true,
		"itemplan_dir.go":      true,
		"itemplan_excl.go":     true,
		"itemplan_threat.go":   true,
		"augocr.go":            true,
		"auground.go":          true,
		"augtrack.go":          true,
		"deathrecap.go":        true,
		"decisions.go":         true,
		"headliner.go":         true,
		"heartsteel.go":        true,
		"pentaui.go":           true,
		"relic.go":             true,
		"review_stats.go":      true,
		"style.go":             true,
		"tabboard.go":          true,
		"tabrelic.go":          true,
		"gui_gamewin.go":       true,
		"gui_items_overlay.go": true,
		"gui_panel_browse.go":  true,
		"gui_panel_review.go":  true,
	}
	fset := token.NewFileSet()
	for _, fp := range walkGoFiles(t, root, false) {
		rel, _ := filepath.Rel(root, fp)
		relSlash := filepath.ToSlash(rel)
		if !noHTTP[relSlash] && !noPlatform[relSlash] {
			continue
		}
		f, err := parser.ParseFile(fset, fp, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("解析导入 %s 失败: %v", relSlash, err)
		}
		for _, imp := range f.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if noHTTP[relSlash] && p == "net/http" {
				t.Errorf("%s 属于核心/域内模块，禁止导入 net/http", relSlash)
			}
			if noPlatform[relSlash] && (p == "syscall" || p == "unsafe") {
				t.Errorf("%s 属于纯逻辑模块，禁止导入 %s（Win32/底层操作请留在 win32.go 或 capture.go）", relSlash, p)
			}
		}
	}
}
