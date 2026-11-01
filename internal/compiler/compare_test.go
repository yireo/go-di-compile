package compiler

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func compareTestContainsAny(items []string, sub string) bool {
	for _, c := range items {
		if strings.Contains(c, sub) {
			return true
		}
	}
	return false
}

func TestInferCategoriesIdentifiesCommonParityBuckets(t *testing.T) {
	report := &ComparableMetadataReport{
		File:     "primary|global|plugin-list.php",
		Sections: map[string]ComparableReportSummary{},
		TypeMismatchesByPair: map[string]int{
			"string|number": 12,
			"NULL|object":   2,
			"object|array":  1,
		},
		MissingPathsSample: []string{
			"arguments.AssetPreProcessor.candidates",
			"preferences.SomeType",
		},
		ExtraPathsSample: []string{"instanceTypes.SomeType"},
	}

	categories := inferComparableFixCategories(report)
	for _, want := range []string{
		"argument merge/resolution parity",
		"instanceTypes mapping parity",
		"preferences parity",
		"scalar normalization parity",
		"array/object shape parity",
		"null-container mismatch parity",
		"plugin list key/surface parity",
	} {
		if !compareTestContainsAny(categories, want) {
			t.Errorf("missing category %q in %v", want, categories)
		}
	}
}

func TestTextReportRendersExpectedSections(t *testing.T) {
	report := &ComparableMetadataReport{
		File: "adminhtml.php",
		Summary: ComparableReportSummary{
			MissingPaths:       5,
			ExtraPaths:         3,
			TypeMismatches:     2,
			ValueMismatches:    1,
			HighRiskMismatches: 1,
		},
		Sections: map[string]ComparableReportSummary{
			"arguments": {
				MissingPaths:       5,
				ExtraPaths:         1,
				TypeMismatches:     2,
				ValueMismatches:    0,
				HighRiskMismatches: 1,
			},
		},
		TypeMismatchesByPair: map[string]int{"string|number": 2},
		HighRiskMismatchesSample: []ComparableTypeMismatchSample{{
			Path:       "arguments.foo",
			TruthType:  "NULL",
			OutputType: "object",
			Pair:       "NULL|object",
		}},
		MissingPathsSample: []string{"arguments.foo"},
		ExtraPathsSample:   []string{"instanceTypes.Bar"},
		ValueMismatchesSample: []ComparableValueMismatchSample{{
			Path:   "preferences.Foo",
			Truth:  "\"A\"",
			Output: "\"B\"",
		}},
		SeverityScore: 123,
	}

	text := renderComparableMetadataReportText(report)
	for _, want := range []string{
		"file: adminhtml.php",
		"severity_score: 123",
		"top_sections:",
		"top_type_pairs:",
		"suggested_fix_categories:",
		"high_risk_samples:",
		"missing_paths_sample:",
		"extra_paths_sample:",
		"value_mismatches_sample:",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("text report missing %q:\n%s", want, text)
		}
	}
}

func TestCompareBuildComparableMetadataReport(t *testing.T) {
	archive := []byte(`{"arguments":{"A":{"x":1,"y":"2"},"B":null},"preferences":{"P":"Q"},"list":[1,2,3]}`)
	output := []byte(`{"arguments":{"A":{"x":1.0,"y":2,"z":true},"B":{}},"preferences":{"P":"R"},"list":[1,2]}`)
	report, err := buildComparableMetadataReport("global.php", archive, output)
	if err != nil {
		t.Fatal(err)
	}
	s := report.Summary
	if s.MissingPaths != 1 || s.ExtraPaths != 1 || s.TypeMismatches != 2 || s.ValueMismatches != 2 || s.HighRiskMismatches != 1 {
		t.Fatalf("unexpected summary: %+v", s)
	}
	if report.SeverityScore != 100+20+2+1+1 {
		t.Fatalf("severity = %d", report.SeverityScore)
	}
	if report.MissingPathsSample[0] != "list[2]" || report.ExtraPathsSample[0] != "arguments.A.z" {
		t.Fatalf("samples: %v %v", report.MissingPathsSample, report.ExtraPathsSample)
	}
	if report.ValueMismatchesSample[0].Output != "1.0" {
		t.Fatalf("value sample: %+v", report.ValueMismatchesSample)
	}
	js, err := comparePrettyJSON(report)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(js, "{\n  \"file\": \"global.php\",\n  \"summary\": {\n    \"missing_paths\": 1,") {
		t.Fatalf("json:\n%s", js)
	}
	if !strings.Contains(js, "\"type_mismatches_by_pair\": {\n    \"NULL|object\": 1,\n    \"string|number\": 1\n  }") {
		t.Fatalf("json pairs:\n%s", js)
	}
}

