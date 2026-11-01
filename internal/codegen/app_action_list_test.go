package codegen

import (
	"strings"
	"testing"

	"github.com/yireo/go-di-compile/internal/phpextract"
)

func aalClassInfo(fqcn, path string) *phpextract.ClassInfo {
	name, namespace := fqcn, ""
	if idx := strings.LastIndex(fqcn, "\\"); idx >= 0 {
		name, namespace = fqcn[idx+1:], fqcn[:idx]
	}
	return &phpextract.ClassInfo{
		Path:      path,
		Namespace: namespace,
		Name:      name,
		Fqcn:      fqcn,
		Kind:      phpextract.KindClass,
	}
}

func TestCollectsOnlyControllerNamespaces(t *testing.T) {
	classes := map[string]*phpextract.ClassInfo{
		"Magento\\Backend\\Controller\\Adminhtml\\Cache\\Index": aalClassInfo(
			"Magento\\Backend\\Controller\\Adminhtml\\Cache\\Index",
			"/var/www/application/vendor/magento/module-backend/Controller/Adminhtml/Cache/Index.php",
		),
		"Magento\\Backend\\Model\\Config": aalClassInfo(
			"Magento\\Backend\\Model\\Config",
			"/var/www/application/vendor/magento/module-backend/Model/Config.php",
		),
		"Magento\\Framework\\Controller\\Result\\Forward": aalClassInfo(
			"Magento\\Framework\\Controller\\Result\\Forward",
			"/var/www/application/vendor/magento/framework/Controller/Result/Forward.php",
		),
	}

	out := GenerateAppActionListPhp(classes)
	metaAssertContains(t, out, "'magento\\\\backend\\\\controller\\\\adminhtml\\\\cache\\\\index' => 'Magento\\\\Backend\\\\Controller\\\\Adminhtml\\\\Cache\\\\Index'")
	metaAssertNotContains(t, out, "magento\\\\backend\\\\model\\\\config")
	metaAssertNotContains(t, out, "magento\\\\framework\\\\controller\\\\result\\\\forward")
}

func TestAppActionListSerializationFormat(t *testing.T) {
	entries := map[string]string{
		"foo\\controller\\bar\\index": "Foo\\Controller\\Bar\\Index",
	}
	out := SerializeAppActionListPhp(entries)
	if !strings.HasPrefix(out, "<?php return array (\n") {
		t.Fatalf("bad prefix: %q", out)
	}
	if !strings.HasSuffix(out, ");\n") {
		t.Fatalf("bad suffix: %q", out)
	}
}
