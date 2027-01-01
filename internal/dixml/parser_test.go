package dixml

import (
	"os"
	"testing"
)

func mustParse(t *testing.T, xml string) *DiConfig {
	t.Helper()
	config, err := ParseDiXmlBytes([]byte(xml))
	if err != nil {
		t.Fatalf("parse error: %v", err)
	}
	return config
}

func TestParsePreference(t *testing.T) {
	config := mustParse(t, `<?xml version="1.0"?>
<config xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
    <preference for="Foo\Bar\Interface" type="Foo\Bar\Impl"/>
</config>`)
	if got, ok := config.Preferences["Foo\\Bar\\Interface"]; !ok || got != "Foo\\Bar\\Impl" {
		t.Fatalf("got %q %v", got, ok)
	}
}

func TestParseTypePlugin(t *testing.T) {
	config := mustParse(t, `<?xml version="1.0"?>
<config xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
    <type name="Foo\Bar">
        <plugin name="myPlugin" type="My\Plugin" sortOrder="10" disabled="false"/>
    </type>
</config>`)
	plugins := config.Plugins["Foo\\Bar"]
	if len(plugins) != 1 {
		t.Fatalf("len = %d", len(plugins))
	}
	if plugins[0].Name != "myPlugin" || plugins[0].SortOrder != 10 || plugins[0].Disabled {
		t.Fatalf("plugin = %+v", plugins[0])
	}
}

func TestParseDisabledPlugin(t *testing.T) {
	config := mustParse(t, `<?xml version="1.0"?>
<config xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
    <type name="Foo\Bar">
        <plugin name="disabledPlugin" type="My\Plugin" disabled="true"/>
    </type>
</config>`)
	plugins := config.Plugins["Foo\\Bar"]
	if len(plugins) == 0 || !plugins[0].Disabled {
		t.Fatalf("plugins = %+v", plugins)
	}
}

func TestParseVirtualType(t *testing.T) {
	config := mustParse(t, `<?xml version="1.0"?>
<config xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
    <virtualType name="MyVirtual" type="Concrete\Class"/>
</config>`)
	vt, ok := config.VirtualTypes["MyVirtual"]
	if !ok || vt.TypeName != "Concrete\\Class" {
		t.Fatalf("vt = %+v %v", vt, ok)
	}
}

func TestParseArguments(t *testing.T) {
	config := mustParse(t, `<?xml version="1.0"?>
<config xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
    <type name="Foo\Bar">
        <arguments>
            <argument name="dep" xsi:type="object">Some\Dep</argument>
            <argument name="label" xsi:type="string">hello</argument>
            <argument name="flag" xsi:type="boolean">true</argument>
            <argument name="nul" xsi:type="null"/>
        </arguments>
    </type>
</config>`)
	tc := config.TypeConfigs["Foo\\Bar"]
	if tc == nil || len(tc.Arguments) != 4 {
		t.Fatalf("tc = %+v", tc)
	}
	a := tc.Arguments
	if a[0].Kind != ArgObject || a[0].Name != "dep" || a[0].Value != "Some\\Dep" {
		t.Fatalf("arg0 = %+v", a[0])
	}
	if a[1].Kind != ArgString || a[1].Name != "label" || a[1].Value != "hello" {
		t.Fatalf("arg1 = %+v", a[1])
	}
	if a[2].Kind != ArgBoolean || a[2].Name != "flag" || !a[2].BoolValue {
		t.Fatalf("arg2 = %+v", a[2])
	}
	if a[3].Kind != ArgNull || a[3].Name != "nul" {
		t.Fatalf("arg3 = %+v", a[3])
	}
}

func TestParseArrayArgument(t *testing.T) {
	config := mustParse(t, `<?xml version="1.0"?>
<config xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
    <type name="Foo\Bar">
        <arguments>
            <argument name="handlers" xsi:type="array">
                <item name="default" xsi:type="object">Handler\Default</item>
                <item name="fallback" xsi:type="string">fallback_value</item>
            </argument>
        </arguments>
    </type>
</config>`)
	tc := config.TypeConfigs["Foo\\Bar"]
	if len(tc.Arguments) != 1 {
		t.Fatalf("len = %d", len(tc.Arguments))
	}
	if tc.Arguments[0].Kind != ArgArray {
		t.Fatal("Expected array argument")
	}
	if len(tc.Arguments[0].Items) != 2 {
		t.Fatalf("items = %+v", tc.Arguments[0].Items)
	}
}

func TestParseCdataStringArgument(t *testing.T) {
	config := mustParse(t, `<?xml version="1.0"?>
<config xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
    <type name="Foo\Bar">
        <arguments>
            <argument name="clientIdRegex" xsi:type="string"><![CDATA[/[^a-z_\-0-9]/i]]></argument>
        </arguments>
    </type>
</config>`)
	tc := config.TypeConfigs["Foo\\Bar"]
	if len(tc.Arguments) != 1 {
		t.Fatalf("len = %d", len(tc.Arguments))
	}
	a := tc.Arguments[0]
	if a.Kind != ArgString || a.Name != "clientIdRegex" || a.Value != `/[^a-z_\-0-9]/i` {
		t.Fatalf("arg = %+v", a)
	}
}

func TestParseRealMagentoAppEtcDiXml(t *testing.T) {
	path := "/var/www/application/app/etc/di.xml"
	if _, err := os.Stat(path); err != nil {
		t.Skip("no Magento install")
	}
	config, err := ParseDiXml(path)
	if err != nil {
		t.Fatalf("Failed to parse: %v", err)
	}
	if len(config.Preferences) == 0 {
		t.Fatal("expected preferences")
	}
}

