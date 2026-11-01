package ojson

import "testing"

func TestRoundTripPreservesKeyOrder(t *testing.T) {
	in := `{"z":1,"a":[true,null,"x<y&z"],"m":{"b":2.50,"a":-1e3}}`
	v, err := ParseString(in)
	if err != nil {
		t.Fatal(err)
	}
	if got := v.String(); got != in {
		t.Fatalf("got %s want %s", got, in)
	}
	if v.Keys[0] != "z" || v.Keys[1] != "a" || v.Keys[2] != "m" {
		t.Fatalf("key order lost: %v", v.Keys)
	}
}

func TestMarshalIndent(t *testing.T) {
	v := NewObject()
	v.Set("files", NewObject())
	v.Get("files").Set("/a", NewString("h"))
	v.Set("list", NewArray(NewNumber("1"), NewArray()))
	want := "{\n  \"files\": {\n    \"/a\": \"h\"\n  },\n  \"list\": [\n    1,\n    []\n  ]\n}"
	if got := string(MarshalIndent(v)); got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestAccessors(t *testing.T) {
	v, err := ParseString(`{"s":"x","b":true,"n":42,"f":1.5}`)
	if err != nil {
		t.Fatal(err)
	}
	if s, ok := v.Get("s").AsString(); !ok || s != "x" {
		t.Fatal("AsString")
	}
	if b, ok := v.Get("b").AsBool(); !ok || !b {
		t.Fatal("AsBool")
	}
	if n, ok := v.Get("n").AsInt64(); !ok || n != 42 {
		t.Fatal("AsInt64")
	}
	if v.Get("f").IsI64() {
		t.Fatal("1.5 is not i64")
	}
	if !v.Get("missing").IsNull() {
		t.Fatal("missing should be null")
	}
}

func TestRejectsTrailingData(t *testing.T) {
	if _, err := ParseString(`1 2`); err == nil {
		t.Fatal("expected error")
	}
}
