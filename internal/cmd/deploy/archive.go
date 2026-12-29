package deploy

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"
	"unicode/utf8"

	"github.com/nccloud/hyperlift-cli/internal/client"
)

const (
	maxArchive = 32 << 20
	maxSource  = 128 << 20
	maxFiles   = 10000
)

func private(name string) bool {
	name = strings.ToLower(name)
	switch name {
	case ".envrc", ".git", ".hg", ".svn", ".ssh", ".gnupg", ".aws", ".kube", ".docker", ".venv", "venv", "node_modules", ".hyperlift", ".ds_store", ".npmrc", ".pypirc", ".netrc", "id_rsa", "id_ed25519", "credentials.json", "service-account.json":
		return true
	}

	return name == ".env" || strings.HasPrefix(name, ".env.") || strings.HasSuffix(name, ".pem") || strings.HasSuffix(name, ".key") || strings.HasSuffix(name, ".p12")
}

// Keep a bounded, immutable copy of the exact bytes that were hashed.
type project struct {
	files   []client.SourceFile
	content map[string][]byte
}

func scan(dir string) (*project, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	src := &project{content: make(map[string][]byte)}

	var total int64

	byDir := make(map[string]rules)

	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}

		parent := byDir[path.Dir(name)]
		if private(d.Name()) || parent.ignored(name, d.IsDir()) {
			if d.IsDir() {
				return fs.SkipDir
			}

			return nil
		}

		if d.IsDir() {
			extra, err := parent.load(root, name)
			if err != nil {
				return err
			}

			byDir[name] = extra

			return nil
		}

		if !d.Type().IsRegular() {
			return nil
		}

		if !utf8.ValidString(name) || len(src.files) >= maxFiles || len(name) > 1024 || strings.Contains(name, "\\") {
			return fmt.Errorf("unsupported file count or name at %q", name)
		}

		file, err := root.Open(name)
		if err != nil {
			return err
		}

		defer func() { _ = file.Close() }()

		info, err := file.Stat()
		if err != nil {
			return err
		}

		if !info.Mode().IsRegular() || info.Size() > maxSource-total {
			return errors.New("source must contain regular files totaling at most 128 MiB")
		}

		data, err := io.ReadAll(io.LimitReader(file, info.Size()+1))
		if err != nil {
			return err
		}

		if int64(len(data)) != info.Size() {
			return fmt.Errorf("source changed while reading %q", name)
		}

		total += info.Size()
		sum := sha256.Sum256(data)
		digest := hex.EncodeToString(sum[:])
		src.files = append(src.files, client.SourceFile{Path: name, Size: info.Size(), SHA256: digest, Executable: info.Mode()&0o111 != 0})
		src.content[digest] = data

		return nil
	})
	if err != nil {
		return nil, err
	}

	if len(src.files) == 0 {
		return nil, errors.New("no files to deploy")
	}

	return src, nil
}

func (src *project) paths() []string {
	names := make([]string, 0, len(src.files))
	for _, f := range src.files {
		names = append(names, f.Path)
	}

	return names
}

// A full upload uses project paths. Incremental uploads use one entry per requested digest.
func (src *project) archive(missing []string) ([]byte, error) {
	entries := src.files

	if missing != nil {
		entries = make([]client.SourceFile, 0, len(missing))

		seen := make(map[string]bool)
		for _, digest := range missing {
			if _, exists := src.content[digest]; !exists || seen[digest] {
				return nil, errors.New("invalid file request in snapshot")
			}

			seen[digest] = true
			entries = append(entries, client.SourceFile{Path: digest, SHA256: digest})
		}
	}

	var buf bytes.Buffer

	writer := zip.NewWriter(&buf)

	for _, f := range entries {
		hdr := &zip.FileHeader{Name: f.Path, Method: zip.Deflate}
		hdr.SetMode(0o644)

		if f.Executable {
			hdr.SetMode(0o755)
		}

		entry, err := writer.CreateHeader(hdr)
		if err != nil {
			return nil, err
		}

		if _, err = entry.Write(src.content[f.SHA256]); err != nil {
			return nil, err
		}

		if buf.Len() > maxArchive {
			return nil, errors.New("archive exceeds 32 MiB")
		}
	}

	if err := writer.Close(); err != nil {
		return nil, err
	}

	if buf.Len() > maxArchive {
		return nil, errors.New("archive exceeds 32 MiB")
	}

	return buf.Bytes(), nil
}
