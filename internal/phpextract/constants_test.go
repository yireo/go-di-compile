package phpextract

import "testing"

func scanConsts(src string) map[string]string {
	out := map[string]string{}
	newConstScanner([]byte(src)).scan(out)
	return out
}

func TestExtractsSingleAndDoubleQuotedConstants(t *testing.T) {
	out := scanConsts(`
            <?php
            class C {
                const FOO = 'bar';
                const BAZ = "qux";
            }
        `)
	if out["FOO"] != "bar" || out["BAZ"] != "qux" {
		t.Fatalf("got %v", out)
	}
}

func TestIgnoresNonStringConstantsAndComments(t *testing.T) {
	out := scanConsts(`
            <?php
            // const COMMENTED = 'x';
            /* const BLOCK = "y"; */
            class C {
                const NUM = 42;
                const BOOL = true;
                const ARR = [];
                const OK = 'good';
            }
        `)
	if len(out) != 1 || out["OK"] != "good" {
		t.Fatalf("got %v", out)
	}
}

func TestHandlesEscapedQuotes(t *testing.T) {
	out := scanConsts(`
            <?php
            class C {
                const A = 'it\'s';
                const B = "a\"b";
            }
        `)
	if out["A"] != "it's" || out["B"] != "a\"b" {
		t.Fatalf("got %v", out)
	}
}

func TestSkipsInterpolatedDoubleQuotedConstants(t *testing.T) {
	out := scanConsts(`
            <?php
            class C {
                const BAD1 = "foo $bar";
                const BAD2 = "{$bar}";
                const GOOD = "plain";
            }
        `)
	if out["GOOD"] != "plain" {
		t.Fatalf("got %v", out)
	}
	if _, ok := out["BAD1"]; ok {
		t.Fatal("BAD1 present")
	}
	if _, ok := out["BAD2"]; ok {
		t.Fatal("BAD2 present")
	}
}

func TestMissingFileReturnsEmptyMap(t *testing.T) {
	out := ExtractStringConstants("/tmp/does-not-exist-constants.php")
	if len(out) != 0 {
		t.Fatalf("got %v", out)
	}
}
