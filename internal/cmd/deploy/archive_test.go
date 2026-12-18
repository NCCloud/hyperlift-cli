package deploy

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestArchiveExcludesPrivateAndIgnoredFiles(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		"app/main.go": "package main", ".git/config": "private", ".env": "private", ".env.local": "private",
		".ssh/config": "private", "node_modules/test": "dep", "app/.gitignore": "ignored.yml\n", "app/ignored.yml": "ignored",
		"secrets/private.key": "private", ".gitignore": "cache/\n", "cache/file": "ignored",
		".hyperliftignore": "**/*.log\n!.env\n", "app/build.log": "ignored", "Dockerfile": "FROM scratch",
	} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	if err := os.Symlink(".env", filepath.Join(dir, "alias")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	raw, files, err := archive(dir)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{".gitignore", ".hyperliftignore", "Dockerfile", "app/.gitignore", "app/main.go"}
	if !slices.Equal(files, want) {
		t.Fatalf("included: %v", files)
	}

	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(reader.File) != len(files) {
		t.Fatalf("bad ZIP: %v", err)
	}

	for i, f := range reader.File {
		if f.Name != files[i] {
			t.Fatal(f.Name)
		}
	}
}

func TestArchiveRejectsEmptyOrOversized(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := archive(dir); err == nil {
		t.Fatal("empty archive accepted")
	}

	name := filepath.Join(dir, "large")
	if err := os.WriteFile(name, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Truncate(name, maxSource+1); err != nil {
		t.Fatal(err)
	}

	if _, _, err := archive(dir); err == nil {
		t.Fatal("oversized file accepted")
	}
}
