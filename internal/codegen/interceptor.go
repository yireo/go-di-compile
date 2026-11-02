// TKT-017: Interceptor PHP code generator.
//
// Generates `<ns>\Interceptor` class files in `generated/code/**`.

package codegen

import (
	"strings"

	"github.com/yireo/go-di-compile/internal/phpextract"
	"github.com/yireo/go-di-compile/internal/resolver"
)

// GenerateInterceptor generates the PHP source for an Interceptor class.
//
// `spec` — the InterceptorSpec from the resolver.
// `targetInfo` — optional ClassInfo for the target class (for constructor params); may be nil.
func GenerateInterceptor(spec *resolver.InterceptorSpec, targetInfo *phpextract.ClassInfo) string {
	fqcn := strings.TrimLeft(spec.Fqcn, `\`)
	ns := interceptorNamespace(fqcn)
	var ctorParams []phpextract.ConstructorParam
	hasCtor := false
	if targetInfo != nil && targetInfo.Constructor != nil {
		ctorParams = targetInfo.Constructor.Params
		hasCtor = true
	}

	var out strings.Builder
	out.WriteString("<?php\n")
	out.WriteString("namespace " + ns + ";\n\n")
	out.WriteString("/**\n * Interceptor class for @see \\" + fqcn + "\n */\n")
	out.WriteString("class Interceptor extends \\" + fqcn + " implements \\Magento\\Framework\\Interception\\InterceptorInterface\n{\n")
	out.WriteString("    use \\Magento\\Framework\\Interception\\Interceptor;\n\n")

	// Constructor
	if hasCtor {
		out.WriteString("    public function __construct(")
		out.WriteString(renderParams(ctorParams))
		out.WriteString(")\n    {\n")
		out.WriteString("        $this->___init();\n")
		out.WriteString("        parent::__construct(")
		out.WriteString(renderParamNames(ctorParams))
		out.WriteString(");\n")
		out.WriteString("    }\n")
	} else {
		out.WriteString("    public function __construct()\n    {\n")
		out.WriteString("        $this->___init();\n")
		out.WriteString("    }\n")
	}

	// Intercepted methods
	var renderedMethods []string
	for i := range spec.PublicMethods {
		if s, ok := renderInterceptedMethod(&spec.PublicMethods[i]); ok {
			renderedMethods = append(renderedMethods, s)
		}
	}
	if len(renderedMethods) > 0 {
		out.WriteByte('\n')
		out.WriteString(strings.Join(renderedMethods, "\n"))
	}

	out.WriteString("}\n")
	return out.String()
}

func isVoidReturn(m *phpextract.MethodSignature) bool {
	return m.ReturnType != nil && (*m.ReturnType == "void" || *m.ReturnType == "never")
}

func methodArgNames(params []phpextract.MethodParam) string {
	names := make([]string, 0, len(params))
	for _, p := range params {
		if p.IsVariadic {
			names = append(names, "...$"+p.Name)
		} else {
			names = append(names, "$"+p.Name)
		}
	}
	return strings.Join(names, ", ")
}

func renderInterceptedMethod(m *phpextract.MethodSignature) (string, bool) {
	// Magento's interceptor framework does not support static methods.
	// Skip them to avoid `$this` in static context errors.
	if m.IsStatic {
		return "", false
	}

	isVoid := isVoidReturn(m)

	var s strings.Builder
	s.WriteString("    /**\n     * {@inheritdoc}\n     */\n")
	referencePrefix := ""
	if m.ReturnsReference {
		referencePrefix = "& "
	}
	s.WriteString("    public function " + referencePrefix + m.Name + "(")
	s.WriteString(renderMethodParams(m.Params))
	if m.ReturnType != nil {
		s.WriteString(")" + returnTypeSeparator + RenderTypeHint(*m.ReturnType))
	} else {
		s.WriteByte(')')
	}
	s.WriteString("\n    {\n")
	s.WriteString("        $pluginInfo = $this->pluginList->getNext($this->subjectType, '" + m.Name + "');\n")

	argNames := methodArgNames(m.Params)

	if isVoid {
		s.WriteString("        $pluginInfo ? $this->___callPlugins('" + m.Name + "', func_get_args(), $pluginInfo) : parent::" + m.Name + "(" + argNames + ");\n")
	} else {
		s.WriteString("        return $pluginInfo ? $this->___callPlugins('" + m.Name + "', func_get_args(), $pluginInfo) : parent::" + m.Name + "(" + argNames + ");\n")
	}
	s.WriteString("    }\n")
	return s.String(), true
}

func renderParams(params []phpextract.ConstructorParam) string {
	parts := make([]string, 0, len(params))
	for _, p := range params {
		var s strings.Builder
		if p.TypeHint != nil {
			s.WriteString(RenderTypeHint(*p.TypeHint) + " ")
		}
		if p.IsVariadic {
			s.WriteString("...")
		}
		s.WriteString("$" + p.Name)
		if !p.IsVariadic && p.DefaultValue != nil {
			s.WriteString(" = ")
			s.WriteString(RenderPhpDefault(*p.DefaultValue))
		}
		parts = append(parts, s.String())
	}
	return strings.Join(parts, ", ")
}

func renderParamNames(params []phpextract.ConstructorParam) string {
	names := make([]string, 0, len(params))
	for _, p := range params {
		if p.IsVariadic {
			names = append(names, "...$"+p.Name)
		} else {
			names = append(names, "$"+p.Name)
		}
	}
	return strings.Join(names, ", ")
}

func renderMethodParams(params []phpextract.MethodParam) string {
	parts := make([]string, 0, len(params))
	for _, p := range params {
		var s strings.Builder
		if p.TypeHint != nil {
			s.WriteString(RenderTypeHint(*p.TypeHint) + " ")
		}
		if p.IsVariadic {
			s.WriteString("...")
		}
		if p.IsByRef {
			s.WriteByte('&')
		}
		s.WriteString("$" + p.Name)
		if !p.IsVariadic && p.DefaultValue != nil {
			s.WriteString(" = ")
			s.WriteString(RenderPhpDefault(*p.DefaultValue))
		}
		parts = append(parts, s.String())
	}
	return strings.Join(parts, ", ")
}

var typeHintPrimitives = []string{
	"string", "int", "float", "bool", "array", "callable", "iterable", "object", "null",
	"void", "mixed", "never", "self", "parent", "static", "false", "true",
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// RenderTypeHint renders a PHP type hint, adding `\` only for class/interface names (not primitives).
// Public so proxy.go can reuse it.
//
// Handles:
//   - Nullable prefix `?`
//   - PHP built-in scalar/pseudo types (no `\`)
//   - Union types `Foo|Bar` (prefix each non-primitive part)
func RenderTypeHint(th string) string {
	nullable, core := "", th
	if rest, ok := strings.CutPrefix(th, "?"); ok {
		nullable, core = "?", rest
	}

	if containsStr(typeHintPrimitives, core) {
		return nullable + core
	}

	// Union types: split on `|`
	if strings.Contains(core, "|") {
		var rawParts []string
		for _, p := range strings.Split(core, "|") {
			p = strings.TrimSpace(p)
			if p != "" {
				rawParts = append(rawParts, p)
			}
		}
		hasNull := containsStr(rawParts, "null")
		var nonNull []string
		for _, p := range rawParts {
			if p != "null" {
				nonNull = append(nonNull, p)
			}
		}
		if hasNull && len(nonNull) == 1 && !containsStr(typeHintPrimitives, nonNull[0]) {
			rendered := renderTypePart(nonNull[0], typeHintPrimitives)
			if nullable == "" {
				return "?" + rendered
			}
			return nullable + rendered
		}

		parts := make([]string, 0, len(rawParts))
		for _, p := range rawParts {
			parts = append(parts, renderTypePart(p, typeHintPrimitives))
		}
		return nullable + strings.Join(parts, "|")
	}

	// Plain class name
	return nullable + `\` + core
}

func renderTypePart(p string, primitives []string) string {
	if containsStr(primitives, p) {
		return p
	}
	return `\` + strings.TrimLeft(p, `\`)
}

// interceptorNamespace returns the namespace for a generated interceptor class: `<TargetFQCN>`.
func interceptorNamespace(targetFqcn string) string {
	return strings.TrimLeft(targetFqcn, `\`)
}

// InterceptorPath returns the file path for an interceptor: `generated/code/Foo/Bar/Interceptor.php`.
func InterceptorPath(fqcn string) string {
	return strings.ReplaceAll(fqcn, `\`, "/") + "/Interceptor.php"
}
