// TKT-018: Factory PHP code generator.

package codegen

import (
	"strings"

	"github.com/yireo/go-di-compile/internal/resolver"
)

// GenerateFactory generates the PHP source for a Factory class.
func GenerateFactory(spec *resolver.FactorySpec) string {
	ns, className := splitFqcn(spec.FactoryFqcn)
	isExtensionInterfaceFactory := strings.HasSuffix(spec.FactoryFqcn, "ExtensionInterfaceFactory")
	targetFqcn := spec.TargetFqcn
	if isExtensionInterfaceFactory && strings.HasSuffix(spec.TargetFqcn, "ExtensionInterface") {
		// Rust trim_end_matches removes every trailing repetition.
		for strings.HasSuffix(targetFqcn, "Interface") {
			targetFqcn = strings.TrimSuffix(targetFqcn, "Interface")
		}
	}
	targetFqcnEscaped := `\\` + strings.ReplaceAll(targetFqcn, `\`, `\\`)
	var out strings.Builder
	out.WriteString("<?php\n")
	if ns != "" {
		out.WriteString("namespace " + ns + ";\n\n")
	}
	classDoc := "Factory class"
	ctorDoc := "Factory constructor"
	if isExtensionInterfaceFactory {
		classDoc = "ExtensionInterfaceFactory class"
		ctorDoc = "ExtensionInterfaceFactory constructor"
	}
	out.WriteString(`/**
 * ` + classDoc + ` for @see \` + targetFqcn + `
 */
class ` + className + `
{
    /**
     * Object Manager instance
     *
     * @var \Magento\Framework\ObjectManagerInterface
     */
    protected $_objectManager = null;

    /**
     * Instance name to create
     *
     * @var string
     */
    protected $_instanceName = null;

    /**
     * ` + ctorDoc + `
     *
     * @param \Magento\Framework\ObjectManagerInterface $objectManager
     * @param string $instanceName
     */
    public function __construct(\Magento\Framework\ObjectManagerInterface $objectManager, $instanceName = '` + targetFqcnEscaped + `')
    {
        $this->_objectManager = $objectManager;
        $this->_instanceName = $instanceName;
    }

    /**
     * Create class instance with specified parameters
     *
     * @param array $data
     * @return \` + targetFqcn + `
     */
    public function create(array $data = [])
    {
        return $this->_objectManager->create($this->_instanceName, $data);
    }
}
`)
	return out.String()
}

// FactoryPath returns the file path for a factory: `generated/code/Foo/Bar/BazFactory.php`.
func FactoryPath(factoryFqcn string) string {
	return strings.ReplaceAll(factoryFqcn, `\`, "/") + ".php"
}
