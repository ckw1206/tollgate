package rbac

import (
	"slices"
	"testing"
)

// The complete list of what each non-admin role may do. A permission that leaks
// into one of them must fail here.
func TestRoles(t *testing.T) {
	viewer := []Permission{ModelsRead, KeysReadOwn, GroupsReadOwn, SpendReadOwn}
	for role, want := range map[string][]Permission{
		"viewer": viewer,
		"member": append(slices.Clone(viewer), KeysWriteOwn, PlaygroundUse),
		"nobody": nil,
	} {
		for _, p := range Permissions("admin") {
			if got := Has(role, p); got != slices.Contains(want, p) {
				t.Errorf("%s has %s = %v", role, p, got)
			}
		}
		for _, p := range want {
			if !Has("admin", p) {
				t.Errorf("admin lacks %s, which %s has", p, role)
			}
		}
	}
	if got := RolesWith(KeysWriteOwn); !slices.Equal(got, []string{"admin", "member"}) {
		t.Errorf("RolesWith(KeysWriteOwn) = %v", got)
	}
}
