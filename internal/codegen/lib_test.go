package codegen

import "testing"

func TestRenderPhpDefaultPassthrough(t *testing.T) {
	for _, in := range []string{"null", "'abc'", "[]", "123", "__json__:{bad"} {
		if got := RenderPhpDefault(in); got != in {
			t.Errorf("RenderPhpDefault(%q) = %q, want unchanged", in, got)
		}
	}
}

func TestRenderPhpDefaultJson(t *testing.T) {
	cases := map[string]string{
		`__json__:[]`:                         `[]`,
		`__json__:[1,"a",true,null]`:          `[1, 'a', true, null]`,
		`__json__:{"z":1,"a":{"b":[2.5]}}`:    `['z' => 1, 'a' => ['b' => [2.5]]]`,
		`__json__:{"k'\\":"it's \\ here"}`:    `['k\'\\' => 'it\'s \\ here']`,
		`__json__:[1.0,-0,1e2,1.5e-7,1e300]`:  `[1.0, -0.0, 100.0, 1.5e-7, 1e300]`,
		`__json__:[-5,18446744073709551615]`:  `[-5, 18446744073709551615]`,
		`__json__:[18446744073709551616]`:     `[1.8446744073709552e19]`,
		`__json__:[0.001,123456789012345678]`: `[0.001, 123456789012345678]`,
		`__json__:[1e400]`:                    `__json__:[1e400]`,
	}
	for in, want := range cases {
		if got := RenderPhpDefault(in); got != want {
			t.Errorf("RenderPhpDefault(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRyuFormat64(t *testing.T) {
	cases := map[float64]string{
		0:          "0.0",
		1:          "1.0",
		0.1:        "0.1",
		12.34:      "12.34",
		1e16:       "1e16",
		1234e13:    "1.234e16",
		123456e10:  "1234560000000000.0",
		0.00001234: "0.00001234",
		1.5e-7:     "1.5e-7",
		0.0001234:  "0.0001234",
		-2.5:       "-2.5",
	}
	for in, want := range cases {
		if got := ryuFormat64(in); got != want {
			t.Errorf("ryuFormat64(%v) = %q, want %q", in, got, want)
		}
	}
}
