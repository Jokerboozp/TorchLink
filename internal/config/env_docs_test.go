package config

import (
	"bufio"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const envCommentsFile = "../../scripts/lib/env-comments.tsv"

// envComments reads the variable descriptions the deployment scripts write
// above each setting in a generated environment file.
func envComments(t *testing.T) map[string]string {
	t.Helper()
	f, err := os.Open(envCommentsFile)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	descriptions := map[string]string{}
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		name, description, ok := strings.Cut(scanner.Text(), "\t")
		if !ok || name == "" || description == "" {
			t.Fatalf("malformed line in %s: %q", envCommentsFile, scanner.Text())
		}
		if _, dup := descriptions[name]; dup {
			t.Fatalf("%s is described twice in %s", name, envCommentsFile)
		}
		descriptions[name] = description
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return descriptions
}

// Every variable the configuration reads is described for operators, so a
// new setting cannot ship without its explanation in generated env files.
func TestEveryConfigVariableIsDescribed(t *testing.T) {
	descriptions := envComments(t)
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	variable := regexp.MustCompile(`^IOT_[A-Z0-9_]+$`)
	read := map[string]bool{}
	fset := token.NewFileSet()
	for _, source := range sources {
		if strings.HasSuffix(source, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, source, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if lit, ok := n.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if value, err := strconv.Unquote(lit.Value); err == nil && variable.MatchString(value) {
					read[value] = true
				}
			}
			return true
		})
	}
	if len(read) < 100 {
		t.Fatalf("found only %d configuration variables; the scan is broken", len(read))
	}
	var missing []string
	for name := range read {
		if descriptions[name] == "" {
			missing = append(missing, name)
		}
	}
	slices.Sort(missing)
	if len(missing) > 0 {
		t.Fatalf("describe these variables in scripts/lib/env-comments.tsv: %s", strings.Join(missing, ", "))
	}
}
