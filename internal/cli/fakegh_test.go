package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// installFakeGH compiles a minimal gh replacement into dir and prepends dir
// to PATH. A #!/bin/sh script cannot stand in for gh on windows, where PATH
// lookup only executes binaries; a compiled helper works on every OS the
// test matrix covers. When the RAMPART_FAKE_GH_LOG environment variable is
// set, the helper appends each invocation containing --method to that file,
// so tests can assert that no write reached the API.
func installFakeGH(t *testing.T, dir string, logPath string) {
	t.Helper()

	const src = `package main

import (
	"fmt"
	"os"
	"strings"
)

func main() {
	if log := os.Getenv("RAMPART_FAKE_GH_LOG"); log != "" {
		for _, a := range os.Args[1:] {
			if a == "--method" {
				f, err := os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
				if err != nil {
					os.Exit(1)
				}
				fmt.Fprintf(f, "gh %s\n", strings.Join(os.Args[1:], " "))
				_ = f.Close()
				break
			}
		}
	}
	fmt.Print("[]")
}
`
	srcPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(srcPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(dir, "gh")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	out, err := exec.Command("go", "build", "-o", exe, srcPath).CombinedOutput()
	if err != nil {
		t.Fatalf("building fake gh: %v: %s", err, out)
	}
	if logPath != "" {
		t.Setenv("RAMPART_FAKE_GH_LOG", logPath)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}
