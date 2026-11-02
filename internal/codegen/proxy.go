// TKT-019: Proxy PHP code generator.
//
// Two proxy variants:
//   - `class Proxy extends \Target` — when target is a concrete class
//   - `class Proxy implements \Target` — when target is an interface
//
// The proxy delegates all public methods to `_getSubject()`.

package codegen

import (
	"strings"

	"github.com/yireo/go-di-compile/internal/phpextract"
	"github.com/yireo/go-di-compile/internal/resolver"
)

// GenerateProxy generates the PHP source for a Proxy class.
//
// `targetInfo` — ClassInfo for the target (may be nil), used to determine extends vs implements
// and to generate delegating method bodies.
func GenerateProxy(spec *resolver.ProxySpec, targetInfo *phpextract.ClassInfo) string {
	ns, _ := splitFqcn(spec.ProxyFqcn)
	target := spec.TargetFqcn

	// Decide whether target is interface or concrete class
	isInterface := targetInfo != nil && targetInfo.Kind == phpextract.KindInterface

	var inheritance string
	if isInterface {
		inheritance = "implements \\" + target + ", \\Magento\\Framework\\ObjectManager\\NoninterceptableInterface"
	} else {
		inheritance = "extends \\" + target + " implements \\Magento\\Framework\\ObjectManager\\NoninterceptableInterface"
	}

	var publicMethods []phpextract.MethodSignature
	if targetInfo != nil {
		publicMethods = targetInfo.PublicMethods
	}

	var out strings.Builder
	out.WriteString("<?php\n")
	out.WriteString("namespace " + ns + ";\n\n")
	out.WriteString("/**\n * Proxy class for @see \\" + target + "\n */\n")
	out.WriteString("class Proxy " + inheritance + "\n{\n")

	out.WriteString(`    /**
     * Object Manager instance
     *
     * @var \Magento\Framework\ObjectManagerInterface
     */
    protected $_objectManager = null;

    /**
     * Proxied instance name
     *
     * @var string
     */
    protected $_instanceName = null;

    /**
     * Proxied instance
     *
`)
	out.WriteString("     * @var \\" + target + "\n     */\n")
	out.WriteString("    protected $_subject = null;\n\n")
	out.WriteString(`    /**
     * Instance shareability flag
     *
     * @var bool
     */
    protected $_isShared = null;

    /**
     * Proxy constructor
     *
     * @param \Magento\Framework\ObjectManagerInterface $objectManager
     * @param string $instanceName
     * @param bool $shared
     */
`)
	out.WriteString("    public function __construct(\\Magento\\Framework\\ObjectManagerInterface $objectManager, $instanceName = '\\\\" +
		strings.ReplaceAll(target, `\`, `\\`) + "', $shared = true)\n    {\n")
	out.WriteString(`        $this->_objectManager = $objectManager;
        $this->_instanceName = $instanceName;
        $this->_isShared = $shared;
    }

    /**
     * @return array
     */
    public function __sleep()
    {
        return ['_subject', '_isShared', '_instanceName'];
    }

    /**
     * Retrieve ObjectManager from global scope
     */
    public function __wakeup()
    {
        $this->_objectManager = \Magento\Framework\App\ObjectManager::getInstance();
    }

    /**
     * Clone proxied instance
     */
    public function __clone()
    {
        if ($this->_subject) {
            $this->_subject = clone $this->_getSubject();
        }
    }

    /**
     * Debug proxied instance
     */
    public function __debugInfo()
    {
        return ['i' => $this->_subject];
    }

`)

	// _getSubject()
	out.WriteString(`    /**
     * Get proxied instance
     *
     * @return \` + target + `
     */
    protected function _getSubject()
    {
        if (!$this->_subject) {
            $this->_subject = true === $this->_isShared
                ? $this->_objectManager->get($this->_instanceName)
                : $this->_objectManager->create($this->_instanceName);
        }
        return $this->_subject;
    }

`)

	// Delegating methods
	var renderedMethods []string
	for i := range publicMethods {
		method := &publicMethods[i]
		if method.Name == "_resetState" {
			renderedMethods = append(renderedMethods,
				"    /**\n     * Reset state of proxied instance\n     */\n    public function _resetState()"+returnTypeSeparator+"void\n    {\n        if ($this->_subject) {\n            $this->_subject->_resetState(); \n        }\n    }\n")
			continue
		}
		if rendered, ok := renderProxyMethod(method); ok {
			renderedMethods = append(renderedMethods, rendered)
		}
	}
	if len(renderedMethods) > 0 {
		out.WriteString(strings.Join(renderedMethods, "\n"))
	}

	out.WriteString("}\n")
	return out.String()
}

func renderProxyMethod(m *phpextract.MethodSignature) (string, bool) {
	switch m.Name {
	case "__sleep", "__wakeup", "__clone", "__debugInfo", "_resetState":
		return "", false
	}
	// Skip static methods — _getSubject() is an instance method and cannot be
	// called in a static context.
	if m.IsStatic {
		return "", false
	}

	isVoid := isVoidReturn(m)

	var s strings.Builder
	s.WriteString("    /**\n     * {@inheritdoc}\n     */\n")
	s.WriteString("    public function " + m.Name + "(")

	paramsStr := make([]string, 0, len(m.Params))
	for _, p := range m.Params {
		var part strings.Builder
		if p.TypeHint != nil {
			rendered := RenderTypeHint(*p.TypeHint)
			if p.IsVariadic {
				part.WriteString("..." + rendered + " ")
			} else {
				part.WriteString(rendered + " ")
			}
		}
		if p.IsByRef {
			part.WriteByte('&')
		}
		part.WriteString("$" + p.Name)
		if !p.IsVariadic && p.DefaultValue != nil {
			part.WriteString(" = ")
			part.WriteString(RenderPhpDefault(*p.DefaultValue))
		}
		paramsStr = append(paramsStr, part.String())
	}
	s.WriteString(strings.Join(paramsStr, ", "))

	if m.ReturnType != nil {
		s.WriteString(")" + returnTypeSeparator + RenderTypeHint(*m.ReturnType))
	} else {
		s.WriteByte(')')
	}
	s.WriteString("\n    {\n")

	argNames := methodArgNames(m.Params)

	if isVoid {
		s.WriteString("        $this->_getSubject()->" + m.Name + "(" + argNames + ");\n    }\n")
	} else {
		s.WriteString("        return $this->_getSubject()->" + m.Name + "(" + argNames + ");\n    }\n")
	}
	return s.String(), true
}

// ProxyPath returns the file path for a proxy: `generated/code/Foo/Bar/Proxy.php`.
func ProxyPath(proxyFqcn string) string {
	return strings.ReplaceAll(proxyFqcn, `\`, "/") + ".php"
}