func TestCompareHelpers(t *testing.T) {
	cases := map[string]string{"": "root", "[0].a": "list", "arguments.Foo": "arguments", "a[1].b": "a", ".x": "root"}
	for in, want := range cases {
		if got := sectionFromPath(in); got != want {
			t.Errorf("sectionFromPath(%q) = %q, want %q", in, got, want)
		}
	}
	if comparableMetadataStem(`a/b\c.php`) != "comparable_a__b__c.php" {
		t.Error("stem")
	}
	for in, want := range map[float64]string{100: "100.0", 1.5: "1.5", 1e25: "1e25", 1.5e-7: "1.5e-7", 0.001: "0.001", -2.25: "-2.25"} {
		if got := formatRyuF64(in); got != want {
			t.Errorf("formatRyuF64(%v) = %q, want %q", in, got, want)
		}
	}
}

func TestCompareAgainstArchiveDiffsAndReports(t *testing.T) {
	php, err := exec.LookPath("php")
	if err != nil {
		t.Skip("php not available")
	}
	root := t.TempDir()
	write := func(rel, content string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("archive/_code/A/Same.php", "same")
	write("archive/_code/A/Changed.php", "one")
	write("archive/_code/Missing.php", "x")
	write("archive/_metadata/global.php", "<?php return ['b' => 1, 'a' => [1, 2]];")
	write("out/code/A/Same.php", "same")
	write("out/code/A/Changed.php", "two")
	write("out/code/Extra.php", "x")
	write("out/metadata/global.php", "<?php return ['a' => [1], 'b' => '1'];")

	report := filepath.Join(root, "report")
	summary, err := compareAgainstArchive(filepath.Join(root, "out"), filepath.Join(root, "archive"), report, php)
	if err != nil {
		t.Fatal(err)
	}
	if summary.CodeMissing != 1 || summary.CodeExtra != 1 || summary.CodeChanged != 1 || summary.MetadataChanged != 1 || summary.isClean() {
		t.Fatalf("summary: %+v", summary)
	}
	b, _ := os.ReadFile(filepath.Join(report, "code.changed.txt"))
	if string(b) != "A/Changed.php\n" {
		t.Fatalf("code.changed.txt = %q", b)
	}
	b, _ = os.ReadFile(filepath.Join(report, "summary.json"))
	want := "{\n  \"code_missing\": 1,\n  \"code_extra\": 1,\n  \"code_changed\": 1,\n  \"metadata_missing\": 0,\n  \"metadata_extra\": 0,\n  \"metadata_changed\": 1\n}"
	if string(b) != want {
		t.Fatalf("summary.json = %q", b)
	}
	b, _ = os.ReadFile(filepath.Join(report, "comparable_metadata", "manifest.txt"))
	if !strings.HasPrefix(string(b), "global.php\tcomparable_global.php\t") {
		t.Fatalf("manifest = %q", b)
	}
	b, _ = os.ReadFile(filepath.Join(report, "comparable_metadata", "comparable_global.php_report.txt"))
	if !strings.Contains(string(b), "missing_paths: 1") || !strings.Contains(string(b), "type_mismatches: 1") {
		t.Fatalf("text report:\n%s", b)
	}
}
