package main

import (
	"bytes"
	"io"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"
)

const (
	list = `{"Dir":"src/cli","ImportPath":"m/cli","Module":{"Dir":"src","Path":"m"},
	  "GoFiles":["main.go"],"TestGoFiles":["main_test.go"],"XTestGoFiles":["external_test.go"]}
	  {"Dir":"src","ImportPath":"m","Module":{"Dir":"src","Path":"m"},"GoFiles":["types.go"]}`
	header = "mode: atomic\n"
	first  = "m/cli/main.go:1.1,1.5 9999 "
	second = "m/cli/main.go:2.1,2.3 1 "
	zero   = header + first + "0\n" + second + "0\n"
	hit    = header + first + "1\n" + second + "3\n"
)

func sample() fstest.MapFS {
	return fstest.MapFS{
		".git/objects/irrelevant.go": {},
		"types.go":                   {Data: []byte("package m; type V int")},
		"cli/main.go":                {Data: []byte("package main; func main(){ println(1) }")},
		"cli/main_test.go":           {},
		"cli/external_test.go":       {},
		"packages":                   {Data: []byte(list)},
		"baseline":                   {Data: []byte(zero)},
		"actual":                     {Data: []byte(hit)},
	}
}

func TestCommand(t *testing.T) {
	for _, tc := range []struct {
		args string
		ok   bool
	}{
		{"-bad", false},
		{"-packages packages", false},
		{"-packages missing -overlay", false},
		{"-packages baseline -overlay", false},
		{"-packages packages -expected missing -actual actual", false},
		{"-packages packages -expected baseline -actual missing", false},
		{"-packages packages -expected baseline -actual actual", true},
		{"-packages packages -overlay", true},
	} {
		var out bytes.Buffer
		err := run(sample(), strings.Fields(tc.args), &out)
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.args, err)
		}
		if tc.ok && strings.HasSuffix(tc.args, "-overlay") &&
			(!strings.Contains(out.String(), "main_test.go") || !strings.Contains(out.String(), "external_test.go")) {
			t.Errorf("incomplete overlay: %s", out.String())
		}
	}
}

func TestMainExit(t *testing.T) {
	args, exit := os.Args, exitProcess
	t.Cleanup(func() { os.Args, exitProcess = args, exit })
	os.Args = []string{"covercheck"}
	var code int
	exitProcess = func(c int) { code = c }
	main()
	if code != 1 {
		t.Fatalf("exit code = %d", code)
	}
}

type unreadableFS struct{ fstest.MapFS }

func (unreadableFS) ReadFile(string) ([]byte, error) { return nil, fs.ErrPermission }

type unwalkableFS struct{ fstest.MapFS }

func (unwalkableFS) ReadDir(string) ([]fs.DirEntry, error) { return nil, fs.ErrPermission }

func TestInventory(t *testing.T) {
	files, _, err := inventory(sample(), []byte(list))
	if err != nil || len(files) != 2 || files["m/types.go"] || !files["m/cli/main.go"] {
		t.Fatalf("unexpected inventory %v: %v", files, err)
	}
	for _, data := range []string{
		"", "{", "{}", list + list,
		strings.Replace(list, "m/cli", "m/missing", 1),
		strings.Replace(list, "types.go", "types.go\",\"missing.go", 1),
	} {
		if _, _, err := inventory(sample(), []byte(data)); err == nil {
			t.Errorf("accepted %s", data)
		}
	}
	for path, content := range map[string]string{
		"sub/go.mod": "module other", "cmd/foo.go": "package main", "cli/main.go": "invalid",
	} {
		tree := sample()
		tree[path] = &fstest.MapFile{Data: []byte(content)}
		if _, _, err := inventory(tree, []byte(list)); err == nil {
			t.Errorf("accepted %s", path)
		}
	}
	for _, tree := range []fs.FS{unwalkableFS{sample()}, unreadableFS{sample()}} {
		if _, _, err := inventory(tree, []byte(list)); err == nil {
			t.Error("accepted unreadable inventory")
		}
	}
}

func TestCounters(t *testing.T) {
	const emptyCase = "m/cli/main.go:68.16,68.16 0 "
	if err := compare(map[string]bool{"m/cli/main.go": true}, []byte(zero+emptyCase+"0\n"), []byte(hit+emptyCase+"31\n")); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string][2]string{
		"zero length statement":      {zero, hit + "m/cli/main.go:1.5,1.5 1 1\n"},
		"bad baseline":               {"invalid", hit},
		"wrong mode":                 {zero, strings.Replace(hit, "atomic", "set", 1)},
		"no blocks":                  {zero, header},
		"truncated":                  {zero, hit + "bad"},
		"unknown file":               {zero, hit + "x.go:1.1,1.9 1 1\n"},
		"duplicate":                  {zero, hit + first + "1\n"},
		"overflow":                   {zero, hit + second + "99999999999999999999\n"},
		"bad positions":              {zero, hit + "m/cli/main.go:1.5,1.1 1 1\n"},
		"oversized line":             {zero, hit + strings.Repeat("a", 70000)},
		"rounded 100%":               {zero, header + first + "1\n" + second + "0\n"},
		"missing block":              {zero, header + first + "1\n"},
		"bad baseline count":         {hit, hit},
		"wrong number of statements": {zero, strings.Replace(hit, "9999", "9998", 1)},
		"wrong coordinates":          {zero, strings.Replace(hit, "1.5", "1.6", 1)},
	} {
		t.Run(name, func(t *testing.T) {
			if err := compare(map[string]bool{"m/cli/main.go": true}, []byte(tc[0]), []byte(tc[1])); err == nil {
				t.Fatal("accepted incorrect coverage")
			}
		})
	}
	if err := compare(map[string]bool{"m/cli/main.go": true, "m/check/main.go": true}, []byte(zero), []byte(hit)); err == nil {
		t.Fatal("accepted a missing production package")
	}
	if err := run(sample(), strings.Fields("-packages packages -expected baseline -actual actual"), io.Discard); err != nil {
		t.Fatal(err)
	}
}

func FuzzCoverageProfile(f *testing.F) {
	f.Add([]byte(hit))
	f.Add([]byte(header))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 1<<20 {
			t.Skip()
		}
		files := map[string]bool{"m/cli/main.go": true}
		if blocks, err := parseProfile(data, files); err == nil && len(blocks) == 0 {
			t.Fatal("accepted empty profile")
		}
	})
}
