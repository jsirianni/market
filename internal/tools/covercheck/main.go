// Command covercheck inventories Go production sources and checks their exact
// coverage blocks. Run scripts/check-coverage.sh from the module root.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

var exitProcess = os.Exit

func main() {
	if err := run(os.DirFS("."), os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "covercheck:", err)
		exitProcess(1)
	}
}

func run(root fs.FS, args []string, out io.Writer) error {
	flags := flag.NewFlagSet("covercheck", flag.ContinueOnError)
	packages := flags.String("packages", "", "module-root-relative go list JSON")
	overlay := flags.Bool("overlay", false, "emit the test-free overlay on stdout")
	expected := flags.String("expected", "", "production baseline")
	actual := flags.String("actual", "", "unit profile")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *packages == "" || (*overlay && (*actual != "" || *expected != "")) ||
		(!*overlay && (*actual == "" || *expected == "")) {
		return fmt.Errorf("use -packages FILE with -overlay or both -expected FILE -actual FILE")
	}
	list, err := fs.ReadFile(root, *packages)
	if err != nil {
		return err
	}
	files, tests, err := inventory(root, list)
	if err != nil {
		return err
	}
	if *overlay {
		return json.NewEncoder(out).Encode(map[string]any{"Replace": tests})
	}
	baseline, err := fs.ReadFile(root, *expected)
	if err != nil {
		return err
	}
	unit, err := fs.ReadFile(root, *actual)
	if err != nil {
		return err
	}
	return compare(files, baseline, unit)
}

type listedPackage struct {
	Dir, ImportPath string
	Module          struct {
		Dir, Path string
	}
	GoFiles, CgoFiles, TestGoFiles, XTestGoFiles []string
}

// inventory returns profile filenames mapped to whether they must have
// counters, and the absolute paths to hide from the baseline build.
func inventory(root fs.FS, list []byte) (map[string]bool, map[string]string, error) {
	files := make(map[string]bool)
	tests := make(map[string]string)
	pending := make(map[string]string)
	decoder := json.NewDecoder(bytes.NewReader(list))
	for {
		var pkg listedPackage
		err := decoder.Decode(&pkg)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		dir, err := filepath.Rel(pkg.Module.Dir, pkg.Dir)
		if err != nil || !filepath.IsLocal(dir) || pkg.Module.Path == "" ||
			pkg.ImportPath != filepath.ToSlash(filepath.Join(pkg.Module.Path, dir)) {
			return nil, nil, fmt.Errorf("invalid package %q in %q", pkg.ImportPath, pkg.Dir)
		}
		for _, name := range append(pkg.TestGoFiles, pkg.XTestGoFiles...) {
			tests[filepath.Join(pkg.Dir, name)] = ""
		}
		for _, name := range append(pkg.GoFiles, pkg.CgoFiles...) {
			path := filepath.ToSlash(filepath.Join(dir, name))
			if _, seen := pending[path]; seen || filepath.Base(name) != name {
				return nil, nil, fmt.Errorf("duplicate or invalid file %s", path)
			}
			pending[path] = pkg.ImportPath + "/" + name
		}
	}
	if len(pending) == 0 {
		return nil, nil, fmt.Errorf("no production Go files")
	}
	err := fs.WalkDir(root, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == ".git" && entry.IsDir() {
			return fs.SkipDir
		}
		if entry.Type()&fs.ModeSymlink != 0 || (entry.Name() == "go.mod" && path != "go.mod") {
			return fmt.Errorf("unsupported symlink or nested module at %s", path)
		}
		if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		name, ok := pending[path]
		if !ok {
			return fmt.Errorf("unlisted production source %s (check build constraints)", path)
		}
		source, err := fs.ReadFile(root, path)
		if err != nil {
			return err
		}
		tree, err := parser.ParseFile(token.NewFileSet(), path, source, 0)
		if err != nil {
			return err
		}
		// A declaration-only file may legitimately have no instrumented blocks.
		files[name] = false
		ast.Inspect(tree, func(n ast.Node) bool {
			if body, ok := n.(*ast.BlockStmt); ok && len(body.List) > 0 {
				files[name] = true
			}
			return !files[name]
		})
		delete(pending, path)
		return nil
	})
	if err == nil && len(pending) > 0 {
		err = fmt.Errorf("listed production sources missing: %v", pending)
	}
	return files, tests, err
}
