package till

import (
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Check production imports only. Integration tests assemble real adapters.
func TestLayers(t *testing.T) {
	const prefix = "github.com/luminyra/till/internal/"
	for _, layer := range []string{"domain", "application", "port", "adapter", "wire"} {
		err := filepath.WalkDir(filepath.Join("..", layer), func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				return err
			}
			for _, imp := range f.Imports {
				name, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					return err
				}
				dep, ok := strings.CutPrefix(name, prefix)
				if !ok {
					continue
				}
				target, _, _ := strings.Cut(dep, "/")
				if target == "domain" || target == layer || dep == layer {
					continue
				}
				if (layer == "port" || layer == "adapter") && target == "wire" {
					continue
				}
				if (layer == "port" || layer == "adapter" || layer == "wire") && target == "application" {
					continue
				}
				t.Errorf("%s imports %s", path, name)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}
