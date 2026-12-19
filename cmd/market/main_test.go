package main

import (
	"os"
	"testing"
)

func TestMainEntry(t *testing.T) {
	old, argv := exit, os.Args
	t.Cleanup(func() { exit, os.Args = old, argv })
	for _, tc := range []struct {
		cmd  string
		code int
	}{{"version", 0}, {"bad", 2}} {
		code := -1
		exit = func(n int) { code = n }
		os.Args = []string{"market", tc.cmd}
		main()
		if code != tc.code {
			t.Fatalf("%s exit %d", tc.cmd, code)
		}
	}
}
