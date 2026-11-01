package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yireo/go-di-compile/internal/dixml"
)

func setupOverridesFindArg(args []dixml.Argument, kind dixml.ArgumentKind, name string) *dixml.Argument {
	for i := range args {
		if args[i].Kind == kind && args[i].Name == name {
			return &args[i]
		}
	}
	return nil
}

func setupOverridesStringValues(t *testing.T, items []dixml.Argument) []string {
	t.Helper()
	out := []string{}
	for _, item := range items {
		if item.Kind != dixml.ArgString {
			t.Fatalf("expected string pattern, got %+v", item)
		}
		out = append(out, item.Value)
	}
	return out
}

func setupOverridesAnyContains(values []string, needle string) bool {
	for _, v := range values {
		if strings.Contains(v, needle) {
			return true
		}
	}
	return false
}

func TestSetupRuntimeOverridesWriteExpectedSetupArguments(t *testing.T) {
	root := t.TempDir()

	for _, dir := range []string{
		"vendor/magento/framework",
		"vendor/magento/framework-amqp",
		"vendor/acme/module-a",
		"app/code/Acme/ModuleB",
	} {
		if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	modulePaths := []string{
		filepath.Join(root, "vendor/acme/module-a"),
		filepath.Join(root, "app/code/Acme/ModuleB"),
	}

	diConfig := dixml.NewDiConfig()
	applySetupDiCompileRuntimeOverrides(diConfig, root, modulePaths, "php")

	scanner, ok := diConfig.TypeConfigs["Magento\\Setup\\Module\\Di\\Code\\Reader\\ClassesScanner"]
	if !ok {
		t.Fatal("classes scanner type config")
	}
	excludePatterns := setupOverridesFindArg(scanner.Arguments, dixml.ArgArray, "excludePatterns")
	if excludePatterns == nil {
		t.Fatal("excludePatterns argument")
	}
	groups := map[string][]dixml.Argument{}
	for _, item := range excludePatterns.Items {
		if item.Kind != dixml.ArgArray {
			t.Fatalf("expected grouped array item, got %+v", item)
		}
		groups[item.Name] = item.Items
	}

	application, ok := groups["application"]
	if !ok {
		t.Fatal("application exclude patterns")
	}
	applicationValues := setupOverridesStringValues(t, application)
	if !setupOverridesAnyContains(applicationValues, "module-a") {
		t.Errorf("application patterns missing module-a: %v", applicationValues)
	}
	if !setupOverridesAnyContains(applicationValues, "ModuleB") {
		t.Errorf("application patterns missing ModuleB: %v", applicationValues)
	}

	framework, ok := groups["framework"]
	if !ok {
		t.Fatal("framework exclude patterns")
	}
	frameworkValues := setupOverridesStringValues(t, framework)
	if !setupOverridesAnyContains(frameworkValues, "framework\\-amqp") {
		t.Errorf("framework patterns missing framework\\-amqp: %v", frameworkValues)
	}

	setup, ok := groups["setup"]
	if !ok {
		t.Fatal("setup exclude patterns")
	}
	setupValues := setupOverridesStringValues(t, setup)
	if !setupOverridesAnyContains(setupValues, "/setup") {
		t.Errorf("setup patterns missing /setup: %v", setupValues)
	}

	modificationChain, ok := diConfig.TypeConfigs["Magento\\Setup\\Module\\Di\\Compiler\\Config\\ModificationChain"]
	if !ok {
		t.Fatal("modification chain type config")
	}
	modificationsList := setupOverridesFindArg(modificationChain.Arguments, dixml.ArgArray, "modificationsList")
	if modificationsList == nil {
		t.Fatal("modificationsList argument")
	}
	if len(modificationsList.Items) != 4 {
		t.Errorf("expected 4 modifications, got %d", len(modificationsList.Items))
	}

	pluginList, ok := diConfig.TypeConfigs["Magento\\Setup\\Module\\Di\\Code\\Generator\\PluginList"]
	if !ok {
		t.Fatal("setup plugin list config")
	}
	cacheArg := setupOverridesFindArg(pluginList.Arguments, dixml.ArgObject, "cache")
	if cacheArg == nil {
		t.Fatal("cache object argument")
	}
	if cacheArg.Value != "Magento\\Framework\\App\\Interception\\Cache\\CompiledConfig" {
		t.Errorf("unexpected cache arg %q", cacheArg.Value)
	}
}

func TestSetupPathHelpersMirrorRustPath(t *testing.T) {
	if p, ok := setupPathParent("/a/b/c/"); !ok || p != "/a/b" {
		t.Errorf("parent = %q %v", p, ok)
	}
	if p, ok := setupPathParent("/a"); !ok || p != "/" {
		t.Errorf("parent = %q %v", p, ok)
	}
	if _, ok := setupPathParent("/"); ok {
		t.Error("parent of / should be None")
	}
	if n, ok := setupPathFileName("/a/b/"); !ok || n != "b" {
		t.Errorf("file_name = %q %v", n, ok)
	}
	if !setupPathStartsWith("/x/setup/foo", "/x/setup") || setupPathStartsWith("/x/setupfoo", "/x/setup") {
		t.Error("starts_with mismatch")
	}
	if got := regexQuoteForHash("/a.b-c#d"); got != "/a\\.b\\-c\\#d" {
		t.Errorf("regex quote = %q", got)
	}
}
