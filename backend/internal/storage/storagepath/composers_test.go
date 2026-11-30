package storagepath

import (
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// backendRoot is the backend module, from this package's directory.
const backendRoot = "../../.."

// composers are the files outside this package allowed to compose a path from
// a tenant, a collection and a key (ADR-0052). Every other reader and writer
// takes the path its row records: a new composer would read bytes no row
// records there.
var composers = map[string][]string{
	"storagepath.RowPath(": {
		// The one place a new object's path is chosen.
		"internal/api/data/v1/objecth/object_path.go",
	},
	"storagepath.ComposePath(": {
		// A replica's destination is its logical location (ADR-0050).
		"internal/worker/replication.go",
	},
	"storagepath.Compose(": {
		// The repositories refuse a key no path can hold before a row
		// claims it; the composed path is discarded.
		"internal/store/postgres/adapters/multipart.go",
		"internal/store/postgres/adapters/object.go",
		// The path lock and the purge's ownership check, removed by
		// ADR-0052's stage 4.
		"internal/store/postgres/objectpath/objectpath.go",
	},
}

func TestOnlyTheAllowedFilesComposeAPath(t *testing.T) {
	found := map[string][]string{}
	err := filepath.WalkDir(backendRoot, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && (d.Name() == "tests" || d.Name() == "testdata") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(backendRoot, path)
		if err != nil {
			return err
		}
		for call := range composers {
			if strings.Contains(string(src), call) {
				found[call] = append(found[call], filepath.ToSlash(rel))
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	for call, want := range composers {
		got := found[call]
		slices.Sort(got)
		if !slices.Equal(got, want) {
			t.Errorf("%s is called from %v, want only %v", call, got, want)
		}
	}
}
