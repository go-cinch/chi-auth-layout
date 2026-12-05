package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type funcInfo struct {
	name     string
	recvName string
	recvType string
	decl     *ast.FuncDecl
	file     *ast.File
	absFile  string
	startLn  int
	endLn    int
}

type closureInfo struct {
	lit       *ast.FuncLit
	file      *ast.File
	absFile   string
	startLn   int
	endLn     int
	enclosing *funcInfo
}

type sourcePackage struct {
	dir          string
	absDir       string
	relSlash     string
	name         string
	fset         *token.FileSet
	fileImports  map[*ast.File]map[string]string
	dependencies map[string]*sourcePackage
	consts       map[string]string
	types        map[string]ast.Expr
	typeFiles    map[string]*ast.File
	structFields map[string]map[string]typeExprRef
	funcs        map[string]*funcInfo
	methods      map[string]*funcInfo
	closures     []*closureInfo
}

type typeExprRef struct {
	pkg  *sourcePackage
	file *ast.File
	expr ast.Expr
}

type sourceIndex struct {
	packages []*sourcePackage
	byRel    map[string]*sourcePackage
	byAbsDir map[string]*sourcePackage
}

type handlerTarget struct {
	pkg      *sourcePackage
	file     *ast.File
	recvName string
	recvType string
	fnType   *ast.FuncType
	body     *ast.BlockStmt
}

func loadSourceIndex(root string) *sourceIndex {
	idx := &sourceIndex{
		byRel:    make(map[string]*sourcePackage),
		byAbsDir: make(map[string]*sourcePackage),
	}
	cleanRoot := filepath.Clean(strings.TrimSpace(root))
	if cleanRoot == "" {
		return idx
	}
	info, err := os.Stat(cleanRoot)
	if err != nil || !info.IsDir() {
		return idx
	}
	absRoot, err := filepath.Abs(cleanRoot)
	if err != nil {
		absRoot = cleanRoot
	}

	_ = filepath.WalkDir(cleanRoot, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if !entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(cleanRoot, path)
		if err != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		if relSlash == "docs" || strings.HasPrefix(relSlash, "docs/") || relSlash == "cmd" || strings.HasPrefix(relSlash, "cmd/") {
			return filepath.SkipDir
		}
		if path == cleanRoot {
			return nil
		}
		fset := token.NewFileSet()
		parsed, err := parser.ParseDir(fset, path, func(fi os.FileInfo) bool {
			n := fi.Name()
			return strings.HasSuffix(n, ".go") && !strings.HasSuffix(n, "_test.go") && !strings.HasSuffix(n, ".pb.go")
		}, parser.SkipObjectResolution)
		if err != nil {
			return nil
		}
		absDir, err := filepath.Abs(path)
		if err != nil {
			absDir = filepath.Join(absRoot, rel)
		}
		for _, astPkg := range parsed {
			sp := &sourcePackage{
				dir:          path,
				absDir:       filepath.Clean(absDir),
				relSlash:     relSlash,
				name:         astPkg.Name,
				fset:         fset,
				fileImports:  make(map[*ast.File]map[string]string),
				dependencies: make(map[string]*sourcePackage),
				consts:       make(map[string]string),
				types:        make(map[string]ast.Expr),
				typeFiles:    make(map[string]*ast.File),
				structFields: make(map[string]map[string]typeExprRef),
				funcs:        make(map[string]*funcInfo),
				methods:      make(map[string]*funcInfo),
			}
			for fname, f := range astPkg.Files {
				absFile, err := filepath.Abs(fname)
				if err != nil {
					absFile = fname
				}
				sp.collectFile(filepath.Clean(absFile), f)
			}
			idx.packages = append(idx.packages, sp)
			idx.byRel[relSlash] = sp
			idx.byAbsDir[sp.absDir] = sp
		}
		return nil
	})

	for _, sp := range idx.packages {
		for _, impMap := range sp.fileImports {
			for alias, impPath := range impMap {
				for _, cand := range idx.packages {
					if strings.HasSuffix(impPath, "/internal/"+cand.relSlash) || strings.HasSuffix(impPath, "/"+cand.relSlash) {
						sp.dependencies[alias] = cand
						break
					}
				}
			}
		}
	}
	return idx
}

