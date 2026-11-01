// TKT-031: Extension attributes interface/class generators.

package codegen

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// ExtensionAttributeSpec is an extension attribute entry from extension_attributes.xml.
type ExtensionAttributeSpec struct {
	Code    string
	PhpType string
}

// ExtensionSpec holds generation inputs for ExtensionInterface + Extension class artifacts.
type ExtensionSpec struct {
	// Source data interface, e.g. `Magento\Sales\Api\Data\OrderInterface`.
	SourceInterfaceFqcn string
	// Generated extension interface FQCN, e.g. `...\OrderExtensionInterface`.
	ExtensionInterfaceFqcn string
	// Generated extension class FQCN, e.g. `...\OrderExtension`.
	ExtensionClassFqcn string
	// Declared extension attributes for this source interface.
	Attributes []ExtensionAttributeSpec
}

// GenerateExtensionInterface generates PHP source for `*ExtensionInterface`.
func GenerateExtensionInterface(spec *ExtensionSpec) string {
	ns, className := splitFqcn(spec.ExtensionInterfaceFqcn)
	var methods strings.Builder
	for _, attr := range spec.Attributes {
		propertyName := snakeCaseToCamelCase(attr.Code)
		suffix := ucfirst(propertyName)
		getter := "get" + suffix
		setter := "set" + suffix
		docType := normalizeDocType(attr.PhpType)
		setterParam := renderSetterParam(propertyName, attr.PhpType)

		methods.WriteString(`    /**
     * @return ` + docType + `|null
     */
    public function ` + getter + `();

    /**
     * @param ` + docType + ` $` + propertyName + `
     * @return $this
     */
    public function ` + setter + `(` + setterParam + `);

`)
	}

	methodsBlock := methodsBlockOf(methods.String())

	return `<?php
namespace ` + ns + `;

/**
 * ExtensionInterface class for @see \` + spec.SourceInterfaceFqcn + `
 */
interface ` + className + ` extends \Magento\Framework\Api\ExtensionAttributesInterface
{
` + methodsBlock + `}
`
}

// GenerateExtension generates PHP source for `*Extension`.
func GenerateExtension(spec *ExtensionSpec) string {
	ns, className := splitFqcn(spec.ExtensionClassFqcn)
	interfaceName := shortName(spec.ExtensionInterfaceFqcn)
	var methods strings.Builder
	for _, attr := range spec.Attributes {
		propertyName := snakeCaseToCamelCase(attr.Code)
		suffix := ucfirst(propertyName)
		getter := "get" + suffix
		setter := "set" + suffix
		docType := normalizeDocType(attr.PhpType)
		setterParam := renderSetterParam(propertyName, attr.PhpType)
		code := attr.Code

		methods.WriteString(`    /**
     * @return ` + docType + `|null
     */
    public function ` + getter + `()
    {
        return $this->_get('` + code + `');
    }

    /**
     * @param ` + docType + ` $` + propertyName + `
     * @return $this
     */
    public function ` + setter + `(` + setterParam + `)
    {
        $this->setData('` + code + `', $` + propertyName + `);
        return $this;
    }

`)
	}

	methodsBlock := methodsBlockOf(methods.String())

	return `<?php
namespace ` + ns + `;

/**
 * Extension class for @see \` + spec.SourceInterfaceFqcn + `
 */
class ` + className + ` extends \Magento\Framework\Api\AbstractSimpleObject implements ` + interfaceName + `
{
` + methodsBlock + `}
`
}

func methodsBlockOf(methods string) string {
	methods = strings.TrimRightFunc(methods, unicode.IsSpace)
	if methods == "" {
		return ""
	}
	return methods + "\n"
}

// ExtensionPath returns the file path for an extension artifact FQCN.
func ExtensionPath(fqcn string) string {
	return strings.ReplaceAll(fqcn, `\`, "/") + ".php"
}

func shortName(fqcn string) string {
	if pos := strings.LastIndex(fqcn, `\`); pos >= 0 {
		return fqcn[pos+1:]
	}
	return fqcn
}

// upperRune approximates Rust's char::to_uppercase (identical for ASCII; Rust
// additionally expands a few characters such as 'ß' to multiple chars).
func upperRune(r rune) string {
	return string(unicode.ToUpper(r))
}

func snakeCaseToCamelCase(input string) string {
	var out strings.Builder
	upper := false
	for _, ch := range input {
		if ch == '_' {
			upper = true
			continue
		}
		if upper {
			out.WriteString(upperRune(ch))
			upper = false
		} else {
			out.WriteRune(ch)
		}
	}
	return out.String()
}

func ucfirst(input string) string {
	if input == "" {
		return ""
	}
	first, size := utf8.DecodeRuneInString(input)
	return upperRune(first) + input[size:]
}

func normalizeDocType(phpType string) string {
	t := strings.TrimLeft(strings.TrimSpace(phpType), `\`)
	if t == "" {
		return "mixed"
	}
	if base, ok := strings.CutSuffix(t, "[]"); ok {
		if strings.Contains(base, `\`) {
			return `\` + strings.TrimLeft(base, `\`) + "[]"
		}
		return base + "[]"
	}
	if strings.Contains(t, `\`) {
		return `\` + t
	}
	return t
}

func renderSetterParam(propertyName, phpType string) string {
	v := "$" + propertyName
	if typeHint, ok := setterTypeHint(phpType); ok {
		return typeHint + " " + v
	}
	return v
}

func setterTypeHint(phpType string) (string, bool) {
	t := strings.TrimLeft(strings.TrimSpace(phpType), `\`)
	if t == "" || strings.HasSuffix(t, "[]") || strings.Contains(t, "|") || strings.Contains(t, "&") {
		return "", false
	}
	switch extensionAsciiLower(t) {
	case "string", "int", "integer", "float", "double", "bool", "boolean", "mixed":
		return "", false
	}
	if strings.Contains(t, `\`) {
		return `\` + t, true
	}
	return "", false
}

func extensionAsciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}
