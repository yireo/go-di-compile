// ProxyDeferred PHP code generator.

package codegen

import (
	"strings"

	"github.com/yireo/go-di-compile/internal/phpextract"
)

// GenerateProxyDeferred generates the PHP source for a ProxyDeferred class.
// targetInfo may be nil.
func GenerateProxyDeferred(proxyFqcn, targetFqcn string, targetInfo *phpextract.ClassInfo) string {
	ns, className := splitFqcn(proxyFqcn)

	isInterface := targetInfo != nil && targetInfo.Kind == phpextract.KindInterface
	var inheritance string
	if isInterface {
		inheritance = "implements \\" + targetFqcn + ", \\Magento\\Framework\\ObjectManager\\NoninterceptableInterface"
	} else {
		inheritance = "extends \\" + targetFqcn + " implements \\Magento\\Framework\\ObjectManager\\NoninterceptableInterface"
	}

	var out strings.Builder
	out.WriteString("<?php\n")
	out.WriteString("namespace " + ns + ";\n\n")
	out.WriteString("/**\n * ProxyDeferred class for @see \\" + targetFqcn + "\n */\n")
	out.WriteString("class " + className + " " + inheritance + "\n{\n")
	out.WriteString(`    /**
     * Proxied instance
     *
     * @var string
     */
    private $instance = null;

    /**
     * Deferred to wait for
     *
     * @var string
     */
    private $deferred = null;

    /**
     * ProxyDeferred constructor
     *
     * @param \Magento\Framework\ObjectManager\DefinitionFactory $objectManager
     */
    public function __construct(\Magento\Framework\Async\DeferredInterface $deferred)
    {
        $this->deferred = $deferred;
    }

    /**
     * Serialize only the instance
     *
     * @return array
     */
    public function __sleep()
    {
        $this->wait();
        return ['instance'];
    }

    /**
     * Clone proxied instance
     */
    public function __clone()
    {
        $this->wait();
        $this->instance = clone $this->instance;
    }

`)
	out.WriteString(`    /**
     * Get proxied instance
     *
     * @return \` + targetFqcn + `
     */
    private function wait()
    {
        if (!$this->instance) {
            $this->instance = $this->deferred->get();
            if (!$this->instance instanceof \` + targetFqcn + `) {
                throw new \RuntimeException('Wrong instance returned by deferred');
            }
        }
        return $this->instance;
    }

`)

	if targetInfo != nil {
		for i := range targetInfo.PublicMethods {
			if rendered, ok := renderDeferredProxyMethod(&targetInfo.PublicMethods[i]); ok {
				out.WriteString(rendered)
			}
		}
	}
	res := out.String()
	if strings.HasSuffix(res, "\n\n") {
		res = res[:len(res)-1]
	}
	return res + "}\n"
}

// ProxyDeferredPath returns the file path for a proxy deferred class.
func ProxyDeferredPath(proxyFqcn string) string {
	return strings.ReplaceAll(proxyFqcn, `\`, "/") + ".php"
}

func renderDeferredProxyMethod(m *phpextract.MethodSignature) (string, bool) {
	if !isProxyableMethod(m) {
		return "", false
	}

	isVoid := isVoidReturn(m)

	var s strings.Builder
	s.WriteString("    /**\n     * @inheritDoc\n     */\n")
	referencePrefix := ""
	if m.ReturnsReference {
		referencePrefix = "& "
	}
	s.WriteString("    public function " + referencePrefix + m.Name + "(")
	s.WriteString(renderDeferredParams(m.Params))
	if m.ReturnType != nil {
		s.WriteString(")" + returnTypeSeparator + RenderTypeHint(*m.ReturnType))
	} else {
		s.WriteByte(')')
	}
	s.WriteString("\n    {\n")
	s.WriteString("        $this->wait();\n")

	argNames := methodArgNames(m.Params)

	if isVoid {
		s.WriteString("        $this->instance->" + m.Name + "(" + argNames + ");\n")
	} else {
		s.WriteString("        return $this->instance->" + m.Name + "(" + argNames + ");\n")
	}
	s.WriteString("    }\n\n")
	return s.String(), true
}

// renderDeferredParams is proxy_deferred.rs `render_params` (renamed to avoid
// clashing with interceptor.rs `render_params` in the shared Go package).
func renderDeferredParams(params []phpextract.MethodParam) string {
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

func isProxyableMethod(method *phpextract.MethodSignature) bool {
	if method.IsStatic {
		return false
	}
	switch method.Name {
	case "__construct", "__destruct", "__sleep", "__wakeup", "__clone":
		return false
	}
	return true
}
