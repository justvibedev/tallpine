package archtest

import (
	"os"
	"regexp"
	"testing"
)

// sunsetLine is a "// Sunset:" comment naming a date or a condition.
var sunsetLine = regexp.MustCompile(`(?m)^// Sunset: (\d{4}-\d{2}-\d{2}\b|when \S).*$`)

// sunsetShims are the compatibility shims of decision n10 of the B883 plan,
// relative to this package. Each must say when it can go; removal is a later
// item. A new shim joins this list with its own Sunset line.
var sunsetShims = []string{
	"../migratevo/doc.go",
	"../mobilebridge/legacy.go",
	"../mobilebridge/legacy_seal.go",
	"../httpd/lan_device_auth.go",
	"../storage/sqlite/migrate_history_repairs.go",
	"../storage/sqlite/migrate_history_repairs_inventory.go",
	"../storage/sqlite/migrate_history_repairs_chat.go",
	"../adapters/chatdriver/acp/legacy.go",
	"../../../frontend/src/main/legacy-tmux-cleanup.ts",
}

func TestCompatibilityShimsCarrySunset(t *testing.T) {
	for _, path := range sunsetShims {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Errorf("%s: %v", path, err)
			continue
		}
		if !sunsetLine.Match(data) {
			t.Errorf("%s has no `// Sunset: <YYYY-MM-DD>` or `// Sunset: when ...` line", path)
		}
	}
}
