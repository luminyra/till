package migrations_test

import (
	"testing"

	"github.com/luminyra/cask"
	"github.com/luminyra/till/internal/adapter/persistence/migrations"
)

// TestReleased fails when a migration changed that was released: deployed
// databases refuse it. Add those of a release here.
func TestReleased(t *testing.T) {
	released := []struct{ name, checksum string }{
		{"0001_init.sql", "a87a10688125501aab46487acf6eb5a453c54537704812147223be7dca42ea74"},
		{"0002_rules.sql", "226557586817ba9ae5e8ffece20dc318ff3d17872450d8b6d9eaa586afeff859"},
	}
	files, err := cask.Migrations(migrations.FS)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) < len(released) {
		t.Fatalf("%d migrations of the %d released", len(files), len(released))
	}
	for i, want := range released {
		if got := files[i]; got.Name != want.name || got.Checksum != want.checksum {
			t.Errorf("%s with the checksum %s was released as %s with %s: put the change in a new file", got.Name, got.Checksum, want.name, want.checksum)
		}
	}
}
