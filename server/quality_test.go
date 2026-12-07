package main

import (
	"bytes"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const (
	maxGoFuncLines      = 85
	maxGoFuncStatements = 55
	maxGoCyclomatic     = 15
	maxGoNestDepth      = 4
	maxGoParams         = 6
	maxGoFileLines      = 550
)

var forbiddenRawRoomStatuses = map[string]bool{
	"lobby":        true,
	"candidates":   true,
	"shortlisting": true,
	"voting":       true,
	"relocating":   true,
	"pending":      true,
	"decided":      true,
}

func walkGoFiles(t *testing.T, includeTests bool) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != "." && (strings.HasPrefix(d.Name(), ".") || d.Name() == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		if !includeTests && strings.HasSuffix(path, "_test.go") {
			return nil
		}
		files = append(files, filepath.ToSlash(path))
		return nil
	})
	if err != nil {
		t.Fatalf("walk Go files: %v", err)
	}
	if len(files) < 20 {
		t.Fatalf("expected at least 20 Go files, found %d", len(files))
	}
	return files
}

func countCodeLines(src []byte, startLine, endLine int) int {
	lines := strings.Split(string(src), "\n")
	count := 0
	for ln := startLine; ln <= endLine && ln <= len(lines); ln++ {
		trimmed := strings.TrimSpace(lines[ln-1])
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			continue
		}
		count++
	}
	return count
}

func cyclomaticComplexity(body *ast.BlockStmt) int {
	complexity := 1
	ast.Inspect(body, func(n ast.Node) bool {
		switch node := n.(type) {
		case *ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.CommClause:
			complexity++
		case *ast.CaseClause:
			if len(node.List) > 0 {
				complexity++
			}
		case *ast.BinaryExpr:
			if node.Op == token.LAND || node.Op == token.LOR {
				complexity++
			}
		}
		return true
	})
	return complexity
}

func countStatements(body *ast.BlockStmt) int {
	count := 0
	ast.Inspect(body, func(n ast.Node) bool {
		switch n.(type) {
		case *ast.AssignStmt, *ast.BranchStmt, *ast.DeferStmt, *ast.ExprStmt,
			*ast.GoStmt, *ast.IncDecStmt, *ast.ReturnStmt, *ast.SendStmt,
			*ast.IfStmt, *ast.ForStmt, *ast.RangeStmt, *ast.SwitchStmt,
			*ast.TypeSwitchStmt, *ast.SelectStmt:
			count++
		}
		return true
	})
	return count
}

func measureIfDepth(stmt *ast.IfStmt, depth int) int {
	maxDepth := maxNestingDepth(stmt.Body, depth+1)
	if stmt.Else == nil {
		return maxDepth
	}
	var elseDepth int
	if elseIf, ok := stmt.Else.(*ast.IfStmt); ok {
		// else-if chain shares the same nesting level as its parent if.
		elseDepth = measureIfDepth(elseIf, depth)
	} else {
		elseDepth = maxNestingDepth(stmt.Else, depth+1)
	}
	return max(maxDepth, elseDepth)
}

func maxNestingDepth(node ast.Node, depth int) int {
	if node == nil {
		return depth
	}
	maxDepth := depth
	ast.Inspect(node, func(n ast.Node) bool {
		if n == node {
			return true
		}
		switch stmt := n.(type) {
		case *ast.IfStmt:
			maxDepth = max(maxDepth, measureIfDepth(stmt, depth))
			return false
		case *ast.ForStmt:
			maxDepth = max(maxDepth, maxNestingDepth(stmt.Body, depth+1))
			return false
		case *ast.RangeStmt:
			maxDepth = max(maxDepth, maxNestingDepth(stmt.Body, depth+1))
			return false
		case *ast.FuncLit:
			// Closures (e.g. pgx.BeginFunc callbacks) get their own nesting budget.
			maxDepth = max(maxDepth, maxNestingDepth(stmt.Body, 0))
			return false
		}
		return true
	})
	return maxDepth
}

func countFieldListParams(fl *ast.FieldList) int {
	if fl == nil {
		return 0
	}
	total := 0
	for _, field := range fl.List {
		if len(field.Names) == 0 {
			total++
		} else {
			total += len(field.Names)
		}
	}
	return total
}

