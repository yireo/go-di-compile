package codegen

import "testing"

func sampleExtensionSpec() *ExtensionSpec {
	return &ExtensionSpec{
		SourceInterfaceFqcn:    `Magento\GiftMessage\Api\Data\MessageInterface`,
		ExtensionInterfaceFqcn: `Magento\GiftMessage\Api\Data\MessageExtensionInterface`,
		ExtensionClassFqcn:     `Magento\GiftMessage\Api\Data\MessageExtension`,
		Attributes: []ExtensionAttributeSpec{
			{Code: "entity_id", PhpType: "string"},
			{Code: "gift_message", PhpType: `Magento\GiftMessage\Api\Data\MessageInterface`},
		},
	}
}

func TestExtensionPath(t *testing.T) {
	if got := ExtensionPath(`Magento\GiftMessage\Api\Data\MessageExtensionInterface`); got != "Magento/GiftMessage/Api/Data/MessageExtensionInterface.php" {
		t.Fatalf("got %q", got)
	}
}

func TestGenerateExtensionInterfaceMethods(t *testing.T) {
	out := GenerateExtensionInterface(sampleExtensionSpec())
	requireContains(t, out, `interface MessageExtensionInterface extends \Magento\Framework\Api\ExtensionAttributesInterface`)
	requireContains(t, out, "public function getEntityId();")
	requireContains(t, out, "public function setEntityId($entityId);")
	requireContains(t, out, `public function setGiftMessage(\Magento\GiftMessage\Api\Data\MessageInterface $giftMessage);`)
	requireContains(t, out, "    public function setGiftMessage(\\Magento\\GiftMessage\\Api\\Data\\MessageInterface $giftMessage);\n}\n")
}

func TestGenerateExtensionClassMethods(t *testing.T) {
	out := GenerateExtension(sampleExtensionSpec())
	requireContains(t, out, `class MessageExtension extends \Magento\Framework\Api\AbstractSimpleObject implements MessageExtensionInterface`)
	requireContains(t, out, "return $this->_get('entity_id');")
	requireContains(t, out, "$this->setData('gift_message', $giftMessage);")
}

func TestGenerateExtensionEmpty(t *testing.T) {
	spec := sampleExtensionSpec()
	spec.Attributes = nil
	out := GenerateExtensionInterface(spec)
	requireContains(t, out, "ExtensionAttributesInterface\n{\n}\n")
}

func TestNormalizeDocType(t *testing.T) {
	cases := map[string]string{
		"":           "mixed",
		" int ":      "int",
		`\Foo\Bar[]`: `\Foo\Bar[]`,
		"string[]":   "string[]",
		`\\Foo\Bar`:  `\Foo\Bar`,
	}
	for in, want := range cases {
		if got := normalizeDocType(in); got != want {
			t.Errorf("normalizeDocType(%q) = %q, want %q", in, got, want)
		}
	}
}
