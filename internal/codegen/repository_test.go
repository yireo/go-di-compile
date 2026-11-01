package codegen

import "testing"

func TestRepositoryIsEnabled(t *testing.T) {
	if RepositoryIsEnabled() {
		t.Fatal("repository codegen must be disabled")
	}
}
