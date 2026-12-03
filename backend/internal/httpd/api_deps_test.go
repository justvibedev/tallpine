package httpd

import (
	"reflect"
	"strings"
	"testing"
)

// APIDeps holds only embedded feature sub-structs (api_deps_<feature>.go), so
// a feature PR extends its own group; and no field name appears in two groups,
// because an ambiguous promoted name compiles until the first read of it.
func TestAPIDepsIsOnlyFeatureSubStructs(t *testing.T) {
	top := reflect.TypeFor[APIDeps]()
	seen := map[string]string{}
	for i := range top.NumField() {
		group := top.Field(i)
		if !group.Anonymous || group.Type.Kind() != reflect.Struct || !strings.HasSuffix(group.Name, "Deps") {
			t.Errorf("APIDeps.%s: add fields to a feature sub-struct (api_deps_<feature>.go), not to APIDeps", group.Name)
			continue
		}
		for j := range group.Type.NumField() {
			name := group.Type.Field(j).Name
			if prev, dup := seen[name]; dup {
				t.Errorf("field %s is in both %s and %s", name, prev, group.Name)
			}
			seen[name] = group.Name
		}
	}
	if len(seen) == 0 {
		t.Fatal("APIDeps has no fields")
	}
}
