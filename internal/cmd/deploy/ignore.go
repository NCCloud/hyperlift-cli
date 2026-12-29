package deploy

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

var braces = strings.NewReplacer("\\{", "\\{", "\\}", "\\}", "{", "\\{", "}", "\\}")

type rule struct {
	prefix, pattern            string
	baseOnly, dirOnly, include bool
}

// Apply the last matching rule separately for each ignore file type.
// Neither file can opt a path back in if the other excludes it.
type rules [2][]rule

func (r rules) ignored(name string, dir bool) bool {
	for _, patterns := range r {
		for i := len(patterns) - 1; i >= 0; i-- {
			p := patterns[i]
			if p.dirOnly && !dir {
				continue
			}

			candidate := strings.TrimPrefix(name, p.prefix)
			if p.baseOnly {
				candidate = path.Base(name)
			}

			if doublestar.MatchUnvalidated(p.pattern, candidate) {
				if !p.include {
					return true
				}

				break
			}
		}
	}

	return false
}

func (r rules) load(root *os.Root, dir string) (rules, error) {
	prefix := ""
	if dir != "." {
		prefix = dir + "/"
	}

	for index, file := range []string{".gitignore", ".hyperliftignore"} {
		name := path.Join(dir, file)

		info, err := root.Lstat(name)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}

		if err != nil {
			return rules{}, err
		}

		if !info.Mode().IsRegular() || info.Size() > 1<<20 {
			return rules{}, fmt.Errorf("unsafe ignore file: %s", name)
		}

		raw, err := root.ReadFile(name)
		if err != nil {
			return rules{}, err
		}

		for _, line := range strings.Split(strings.TrimPrefix(string(raw), "\uFEFF"), "\n") {
			line = strings.TrimSuffix(line, "\r")
			for strings.HasSuffix(line, " ") && !strings.HasSuffix(line, "\\ ") {
				line = strings.TrimSuffix(line, " ")
			}

			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}

			pattern, include := strings.CutPrefix(line, "!")
			pattern, dirOnly := strings.CutSuffix(pattern, "/")
			baseOnly := !strings.Contains(pattern, "/")

			pattern = strings.TrimPrefix(pattern, "/")
			if pattern == "" {
				continue
			}

			// Git treats braces literally and trailing /** matches only descendants.
			pattern = braces.Replace(pattern)
			if strings.HasSuffix(pattern, "/**") {
				pattern += "/*"
			}

			if !doublestar.ValidatePattern(pattern) {
				return rules{}, fmt.Errorf("invalid ignore pattern in %s", name)
			}

			r[index] = append(r[index], rule{prefix, pattern, baseOnly, dirOnly, include})
		}
	}

	return r, nil
}
