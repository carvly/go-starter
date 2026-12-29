package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// 中文、带空格的路径要原样复制：仓库用 git 默认的 core.quotePath=true，不受本机配置影响。
func TestCopyWorktreeCopiesNonASCIIAndSpacedPaths(t *testing.T) {
	root := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "core.quotePath", "true"}} {
		if out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	files := map[string]string{"docs/说明.md": "a\n", "docs/my notes.md": "b\n"}
	writeFiles(t, root, files)
	destination := t.TempDir()
	if err := copyWorktree(root, destination); err != nil {
		t.Fatal(err)
	}
	for name, want := range files {
		got, err := os.ReadFile(filepath.Join(destination, filepath.FromSlash(name)))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v; want %q", name, got, err, want)
		}
	}
}

func TestCopyWorktreePreservesExecutableMode(t *testing.T) {
	source := filepath.Join("..", "..", "scripts", "check-module-removal.sh")
	want, err := os.Stat(source)
	if err != nil {
		t.Fatal(err)
	}
	destination := t.TempDir()
	if out, err := exec.Command("git", "-C", "../..", "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	if err := copyWorktree("../..", destination); err != nil {
		t.Fatal(err)
	}
	got, err := os.Stat(filepath.Join(destination, "scripts", "check-module-removal.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if got.Mode().Perm() != want.Mode().Perm() {
		t.Fatalf("mode = %v, want %v", got.Mode().Perm(), want.Mode().Perm())
	}
}
