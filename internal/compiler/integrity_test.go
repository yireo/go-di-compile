package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yireo/go-di-compile/internal/phpextract"
)

func integrityClassInfoImpl(fqcn string, extends *string, isAbstract bool, implements []string) *phpextract.ClassInfo {
	namespace, name := "", fqcn
	if idx := strings.LastIndex(fqcn, "\\"); idx >= 0 {
		namespace, name = fqcn[:idx], fqcn[idx+1:]
	}
	kind := phpextract.KindClass
	if isAbstract {
		kind = phpextract.KindAbstractClass
	}
	if implements == nil {
		implements = []string{}
	}
	return &phpextract.ClassInfo{
		Path:          "__test__.php",
		Namespace:     namespace,
		Name:          name,
		Fqcn:          fqcn,
		Kind:          kind,
		Extends:       extends,
		Implements:    implements,
		IsAbstract:    isAbstract,
		PublicMethods: []phpextract.MethodSignature{},
	}
}

func integrityCtorParam(name string, typeHint *string, isOptional bool) phpextract.ConstructorParam {
	return phpextract.ConstructorParam{Name: name, TypeHint: typeHint, IsOptional: isOptional}
}

func integrityClassInfoWithCtor(fqcn string, extends *string, path string, params []phpextract.ConstructorParam) *phpextract.ClassInfo {
	info := integrityClassInfoImpl(fqcn, extends, false, nil)
	info.Path = path
	info.Constructor = &phpextract.Constructor{Params: params}
	return info
}

func integrityWriteChild(t *testing.T, parentShort string) (string, string) {
	t.Helper()
	return integrityWriteChildWithCall(t, parentShort, "parent::__construct($dependency);")
}

func integrityWriteChildWithCall(t *testing.T, parentShort, parentCall string) (string, string) {
	t.Helper()
	tmp := t.TempDir()
	childPath := filepath.Join(tmp, "Child.php")
	src := `<?php
namespace Spmt\Probe\Model;

class ChildWithConcreteInterface extends ` + parentShort + `
{
    public function __construct(\Magento\Framework\App\Config\ScopeConfigInterface $dependency)
    {
        ` + parentCall + `
    }
}
`
	if err := os.WriteFile(childPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return tmp, childPath
}

func TestConstructorIntegrityFlagsObjectParentTypeLikeMagento(t *testing.T) {
	tmp, childPath := integrityWriteChild(t, "ParentWithObjectType")

	parent := integrityClassInfoWithCtor(
		"Spmt\\Probe\\Model\\ParentWithObjectType",
		nil,
		filepath.Join(tmp, "Parent.php"),
		[]phpextract.ConstructorParam{integrityCtorParam("dependency", phpextract.StrPtr("object"), false)},
	)
	child := integrityClassInfoWithCtor(
		"Spmt\\Probe\\Model\\ChildWithConcreteInterface",
		phpextract.StrPtr("Spmt\\Probe\\Model\\ParentWithObjectType"),
		childPath,
		[]phpextract.ConstructorParam{integrityCtorParam(
			"dependency",
			phpextract.StrPtr("Magento\\Framework\\App\\Config\\ScopeConfigInterface"),
			false,
		)},
	)
	classMap := map[string]*phpextract.ClassInfo{parent.Fqcn: parent, child.Fqcn: child}

	violations := validateConstructorIntegrity(classMap)

	if len(violations) != 1 {
		t.Fatalf("expected 1 violation, got %d: %+v", len(violations), violations)
	}
	if !strings.Contains(violations[0].Message, "Required type: Spmt\\Probe\\Model\\object") {
		t.Errorf("unexpected message: %s", violations[0].Message)
	}
	if !strings.Contains(violations[0].Message, "Actual type: Magento\\Framework\\App\\Config\\ScopeConfigInterface") {
		t.Errorf("unexpected message: %s", violations[0].Message)
	}
}

func integrityObjectParentClassMap(tmp, childPath string) map[string]*phpextract.ClassInfo {
	parent := integrityClassInfoWithCtor(
		"Spmt\\Probe\\Model\\ParentWithObjectType",
		nil,
		filepath.Join(tmp, "Parent.php"),
		[]phpextract.ConstructorParam{
			integrityCtorParam("dependency", phpextract.StrPtr("object"), false),
			integrityCtorParam("entityName", phpextract.StrPtr("string"), true),
		},
	)
	child := integrityClassInfoWithCtor(
		"Spmt\\Probe\\Model\\ChildWithConcreteInterface",
		phpextract.StrPtr("Spmt\\Probe\\Model\\ParentWithObjectType"),
		childPath,
		[]phpextract.ConstructorParam{integrityCtorParam(
			"dependency",
			phpextract.StrPtr("Magento\\Framework\\App\\Config\\ScopeConfigInterface"),
			false,
		)},
	)
	return map[string]*phpextract.ClassInfo{parent.Fqcn: parent, child.Fqcn: child}
}

func TestConstructorIntegrityFlagsNamedVariableArgsLikeMagento(t *testing.T) {
	tmp, childPath := integrityWriteChildWithCall(t, "ParentWithObjectType",
		"parent::__construct(\n            dependency: $dependency\n        );")

	violations := validateConstructorIntegrity(integrityObjectParentClassMap(tmp, childPath))

	if len(violations) != 1 {
		t.Fatalf("expected 1 violation, got %d: %+v", len(violations), violations)
	}
}

// Magento's ArgumentsReader::getParentCall() regex only matches calls whose
// arguments are all variables; otherwise the class is not validated at all.
func TestConstructorIntegritySkipsParentCallWithNonVariableArgsLikeMagento(t *testing.T) {
	calls := map[string]string{
		"string literal": "parent::__construct($dependency, 'reason');",
		"no arguments":   "parent::__construct();",
		"expression":     "parent::__construct($dependency ?? null);",
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			tmp, childPath := integrityWriteChildWithCall(t, "ParentWithObjectType", call)

			violations := validateConstructorIntegrity(integrityObjectParentClassMap(tmp, childPath))

			if len(violations) != 0 {
				t.Fatalf("expected no violations, got %+v", violations)
			}
		})
	}
}

func TestConstructorIntegrityAllowsMixedParentType(t *testing.T) {
	tmp, childPath := integrityWriteChild(t, "ParentWithMixedType")

	parent := integrityClassInfoWithCtor(
		"Spmt\\Probe\\Model\\ParentWithMixedType",
		nil,
		filepath.Join(tmp, "Parent.php"),
		[]phpextract.ConstructorParam{integrityCtorParam("dependency", phpextract.StrPtr("mixed"), false)},
	)
	child := integrityClassInfoWithCtor(
		"Spmt\\Probe\\Model\\ChildWithConcreteInterface",
		phpextract.StrPtr("Spmt\\Probe\\Model\\ParentWithMixedType"),
		childPath,
		[]phpextract.ConstructorParam{integrityCtorParam(
			"dependency",
			phpextract.StrPtr("Magento\\Framework\\App\\Config\\ScopeConfigInterface"),
			false,
		)},
	)
	classMap := map[string]*phpextract.ClassInfo{parent.Fqcn: parent, child.Fqcn: child}

	violations := validateConstructorIntegrity(classMap)

	if len(violations) != 0 {
		t.Fatalf("expected no violations, got %+v", violations)
	}
}
