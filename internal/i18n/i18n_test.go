package i18n

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// usedKeys : les textes passés à i18n.T dans tout le module. Un T dont le texte n'est pas une
// chaîne littérale fait échouer le test : sa traduction ne pourrait pas être vérifiée.
func usedKeys(t *testing.T) map[string]string {
	t.Helper()
	keys := map[string]string{}
	root := filepath.Join("..", "..")
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "i18n") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "T" {
				return true
			}
			if x, ok := sel.X.(*ast.Ident); !ok || x.Name != "i18n" {
				return true
			}
			s, ok := literal(call.Args[0])
			if !ok {
				t.Errorf("%s: i18n.T needs a string literal", fset.Position(call.Pos()))
				return true
			}
			keys[s] = fset.Position(call.Pos()).String()
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

// literal : la valeur d'une chaîne littérale, ou d'une concaténation de chaînes littérales.
func literal(e ast.Expr) (string, bool) {
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		s, err := strconv.Unquote(e.Value)
		return s, err == nil
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		a, ok1 := literal(e.X)
		b, ok2 := literal(e.Y)
		return a + b, ok1 && ok2
	case *ast.ParenExpr:
		return literal(e.X)
	}
	return "", false
}

var verbRE = regexp.MustCompile(`%[-+# 0]*[0-9]*(\.[0-9]+)?[a-zA-Z%]`)

func verbs(s string) string { return strings.Join(verbRE.FindAllString(s, -1), " ") }

func TestEveryTextIsTranslated(t *testing.T) {
	used := usedKeys(t)
	if len(used) < 50 {
		t.Fatalf("only %d texts found: is the scan broken?", len(used))
	}
	for code, table := range tables {
		for k, where := range used {
			tr, ok := table[k]
			if !ok {
				t.Errorf("[%s] missing translation (%s): %q", code, where, k)
				continue
			}
			if verbs(tr) != verbs(k) {
				t.Errorf("[%s] format verbs differ for %q: %q", code, k, tr)
			}
		}
		for k := range table {
			if _, ok := used[k]; !ok {
				t.Errorf("[%s] translation no longer used: %q", code, k)
			}
		}
	}
}

func TestResolve(t *testing.T) {
	if Resolve(French) != French || Resolve(Spanish) != Spanish {
		t.Fatal("an explicit choice must win")
	}
	for in, want := range map[string]string{"fr-FR": "fr", "es_419": "es", "en-US": "en", "de-DE": "", "pt.UTF-8": ""} {
		c := baseCode(in)
		if want != "" && c != want {
			t.Errorf("baseCode(%q) = %q", in, c)
		}
		if want == "" && supported(c) {
			t.Errorf("%q must not be supported", in)
		}
	}
}

func TestT(t *testing.T) {
	defer Set(English)
	Set(French)
	if got := T("Ready."); got != fr["Ready."] {
		t.Fatalf("T = %q", got)
	}
	Set("de")
	if Current() != English || T("Ready.") != "Ready." {
		t.Fatal("unknown language must fall back to English")
	}
}
