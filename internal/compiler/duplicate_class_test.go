package compiler

import (
	"path/filepath"
	"testing"
)

func TestExtractClassMapPrefersComposerAutoloadedFileOnDuplicateFqcn(t *testing.T) {
	root := t.TempDir()
	extTestWrite(t, filepath.Join(root, "vendor/composer/installed.json"), `{"packages":[
 {"name":"icepay/magento2","install-path":"../icepay/magento2","autoload":{"psr-4":{"Icepay\\Payment\\":"src/"}}}
]}`)
	realFile := filepath.Join(root, "vendor/icepay/magento2/src/Config.php")
	extTestWrite(t, realFile, `<?php
namespace Icepay\Payment;

class Config
{
    public function __construct(
        private readonly \Magento\Framework\App\Config\ScopeConfigInterface $scopeConfig,
    ) {}
}
`)
	leftoverFile := filepath.Join(root, "vendor/icepay/magento2/src/Icepay/Payment/Config.php")
	extTestWrite(t, leftoverFile, `<?php
namespace Icepay\Payment;

class Config
{
}
`)

	idx := composerAutoloadIndexFromMagentoRoot(root)
	for _, files := range [][]string{{realFile, leftoverFile}, {leftoverFile, realFile}} {
		classMap, _, _, _ := extractClassMap(files, idx)
		info, ok := classMap[`Icepay\Payment\Config`]
		if !ok {
			t.Fatalf("class not extracted from %v", files)
		}
		if info.Path != realFile {
			t.Fatalf("order %v: got %s, want the composer autoloaded %s", files, info.Path, realFile)
		}
	}
}

func TestExtractClassMapKeepsLastDuplicateWithoutComposerMatch(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "a/Foo.php")
	second := filepath.Join(root, "b/Foo.php")
	extTestWrite(t, first, "<?php\nnamespace Vendor;\n\nclass Foo\n{\n}\n")
	extTestWrite(t, second, "<?php\nnamespace Vendor;\n\nclass Foo\n{\n}\n")

	classMap, _, _, _ := extractClassMap([]string{first, second}, nil)
	if got := classMap[`Vendor\Foo`].Path; got != second {
		t.Fatalf("got %s, want %s", got, second)
	}
}
