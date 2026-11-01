package codegen

import "testing"

func TestSearchResultsPath(t *testing.T) {
	if got := SearchResultsPath(`Foo\Bar\BazSearchResults`); got != "Foo/Bar/BazSearchResults.php" {
		t.Fatalf("got %q", got)
	}
}

func TestGenerateSearchResults(t *testing.T) {
	out := GenerateSearchResults(`Magento\Catalog\Model\ProductRenderSearchResults`, `Magento\Catalog\Model\ProductRender`)
	requireContains(t, out, `namespace Magento\Catalog\Model;`)
	requireContains(t, out, "class ProductRenderSearchResults")
	requireContains(t, out, `\Magento\Catalog\Model\ProductRender[]`)
	requireContains(t, out, "return parent::getItems();")
}
