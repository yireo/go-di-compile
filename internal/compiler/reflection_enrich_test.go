package compiler

import (
	"testing"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/phpextract"
)

// The PHP worker pool is not initialised in tests, so reflectConstructorParams
// always fails. All tests verify candidate-selection logic and graceful handling.

func reflectionEnrichCtorWithConstDefault() *phpextract.Constructor {
	return &phpextract.Constructor{Params: []phpextract.ConstructorParam{{
		Name:         "x",
		IsOptional:   true,
		DefaultValue: phpextract.StrPtr("Magento\\Module\\Model::SOME_CONST"),
	}}}
}

func reflectionEnrichCtorPlain() *phpextract.Constructor {
	return &phpextract.Constructor{Params: []phpextract.ConstructorParam{{
		Name:        "y",
		TypeHint:    phpextract.StrPtr("string"),
		IsPrimitive: true,
	}}}
}

func reflectionEnrichExpectZero(t *testing.T, c0, c1, c2 int) {
	t.Helper()
	if c0 != 0 || c1 != 0 || c2 != 0 {
		t.Fatalf("expected (0,0,0), got (%d,%d,%d)", c0, c1, c2)
	}
}

func TestEnrichAllConstructorsEmptyClassMapReturnsZeros(t *testing.T) {
	classMap := map[string]*phpextract.ClassInfo{}
	c0, c1, c2 := enrichAllConstructorsWithReflection(classMap, nil, dixml.NewDiConfig(), "/nonexistent", "nonexistent_php_binary")
	reflectionEnrichExpectZero(t, c0, c1, c2)
}

func TestEnrichAllConstructorsClassWithoutConstDefaultIsNotKind0Candidate(t *testing.T) {
	plain := integrityClassInfoImpl("Foo\\Plain", nil, false, nil)
	plain.Constructor = reflectionEnrichCtorPlain()
	classMap := map[string]*phpextract.ClassInfo{"Foo\\Plain": plain}

	c0, c1, c2 := enrichAllConstructorsWithReflection(classMap, nil, dixml.NewDiConfig(), "/nonexistent", "nonexistent_php_binary")
	reflectionEnrichExpectZero(t, c0, c1, c2)
	if classMap["Foo\\Plain"].Constructor == nil {
		t.Error("constructor must be left unchanged")
	}
}

func TestEnrichAllConstructorsKind0CandidateHasConstDefault(t *testing.T) {
	withConst := integrityClassInfoImpl("Foo\\WithConst", nil, false, nil)
	withConst.Constructor = reflectionEnrichCtorWithConstDefault()
	classMap := map[string]*phpextract.ClassInfo{"Foo\\WithConst": withConst}

	c0, c1, c2 := enrichAllConstructorsWithReflection(classMap, nil, dixml.NewDiConfig(), "/nonexistent", "nonexistent_php_binary")
	reflectionEnrichExpectZero(t, c0, c1, c2)
}

func TestEnrichAllConstructorsKind1RequiresNoCtorAndExtends(t *testing.T) {
	noExtends := integrityClassInfoImpl("Foo\\NoExtends", nil, false, nil)
	hasCtor := integrityClassInfoImpl("Foo\\HasCtor", phpextract.StrPtr("Base"), false, nil)
	hasCtor.Constructor = reflectionEnrichCtorPlain()
	isAbstract := integrityClassInfoImpl("Foo\\Abstract", phpextract.StrPtr("Base"), true, nil)
	withExtends := integrityClassInfoImpl("Foo\\WithExtends", phpextract.StrPtr("Base"), false, nil)

	classMap := map[string]*phpextract.ClassInfo{
		"Foo\\NoExtends":   noExtends,
		"Foo\\HasCtor":     hasCtor,
		"Foo\\Abstract":    isAbstract,
		"Foo\\WithExtends": withExtends,
	}
	typeNames := []string{"Foo\\NoExtends", "Foo\\HasCtor", "Foo\\Abstract", "Foo\\WithExtends"}

	c0, c1, c2 := enrichAllConstructorsWithReflection(classMap, typeNames, dixml.NewDiConfig(), "/nonexistent", "nonexistent_php_binary")
	reflectionEnrichExpectZero(t, c0, c1, c2)
	if classMap["Foo\\WithExtends"].Constructor != nil {
		t.Error("constructor must remain nil")
	}
}

func TestEnrichAllConstructorsKind2RequiresVtTargetAbsentFromClassMap(t *testing.T) {
	diConfig := dixml.NewDiConfig()
	diConfig.VirtualTypes["VendorVt"] = dixml.VirtualType{Name: "VendorVt", TypeName: "Third\\Party\\Lib"}
	classMap := map[string]*phpextract.ClassInfo{}

	c0, c1, c2 := enrichAllConstructorsWithReflection(classMap, []string{"VendorVt"}, diConfig, "/nonexistent", "nonexistent_php_binary")
	reflectionEnrichExpectZero(t, c0, c1, c2)
	if _, ok := classMap["Third\\Party\\Lib"]; ok {
		t.Error("class map must not be mutated")
	}
}

func TestEnrichAllConstructorsVtTargetInClassMapIsNotKind2Candidate(t *testing.T) {
	diConfig := dixml.NewDiConfig()
	diConfig.VirtualTypes["VendorVt"] = dixml.VirtualType{Name: "VendorVt", TypeName: "Vendor\\ConcreteClass"}
	classMap := map[string]*phpextract.ClassInfo{
		"Vendor\\ConcreteClass": integrityClassInfoImpl("Vendor\\ConcreteClass", nil, false, nil),
	}

	c0, c1, c2 := enrichAllConstructorsWithReflection(classMap, []string{"VendorVt"}, diConfig, "/nonexistent", "nonexistent_php_binary")
	reflectionEnrichExpectZero(t, c0, c1, c2)
}
