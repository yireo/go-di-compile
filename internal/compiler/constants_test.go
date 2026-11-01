package compiler

import "testing"

func TestConstantsSerdeNumberString(t *testing.T) {
	cases := map[string]string{
		"1":                    "1",
		"-5":                   "-5",
		"-0":                   "-0.0",
		"1.0":                  "1.0",
		"1.5":                  "1.5",
		"1e3":                  "1000.0",
		"0.0001":               "0.0001",
		"1e-7":                 "1e-7",
		"1.5e20":               "1.5e20",
		"18446744073709551616": "1.8446744073709552e19",
	}
	for in, want := range cases {
		got, ok := constantsSerdeNumberString(in)
		if !ok || got != want {
			t.Errorf("%s: got %q (%v), want %q", in, got, ok, want)
		}
	}
}
