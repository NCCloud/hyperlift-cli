package deploy

import (
	"archive/zip"
	"bytes"
	"io"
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

	src, err := scan(dir)
	if err != nil {
		t.Fatal(err)
	}

	files := src.paths()

	raw, err := src.archive(nil)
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
	if _, err := scan(dir); err == nil {
		t.Fatal("empty archive accepted")
	}

	name := filepath.Join(dir, "large")
	if err := os.WriteFile(name, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	if err := os.Truncate(name, maxSource+1); err != nil {
		t.Fatal(err)
	}

	if _, err := scan(dir); err == nil {
		t.Fatal("oversized file accepted")
	}
}

func TestSnapshotUploadsOnlyRequestedContent(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{"Dockerfile": "FROM scratch", "a": "original", "b": "original"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	src, err := scan(dir)
	if err != nil {
		t.Fatal(err)
	}

	digest := src.files[1].SHA256
	if digest != src.files[2].SHA256 || len(src.content) != 2 {
		t.Fatal("duplicate content")
	}

	if err := os.WriteFile(filepath.Join(dir, "a"), []byte("edited"), 0o600); err != nil {
		t.Fatal(err)
	}

	raw, err := src.archive([]string{digest})
	if err != nil {
		t.Fatal(err)
	}

	reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil || len(reader.File) != 1 || reader.File[0].Name != digest {
		t.Fatal("expected only the requested digest")
	}

	f, err := reader.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(f)
	if err != nil || string(data) != "original" {
		t.Fatal("uploaded data changed after scan")
	}

	for _, invalid := range [][]string{{"unlisted"}, {digest, digest}} {
		if _, err := src.archive(invalid); err == nil {
			t.Error("accepted invalid digest request")
		}
	}
}

func TestNestedIgnoreRules(t *testing.T) {
	dir := t.TempDir()
	for name, body := range map[string]string{
		".gitignore":            "*.private\r\n/root-only\ncache/\nlocal-?.json\n**/tokens/[ab].txt\n\\!secret\n!.env\n",
		".hyperliftignore":      "!local-?.json\nrestricted/*\n",
		"src/.gitignore":        "!public.private\n/private.txt\n",
		"restricted/.gitignore": "!hidden\n",
		"root-only":             "secret", "src/root-only": "ok", "src/private.txt": "secret",
		"src/deep/private.txt": "ok", "src/public.private": "ok", "src/other.private": "secret",
		"local-x.json": "secret", "tokens/a.txt": "secret", "src/tokens/b.txt": "secret",
		"src/tokens/c.txt": "ok", "!secret": "secret", ".env": "secret", "restricted/hidden": "secret",
		"src/cache": "ok", "cache/.gitignore": "!hidden\n", "cache/hidden": "secret",
	} {
		file := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}

		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	src, err := scan(dir)
	if err != nil {
		t.Fatal(err)
	}

	want := []string{".gitignore", ".hyperliftignore", "src/.gitignore", "src/cache", "src/deep/private.txt", "src/public.private", "src/root-only", "src/tokens/c.txt"}
	if !slices.Equal(src.paths(), want) {
		t.Fatalf("included: %v", src.paths())
	}

	// Neither upload mode may include ignored content, even by digest.
	for _, data := range src.content {
		if string(data) == "secret" {
			t.Fatal("ignored bytes retained for upload")
		}
	}
}
