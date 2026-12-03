package pathx

import (
	"errors"
	"strings"
)

// Errors ValidateComponent returns. Callers wrap them in their own sentinel and
// wording; match with errors.Is.
var (
	ErrEmptyComponent  = errors.New("is required")
	ErrUnsafeComponent = errors.New("must not contain path separators or traversal components")
)

// ValidateComponent checks that value is safe to use as one path element under
// a managed root. filepath.Join cleans `..` before any containment check runs,
// so an id of "../other" could resolve back inside the root while breaking
// per-project isolation; reject it at the source. Blank (empty or whitespace
// only), ".", "..", any '/' or '\\', and NUL are rejected.
func ValidateComponent(value string) error {
	if strings.TrimSpace(value) == "" {
		return ErrEmptyComponent
	}
	if strings.ContainsAny(value, "/\\\x00") || value == "." || value == ".." {
		return ErrUnsafeComponent
	}
	return nil
}
