package pathx

import (
	"errors"
	"testing"
)

// The union of the cases the gitworktree and scratch adapters checked before
// they shared this rule, plus NUL. Blank values are rejected (the stricter,
// scratch rule).
func TestValidateComponent(t *testing.T) {
	cases := []struct {
		value string
		want  error
	}{
		{"", ErrEmptyComponent},
		{"   ", ErrEmptyComponent},
		{"\t\n", ErrEmptyComponent},
		{".", ErrUnsafeComponent},
		{"..", ErrUnsafeComponent},
		{"../other", ErrUnsafeComponent},
		{"a/b", ErrUnsafeComponent},
		{"/abs", ErrUnsafeComponent},
		{`evil\sess`, ErrUnsafeComponent},
		{"nul\x00byte", ErrUnsafeComponent},
		{"\x00", ErrUnsafeComponent},
		{"sess-1", nil},
		{"proj_2.x", nil},
		{"...", nil},
		{".hidden", nil},
		{"ünïcode", nil},
		{" padded ", nil},
	}
	for _, tc := range cases {
		if err := ValidateComponent(tc.value); !errors.Is(err, tc.want) || (tc.want == nil && err != nil) {
			t.Errorf("ValidateComponent(%q) = %v, want %v", tc.value, err, tc.want)
		}
	}
}
