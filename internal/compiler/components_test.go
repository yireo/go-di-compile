package compiler

import (
	"reflect"
	"testing"
)

func TestParseComponentPathsAndEnabledModules(t *testing.T) {
	comps, ok := parseComponentPaths(`{"modules":[["Acme_A","/m/acme/a"],["Acme_B","/m/acme/b"],["Acme_C","/m/acme/c"]],` +
		`"libraries":["/v/magento/framework"],"setup":"/r/setup/src",` +
		`"statuses":[["Acme_B",0],["Acme_A",1],["Acme_X",1],["Acme_C",1]]}`)
	if !ok {
		t.Fatal("parse failed")
	}
	enabled := comps.EnabledModules()
	if len(enabled) != 2 || enabled[0].Name != "Acme_A" || enabled[1].Name != "Acme_C" {
		t.Fatalf("enabled = %+v", enabled)
	}
	// Indices count disabled modules too; only enabled ones are present.
	if got, want := comps.ModuleOrder(), map[string]int{"Acme_A": 1, "Acme_X": 2, "Acme_C": 3}; !reflect.DeepEqual(got, want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	if got, want := comps.ScanRoots(), []string{"/m/acme/a", "/m/acme/c", "/v/magento/framework", "/r/setup/src"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("roots = %v", got)
	}
}

func TestComponentExcludeMatcherMirrorsDiCompileCommand(t *testing.T) {
	comps := &ComponentPaths{
		Modules:   []NamedPath{{"Acme_A", "/r/vendor/acme/module-a"}, {"Acme_Off", "/r/vendor/acme/module-off"}},
		Libraries: []string{"/r/vendor/magento/framework"},
		Setup:     "/r/setup/src",
		Statuses:  []NamedStatus{{"Acme_A", 1}, {"Acme_Off", 0}},
	}
	match := comps.ExcludeMatcher()
	cases := map[string]bool{
		"/r/vendor/acme/module-a/Test/Unit/X.php":                 true,
		"/r/vendor/acme/module-a/tests/X.php":                     true,
		"/r/vendor/acme/module-a/Model/Test/X.php":                false, // only <module>/Test
		"/r/vendor/acme/module-off/Test/X.php":                    false, // disabled modules have no pattern
		"/r/vendor/magento/framework/App/Test/Unit/X.php":         true,
		"/r/vendor/magento/framework/App/Foo/Test/X.php":          false,
		"/r/setup/src/Magento/Setup/Test/Unit/X.php":              true,
		"/r/vendor/acme/module-a/Model/X.php":                     false,
		"/r/vendor/acme/module-a/TestFramework/Something/Foo.php": true, // PCRE prefix match, like PHP
	}
	for path, want := range cases {
		if got := match(path); got != want {
			t.Errorf("%s: excluded=%v, want %v", path, got, want)
		}
	}
}