func isSwallowedErrorCall(rhs ast.Expr) (string, bool) {
	call, ok := rhs.(*ast.CallExpr)
	if !ok {
		return "", false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	pkg, ok := sel.X.(*ast.Ident)
	if !ok {
		return "", false
	}
	name := pkg.Name + "." + sel.Sel.Name
	switch name {
	case "json.Marshal", "json.Unmarshal", "io.ReadAll", "hex.DecodeString":
		return name, true
	default:
		return "", false
	}
}

func TestGoFormatting(t *testing.T) {
	for _, path := range walkGoFiles(t, true) {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		lfSrc := bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
		formatted, err := format.Source(lfSrc)
		if err != nil {
			t.Fatalf("format %s: %v", path, err)
		}
		if !bytes.Equal(lfSrc, formatted) {
			t.Errorf("%s: not gofmt-formatted; run gofmt -w %s", path, path)
		}
	}
}

func TestCodeQualityGuardrails(t *testing.T) {
	fset := token.NewFileSet()
	for _, path := range walkGoFiles(t, false) {
		src, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		lfSrc := bytes.ReplaceAll(src, []byte("\r\n"), []byte("\n"))
		file, err := parser.ParseFile(fset, path, lfSrc, parser.ParseComments)
		if err != nil {
			t.Fatalf("parse %s: %v", path, err)
		}

		trimmed := strings.TrimSuffix(string(lfSrc), "\n")
		totalLines := strings.Count(trimmed, "\n") + 1
		if totalLines > maxGoFileLines {
			t.Errorf("%s: %d lines exceeds max %d; split into cohesive files", path, totalLines, maxGoFileLines)
		}

		for _, cg := range file.Comments {
			for _, c := range cg.List {
				if strings.HasPrefix(strings.TrimSpace(c.Text), "//nolint") {
					pos := fset.Position(c.Pos())
					t.Errorf("%s:%d: forbidden //nolint directive in production code", path, pos.Line)
				}
			}
		}

		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			start := fset.Position(fn.Pos()).Line
			end := fset.Position(fn.End()).Line
			if codeLines := countCodeLines(lfSrc, start, end); codeLines > maxGoFuncLines {
				t.Errorf("%s:%d: func %s has %d code lines (max %d)", path, start, fn.Name.Name, codeLines, maxGoFuncLines)
			}
			if stmts := countStatements(fn.Body); stmts > maxGoFuncStatements {
				t.Errorf("%s:%d: func %s has %d statements (max %d)", path, start, fn.Name.Name, stmts, maxGoFuncStatements)
			}
			if cc := cyclomaticComplexity(fn.Body); cc > maxGoCyclomatic {
				t.Errorf("%s:%d: func %s has cyclomatic complexity %d (max %d)", path, start, fn.Name.Name, cc, maxGoCyclomatic)
			}
			if depth := maxNestingDepth(fn.Body, 0); depth > maxGoNestDepth {
				t.Errorf("%s:%d: func %s has nesting depth %d (max %d)", path, start, fn.Name.Name, depth, maxGoNestDepth)
			}
			if params := countFieldListParams(fn.Type.Params); params > maxGoParams {
				t.Errorf("%s:%d: func %s has %d parameters (max %d)", path, start, fn.Name.Name, params, maxGoParams)
			}
		}

		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.AssignStmt:
				if len(node.Rhs) == 1 && len(node.Lhs) >= 1 {
					if ident, ok := node.Lhs[len(node.Lhs)-1].(*ast.Ident); ok && ident.Name == "_" {
						if callName, bad := isSwallowedErrorCall(node.Rhs[0]); bad {
							pos := fset.Position(node.Pos())
							t.Errorf("%s:%d: swallowed error from %s", path, pos.Line, callName)
						}
					}
				}
			case *ast.ExprStmt:
				if callName, bad := isSwallowedErrorCall(node.X); bad {
					pos := fset.Position(node.Pos())
					t.Errorf("%s:%d: ignored error return from %s", path, pos.Line, callName)
				}
			case *ast.BasicLit:
				if path != "room_status.go" && !strings.HasPrefix(path, "internal/") && node.Kind == token.STRING {
					val, err := strconv.Unquote(node.Value)
					if err == nil && forbiddenRawRoomStatuses[val] {
						pos := fset.Position(node.Pos())
						t.Errorf("%s:%d: raw room status literal %q; use status* constant from room_status.go", path, pos.Line, val)
					}
				}
			}
			return true
		})
	}
}
