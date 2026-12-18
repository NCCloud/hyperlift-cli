package deploy

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	ignore "github.com/sabhiram/go-gitignore"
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

type rule struct {
	prefix  string
	matcher *ignore.GitIgnore
}

func rules(root *os.Root, dir string) ([]rule, error) {
	var result []rule

	for _, file := range []string{".gitignore", ".hyperliftignore"} {
		name := path.Join(dir, file)

		info, err := root.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return nil, err
		}

		if !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return nil, fmt.Errorf("unsafe ignore file: %s", name)
		}

		raw, err := root.ReadFile(name)
		if err != nil {
			return nil, err
		}

		prefix := ""
		if dir != "." {
			prefix = dir + "/"
		}

		result = append(result, rule{prefix, ignore.CompileIgnoreLines(strings.Split(string(raw), "\n")...)})
	}

	return result, nil
}

func archive(dir string) ([]byte, []string, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = root.Close() }()

	var buf bytes.Buffer

	writer := zip.NewWriter(&buf)

	var (
		names    []string
		excludes []rule
		total    int64
	)

	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}

		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}

		skip := private(d.Name())

		for _, r := range excludes {
			if strings.HasPrefix(name, r.prefix) && r.matcher.MatchesPath(strings.TrimPrefix(name, r.prefix)) {
				skip = true
				break
			}
		}

		if skip {
			if d.IsDir() {
				return fs.SkipDir
			}

			return nil
		}

		if d.IsDir() {
			extra, err := rules(root, name)
			if err != nil {
				return err
			}

			excludes = append(excludes, extra...)

			return nil
		}

		if !d.Type().IsRegular() {
			return nil
		}

		if len(names) >= maxFiles || len(name) > 1024 || strings.Contains(name, "\\") {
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

		hdr := &zip.FileHeader{Name: name, Method: zip.Deflate}
		hdr.SetMode(info.Mode().Perm())

		entry, err := writer.CreateHeader(hdr)
		if err != nil {
			return err
		}

		n, err := io.Copy(entry, io.LimitReader(file, info.Size()+1))
		if err != nil {
			return err
		}

		if n != info.Size() {
			return fmt.Errorf("source changed while reading %q", name)
		}

		total += n

		names = append(names, name)

		if buf.Len() > maxArchive {
			return errors.New("archive exceeds 32 MiB")
		}

		return nil
	})
	if err != nil {
		return nil, nil, err
	}

	if err = writer.Close(); err != nil {
		return nil, nil, err
	}

	if len(names) == 0 {
		return nil, nil, errors.New("no files to deploy")
	}

	if buf.Len() > maxArchive {
		return nil, nil, errors.New("archive exceeds 32 MiB")
	}

	return buf.Bytes(), names, nil
}