func (p *sourcePackage) collectFile(absFile string, f *ast.File) {
	imps := make(map[string]string)
	for _, imp := range f.Imports {
		val, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		alias := filepath.Base(val)
		if imp.Name != nil && imp.Name.Name != "_" && imp.Name.Name != "." {
			alias = imp.Name.Name
		}
		imps[alias] = val
	}
	p.fileImports[f] = imps

	for _, decl := range f.Decls {
		switch d := decl.(type) {
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				switch s := spec.(type) {
				case *ast.ValueSpec:
					if d.Tok == token.CONST {
						for i, name := range s.Names {
							if i < len(s.Values) {
								if lit, ok := evalBasicConst(s.Values[i]); ok {
									p.consts[name.Name] = lit
								}
							}
						}
					}
				case *ast.TypeSpec:
					p.types[s.Name.Name] = s.Type
					p.typeFiles[s.Name.Name] = f
					if st, ok := s.Type.(*ast.StructType); ok && st.Fields != nil {
						fields := make(map[string]typeExprRef)
						for _, field := range st.Fields.List {
							for _, n := range field.Names {
								fields[n.Name] = typeExprRef{pkg: p, file: f, expr: field.Type}
							}
						}
						p.structFields[s.Name.Name] = fields
					}
				}
			}
		case *ast.FuncDecl:
			startLn := p.fset.Position(d.Pos()).Line
			endLn := p.fset.Position(d.End()).Line
			fi := &funcInfo{
				name:    d.Name.Name,
				decl:    d,
				file:    f,
				absFile: absFile,
				startLn: startLn,
				endLn:   endLn,
			}
			if d.Recv != nil && len(d.Recv.List) > 0 {
				fi.recvType = baseTypeName(d.Recv.List[0].Type)
				if len(d.Recv.List[0].Names) > 0 {
					fi.recvName = d.Recv.List[0].Names[0].Name
				}
				if fi.recvType != "" {
					p.methods[fi.recvType+"."+fi.name] = fi
				}
			} else {
				p.funcs[fi.name] = fi
			}
			if d.Body != nil {
				ast.Inspect(d.Body, func(n ast.Node) bool {
					lit, ok := n.(*ast.FuncLit)
					if !ok {
						return true
					}
					p.closures = append(p.closures, &closureInfo{
						lit:       lit,
						file:      f,
						absFile:   absFile,
						startLn:   p.fset.Position(lit.Pos()).Line,
						endLn:     p.fset.Position(lit.End()).Line,
						enclosing: fi,
					})
					return true
				})
			}
		}
	}
}

func (idx *sourceIndex) resolveDep(pkg *sourcePackage, file *ast.File, alias string) *sourcePackage {
	if pkg == nil {
		return nil
	}
	if file != nil {
		if imps, ok := pkg.fileImports[file]; ok {
			if impPath, exists := imps[alias]; exists {
				for _, cand := range idx.packages {
					if strings.HasSuffix(impPath, "/internal/"+cand.relSlash) || strings.HasSuffix(impPath, "/"+cand.relSlash) {
						return cand
					}
				}
			}
		}
	}
	return pkg.dependencies[alias]
}

func (idx *sourceIndex) resolveConstString(pkg *sourcePackage, file *ast.File, expr ast.Expr) (string, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind == token.STRING {
			s, err := strconv.Unquote(e.Value)
			return s, err == nil
		}
	case *ast.Ident:
		if pkg != nil {
			if v, ok := pkg.consts[e.Name]; ok {
				return v, true
			}
		}
	case *ast.SelectorExpr:
		if alias, ok := e.X.(*ast.Ident); ok {
			if dep := idx.resolveDep(pkg, file, alias.Name); dep != nil {
				if v, ok := dep.consts[e.Sel.Name]; ok {
					return v, true
				}
			}
		}
	}
	return "", false
}