// --- Additional tests for quick-xml parity of the Go tokenizer layer ---

func TestParseNestedArraysSortOrderAndEntities(t *testing.T) {
	config := mustParse(t, `<?xml version="1.0" encoding="ISO-8859-1"?>
<!DOCTYPE config>
<config xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
    <!-- comment -->
    <virtualType name="\VT" type="\Base\Cls" shared="false">
        <arguments>
            <argument name="outer" xsi:type="array">
                <item name="inner" xsi:type="array" sortOrder="20">
                    <item name="x" xsi:type="string">a &amp; b &#65;&#x42;</item>
                    <item name="y" xsi:type="null"/>
                </item>
                <item name="bad" xsi:type="string" sortOrder="abc">&unknown;</item>
                <item name="num" xsi:type="number">42</item>
            </argument>
            <argument name="attrEnt" xsi:type="object" shared="false">
                Foo\Bar
            </argument>
        </arguments>
    </virtualType>
</config>`)
	tc := config.TypeConfigs["VT"]
	if tc == nil || tc.Shared == nil || *tc.Shared {
		t.Fatalf("tc = %+v", tc)
	}
	if vt := config.VirtualTypes["VT"]; vt.TypeName != "Base\\Cls" {
		t.Fatalf("vt = %+v", vt)
	}
	if len(tc.Arguments) != 2 {
		t.Fatalf("args = %+v", tc.Arguments)
	}
	outer := tc.Arguments[0]
	if outer.Kind != ArgArray || len(outer.Items) != 3 {
		t.Fatalf("outer = %+v", outer)
	}
	inner := outer.Items[0]
	if inner.Kind != ArgArray || inner.SortOrder != 20 || len(inner.Items) != 2 {
		t.Fatalf("inner = %+v", inner)
	}
	if inner.Items[0].Value != "a & b AB" {
		t.Fatalf("x = %q", inner.Items[0].Value)
	}
	if inner.Items[1].Kind != ArgNull || inner.Items[1].Name != "y" {
		t.Fatalf("y = %+v", inner.Items[1])
	}
	bad := outer.Items[1]
	// quick-xml unescape fails on unknown entity → text ignored (empty).
	if bad.Value != "" || bad.SortOrder != 0 {
		t.Fatalf("bad = %+v", bad)
	}
	if num := outer.Items[2]; num.Kind != ArgString || num.Value != "42" {
		t.Fatalf("num = %+v", num)
	}
	obj := tc.Arguments[1]
	if obj.Kind != ArgObject || obj.Value != "Foo\\Bar" || obj.Shared == nil || *obj.Shared {
		t.Fatalf("obj = %+v", obj)
	}
}

func TestParseTypeAttributeFallbackAndMismatchedEnd(t *testing.T) {
	// `type` (without prefix) is used when xsi:type is missing; mismatched end
	// names are tolerated (check_end_names = false).
	config := mustParse(t, `<config>
    <type name="T">
        <arguments>
            <argument name="a" type="boolean">1</argument>
        </arguments>
    </type>
    <type name="U"><plugin name="p" disabled="true"/></typo>
</config>`)
	a := config.TypeConfigs["T"].Arguments
	if len(a) != 1 || a[0].Kind != ArgBoolean || !a[0].BoolValue {
		t.Fatalf("args = %+v", a)
	}
	ps := config.Plugins["U"]
	if len(ps) != 1 || !ps[0].Disabled || ps[0].TypeName != "" {
		t.Fatalf("plugins = %+v", ps)
	}
}

func TestParseSelfClosingTypeClearsCurrentType(t *testing.T) {
	config := mustParse(t, `<config>
    <type name="A" shared="false"/>
    <plugin name="p" type="P"/>
</config>`)
	if len(config.Plugins) != 0 {
		t.Fatalf("plugins = %+v", config.Plugins)
	}
	if config.IsShared("A") {
		t.Fatal("A should be non-shared")
	}
}

func TestParseInvalidXmlErrors(t *testing.T) {
	if _, err := ParseDiXmlBytes([]byte(`<config><type name="A"`)); err == nil {
		t.Fatal("expected error")
	}
	if _, err := ParseDiXmlImpl("/nonexistent/di.xml"); err == nil {
		t.Fatal("expected IO error")
	} else if e, ok := err.(*Error); !ok || e.Kind != ErrIo {
		t.Fatalf("err = %v", err)
	}
}

func TestMergeArrayArgumentWithoutXsiType(t *testing.T) {
	base, err := ParseDiXmlBytes([]byte(`<config><virtualType name="Grid" type="Base"><arguments>
		<argument name="columns" xsi:type="array"><item name="a" xsi:type="string">a</item></argument>
	</arguments></virtualType></config>`))
	if err != nil {
		t.Fatal(err)
	}
	extension, err := ParseDiXmlBytes([]byte(`<config><virtualType name="Grid" type="Base"><arguments>
		<argument name="columns"><item name="b" xsi:type="string">b</item></argument>
	</arguments></virtualType></config>`))
	if err != nil {
		t.Fatal(err)
	}

	for name, order := range map[string][]*DiConfig{"base first": {base, extension}, "extension first": {extension, base}} {
		arguments := MergeConfigs(order).TypeConfigs["Grid"].Arguments
		if len(arguments) != 1 || arguments[0].Kind != ArgArray || len(arguments[0].Items) != 2 {
			t.Fatalf("%s: expected one array argument with two items, got %+v", name, arguments)
		}
	}
}