func (idx *sourceIndex) findHandler(handlerFunc, handlerFile string, handlerLine int) *handlerTarget {
	if idx == nil || len(idx.packages) == 0 {
		return nil
	}
	cleanFile := filepath.Clean(strings.TrimSpace(handlerFile))
	var pkg *sourcePackage
	if cleanFile != "" && cleanFile != "." && !strings.HasPrefix(cleanFile, "<") {
		if sp, ok := idx.byAbsDir[filepath.Dir(cleanFile)]; ok {
			pkg = sp
		} else {
			slashFile := filepath.ToSlash(cleanFile)
			if i := strings.Index(slashFile, "/internal/"); i >= 0 {
				rel := filepath.ToSlash(filepath.Dir(slashFile[i+len("/internal/"):]))
				pkg = idx.byRel[rel]
			}
		}
	}

	trimmedFunc := strings.TrimSuffix(strings.TrimSpace(handlerFunc), "-fm")
	isMethodWrapper := strings.HasSuffix(strings.TrimSpace(handlerFunc), "-fm")
	if pkg == nil && trimmedFunc != "" {
		if i := strings.Index(trimmedFunc, "/internal/"); i >= 0 {
			rest := trimmedFunc[i+len("/internal/"):]
			if dot := strings.IndexByte(rest, '.'); dot > 0 {
				pkg = idx.byRel[rest[:dot]]
			}
		}
	}
	if pkg == nil {
		return nil
	}

	if !isMethodWrapper && handlerLine > 0 && cleanFile != "" {
		var best *closureInfo
		for _, cl := range pkg.closures {
			if (cl.absFile == cleanFile || filepath.Base(cl.absFile) == filepath.Base(cleanFile)) &&
				handlerLine >= cl.startLn && handlerLine <= cl.endLn {
				if best == nil || (cl.endLn-cl.startLn) < (best.endLn-best.startLn) {
					best = cl
				}
			}
		}
		if best != nil && best.lit.Body != nil {
			t := &handlerTarget{
				pkg:    pkg,
				file:   best.file,
				fnType: best.lit.Type,
				body:   best.lit.Body,
			}
			if best.enclosing != nil {
				t.recvName = best.enclosing.recvName
				t.recvType = best.enclosing.recvType
			}
			return t
		}
	}

	if trimmedFunc != "" {
		sym := trimmedFunc
		if slash := strings.LastIndexByte(sym, '/'); slash >= 0 {
			sym = sym[slash+1:]
		}
		if dot := strings.IndexByte(sym, '.'); dot >= 0 {
			sym = sym[dot+1:]
		}
		if strings.HasPrefix(sym, "(") {
			if closeIdx := strings.Index(sym, ")."); closeIdx > 0 {
				recv := strings.TrimPrefix(sym[1:closeIdx], "*")
				meth := sym[closeIdx+2:]
				if fi, ok := pkg.methods[recv+"."+meth]; ok && fi.decl.Body != nil {
					return &handlerTarget{
						pkg:      pkg,
						file:     fi.file,
						recvName: fi.recvName,
						recvType: fi.recvType,
						fnType:   fi.decl.Type,
						body:     fi.decl.Body,
					}
				}
			}
		} else if fi, ok := pkg.funcs[sym]; ok && fi.decl.Body != nil {
			return &handlerTarget{
				pkg:    pkg,
				file:   fi.file,
				fnType: fi.decl.Type,
				body:   fi.decl.Body,
			}
		}
	}

	if handlerLine > 0 && cleanFile != "" {
		for _, fi := range pkg.methods {
			if (fi.absFile == cleanFile || filepath.Base(fi.absFile) == filepath.Base(cleanFile)) &&
				handlerLine >= fi.startLn && handlerLine <= fi.endLn && fi.decl.Body != nil {
				return &handlerTarget{
					pkg:      pkg,
					file:     fi.file,
					recvName: fi.recvName,
					recvType: fi.recvType,
					fnType:   fi.decl.Type,
					body:     fi.decl.Body,
				}
			}
		}
		for _, fi := range pkg.funcs {
			if (fi.absFile == cleanFile || filepath.Base(fi.absFile) == filepath.Base(cleanFile)) &&
				handlerLine >= fi.startLn && handlerLine <= fi.endLn && fi.decl.Body != nil {
				return &handlerTarget{
					pkg:    pkg,
					file:   fi.file,
					fnType: fi.decl.Type,
					body:   fi.decl.Body,
				}
			}
		}
	}
	return nil
}

func baseTypeName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.StarExpr:
		return baseTypeName(e.X)
	case *ast.SelectorExpr:
		return e.Sel.Name
	default:
		return ""
	}
}

func evalBasicConst(expr ast.Expr) (string, bool) {
	lit, ok := expr.(*ast.BasicLit)
	if !ok {
		return "", false
	}
	if lit.Kind == token.STRING {
		s, err := strconv.Unquote(lit.Value)
		return s, err == nil
	}
	if lit.Kind == token.INT {
		return lit.Value, true
	}
	return "", false
}
