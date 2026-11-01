package compiler

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/yireo/go-di-compile/internal/ojson"
	"github.com/yireo/go-di-compile/internal/par"
)

type ArchiveCompareSummary struct {
	CodeMissing     int `json:"code_missing"`
	CodeExtra       int `json:"code_extra"`
	CodeChanged     int `json:"code_changed"`
	MetadataMissing int `json:"metadata_missing"`
	MetadataExtra   int `json:"metadata_extra"`
	MetadataChanged int `json:"metadata_changed"`
}

func (s ArchiveCompareSummary) isClean() bool {
	return s.CodeMissing == 0 &&
		s.CodeExtra == 0 &&
		s.CodeChanged == 0 &&
		s.MetadataMissing == 0 &&
		s.MetadataExtra == 0 &&
		s.MetadataChanged == 0
}

type RelativeDiff struct {
	Missing []string
	Extra   []string
	Changed []string
}

// comparePrettyJSON mirrors serde_json::to_string_pretty for plain structs:
// two-space indentation, no HTML escaping, no trailing newline.
func comparePrettyJSON(v any) (string, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func compareIsDir(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func compareAgainstArchive(outputRoot, archiveRoot, reportDir, phpBin string) (ArchiveCompareSummary, error) {
	archiveCode := filepath.Join(archiveRoot, "_code")
	archiveMetadata := filepath.Join(archiveRoot, "_metadata")
	if !compareIsDir(archiveCode) {
		return ArchiveCompareSummary{}, fmt.Errorf("archive code dir not found: %s: %w", archiveCode, fs.ErrNotExist)
	}
	if !compareIsDir(archiveMetadata) {
		return ArchiveCompareSummary{}, fmt.Errorf("archive metadata dir not found: %s: %w", archiveMetadata, fs.ErrNotExist)
	}

	outputCode := filepath.Join(outputRoot, "code")
	outputMetadata := filepath.Join(outputRoot, "metadata")

	codeDiff, err := diffRelativeFiles(archiveCode, outputCode)
	if err != nil {
		return ArchiveCompareSummary{}, err
	}
	metadataDiff, err := diffRelativeFiles(archiveMetadata, outputMetadata)
	if err != nil {
		return ArchiveCompareSummary{}, err
	}

	if err := os.MkdirAll(reportDir, 0o755); err != nil {
		return ArchiveCompareSummary{}, err
	}
	lists := []struct {
		name  string
		lines []string
	}{
		{"code.missing.txt", codeDiff.Missing},
		{"code.extra.txt", codeDiff.Extra},
		{"code.changed.txt", codeDiff.Changed},
		{"metadata.missing.txt", metadataDiff.Missing},
		{"metadata.extra.txt", metadataDiff.Extra},
		{"metadata.changed.txt", metadataDiff.Changed},
	}
	for _, l := range lists {
		if err := writeDiffList(filepath.Join(reportDir, l.name), l.lines); err != nil {
			return ArchiveCompareSummary{}, err
		}
	}
	if err := writeComparableMetadataReports(archiveMetadata, outputMetadata, reportDir, phpBin); err != nil {
		return ArchiveCompareSummary{}, err
	}

	summary := ArchiveCompareSummary{
		CodeMissing:     len(codeDiff.Missing),
		CodeExtra:       len(codeDiff.Extra),
		CodeChanged:     len(codeDiff.Changed),
		MetadataMissing: len(metadataDiff.Missing),
		MetadataExtra:   len(metadataDiff.Extra),
		MetadataChanged: len(metadataDiff.Changed),
	}
	summaryJSON, err := comparePrettyJSON(summary)
	if err != nil {
		summaryJSON = "{}"
	}
	if err := os.WriteFile(filepath.Join(reportDir, "summary.json"), []byte(summaryJSON), 0o644); err != nil {
		return ArchiveCompareSummary{}, err
	}

	return summary, nil
}

func writeComparableMetadataReports(archiveMetadataDir, outputMetadataDir, reportDir, phpBin string) error {
	archiveFiles, err := collectRelativeFiles(archiveMetadataDir)
	if err != nil {
		return err
	}
	outputFiles, err := collectRelativeFiles(outputMetadataDir)
	if err != nil {
		return err
	}
	common := make([]string, 0)
	for rel := range archiveFiles {
		if _, ok := outputFiles[rel]; ok {
			common = append(common, rel)
		}
	}
	sort.Strings(common)

	comparableDir := filepath.Join(reportDir, "comparable_metadata")
	if err := os.MkdirAll(comparableDir, 0o755); err != nil {
		return err
	}

	// Parallelize: each file requires two `php -r` subprocess spawns (archive + output).
	type lineResult struct {
		line string
		err  error
	}
	manifestLines := par.Map(common, func(rel string) lineResult {
		archiveSrc := filepath.Join(archiveMetadataDir, rel)
		outputSrc := filepath.Join(outputMetadataDir, rel)
		stem := comparableMetadataStem(rel)
		archiveDst := filepath.Join(comparableDir, stem+".archive.json")
		outputDst := filepath.Join(comparableDir, stem+".output.json")
		archiveJSON, err := normalizeMetadataToJSONBytes(archiveSrc, phpBin)
		if err != nil {
			return lineResult{err: err}
		}
		outputJSON, err := normalizeMetadataToJSONBytes(outputSrc, phpBin)
		if err != nil {
			return lineResult{err: err}
		}
		if err := os.WriteFile(archiveDst, archiveJSON, 0o644); err != nil {
			return lineResult{err: err}
		}
		if err := os.WriteFile(outputDst, outputJSON, 0o644); err != nil {
			return lineResult{err: err}
		}

		report, err := buildComparableMetadataReport(rel, archiveJSON, outputJSON)
		if err != nil {
			return lineResult{err: err}
		}
		reportJSON, err := comparePrettyJSON(report)
		if err != nil {
			reportJSON = "{\"error\":\"serialize\"}"
		}
		reportDst := filepath.Join(comparableDir, stem+"_report.json")
		if err := os.WriteFile(reportDst, []byte(reportJSON), 0o644); err != nil {
			return lineResult{err: err}
		}
		textReport := renderComparableMetadataReportText(report)
		textReportDst := filepath.Join(comparableDir, stem+"_report.txt")
		if err := os.WriteFile(textReportDst, []byte(textReport), 0o644); err != nil {
			return lineResult{err: err}
		}

		return lineResult{line: fmt.Sprintf(
			"%s\t%s\t%s.archive.json\t%s.output.json\t%s_report.json\t%s_report.txt\n",
			rel, stem, stem, stem, stem, stem,
		)}
	})

	// Preserve original sorted order in the manifest; collect errors.
	var manifest strings.Builder
	for _, l := range manifestLines {
		if l.err != nil {
			return l.err
		}
		manifest.WriteString(l.line)
	}
	return os.WriteFile(filepath.Join(comparableDir, "manifest.txt"), []byte(manifest.String()), 0o644)
}

func comparableMetadataStem(rel string) string {
	safe := strings.NewReplacer("/", "__", "\\", "__").Replace(rel)
	return "comparable_" + safe
}

const normalizeMetadataScript = `
$file = $argv[1] ?? '';
if ($file === '' || !is_file($file)) {
    fwrite(STDERR, "missing metadata file\n");
    exit(2);
}
$data = include $file;
$normalize = function ($value) use (&$normalize) {
    if (!is_array($value)) {
        return $value;
    }
    if (array_is_list($value)) {
        $out = [];
        foreach ($value as $item) {
            $out[] = $normalize($item);
        }
        return $out;
    }
    $keys = array_keys($value);
    usort($keys, function ($a, $b) {
        return strcmp((string)$a, (string)$b);
    });
    $out = [];
    foreach ($keys as $key) {
        $out[$key] = $normalize($value[$key]);
    }
    return $out;
};
$normalized = $normalize($data);
$json = json_encode(
    $normalized,
    JSON_PRETTY_PRINT | JSON_UNESCAPED_SLASHES | JSON_UNESCAPED_UNICODE
);
if ($json === false) {
    fwrite(STDERR, "json_encode failed\n");
    exit(3);
}
echo $json, "\n";
`

func normalizeMetadataToJSONBytes(src, phpBin string) ([]byte, error) {
	cmd := exec.Command(phpBin, "-r", normalizeMetadataScript, src)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return nil, err
		}
		return nil, fmt.Errorf("failed to normalize metadata %s: %s", src, strings.TrimSpace(strings.ToValidUTF8(stderr.String(), "\uFFFD")))
	}
	return stdout.Bytes(), nil
}

// Rust uses BTreeMap for Sections/TypeMismatchesByPair; encoding/json sorts map
// keys bytewise, which matches String's Ord.
type ComparableMetadataReport struct {
	File                     string                             `json:"file"`
	Summary                  ComparableReportSummary            `json:"summary"`
	Sections                 map[string]ComparableReportSummary `json:"sections"`
	TypeMismatchesByPair     map[string]int                     `json:"type_mismatches_by_pair"`
	HighRiskMismatchesSample []ComparableTypeMismatchSample     `json:"high_risk_mismatches_sample"`
	MissingPathsSample       []string                           `json:"missing_paths_sample"`
	ExtraPathsSample         []string                           `json:"extra_paths_sample"`
	ValueMismatchesSample    []ComparableValueMismatchSample    `json:"value_mismatches_sample"`
	SeverityScore            uint64                             `json:"severity_score"`
}

type ComparableReportSummary struct {
	MissingPaths       int `json:"missing_paths"`
	ExtraPaths         int `json:"extra_paths"`
	TypeMismatches     int `json:"type_mismatches"`
	ValueMismatches    int `json:"value_mismatches"`
	HighRiskMismatches int `json:"high_risk_mismatches"`
}

type ComparableTypeMismatchSample struct {
	Path       string `json:"path"`
	TruthType  string `json:"truth_type"`
	OutputType string `json:"output_type"`
	Pair       string `json:"pair"`
}

type ComparableValueMismatchSample struct {
	Path   string `json:"path"`
	Truth  string `json:"truth"`
	Output string `json:"output"`
}

type ComparableReportAccumulator struct {
	Summary                  ComparableReportSummary
	Sections                 map[string]*ComparableReportSummary
	TypeMismatchesByPair     map[string]int
	HighRiskMismatchesSample []ComparableTypeMismatchSample
	MissingPathsSample       []string
	ExtraPathsSample         []string
	ValueMismatchesSample    []ComparableValueMismatchSample
}

func newComparableReportAccumulator() *ComparableReportAccumulator {
	return &ComparableReportAccumulator{
		Sections:                 map[string]*ComparableReportSummary{},
		TypeMismatchesByPair:     map[string]int{},
		HighRiskMismatchesSample: []ComparableTypeMismatchSample{},
		MissingPathsSample:       []string{},
		ExtraPathsSample:         []string{},
		ValueMismatchesSample:    []ComparableValueMismatchSample{},
	}
}

func buildComparableMetadataReport(file string, archiveJSON, outputJSON []byte) (*ComparableMetadataReport, error) {
	truth, err := ojson.Parse(archiveJSON)
	if err != nil {
		return nil, fmt.Errorf("failed to parse archive comparable json for %s: %v", file, err)
	}
	ours, err := ojson.Parse(outputJSON)
	if err != nil {
		return nil, fmt.Errorf("failed to parse output comparable json for %s: %v", file, err)
	}

	acc := newComparableReportAccumulator()
	compareJSONValues(truth, ours, "", acc)
	severityScore := uint64(acc.Summary.HighRiskMismatches)*100 +
		uint64(acc.Summary.TypeMismatches)*10 +
		uint64(acc.Summary.ValueMismatches) +
		uint64(acc.Summary.MissingPaths) +
		uint64(acc.Summary.ExtraPaths)

	sections := make(map[string]ComparableReportSummary, len(acc.Sections))
	for k, v := range acc.Sections {
		sections[k] = *v
	}
	typeMismatchesByPair := make(map[string]int, len(acc.TypeMismatchesByPair))
	for k, v := range acc.TypeMismatchesByPair {
		typeMismatchesByPair[k] = v
	}

	return &ComparableMetadataReport{
		File:                     file,
		Summary:                  acc.Summary,
		Sections:                 sections,
		TypeMismatchesByPair:     typeMismatchesByPair,
		HighRiskMismatchesSample: acc.HighRiskMismatchesSample,
		MissingPathsSample:       acc.MissingPathsSample,
		ExtraPathsSample:         acc.ExtraPathsSample,
		ValueMismatchesSample:    acc.ValueMismatchesSample,
		SeverityScore:            severityScore,
	}, nil
}

func compareJSONValues(truth, ours *ojson.Value, path string, acc *ComparableReportAccumulator) {
	const sampleLimit = 200

	truthTy := jsonTypeName(truth)
	oursTy := jsonTypeName(ours)
	if truthTy != oursTy {
		pair := truthTy + "|" + oursTy
		acc.Summary.TypeMismatches++
		incrementSection(acc, path, func(s *ComparableReportSummary) { s.TypeMismatches++ })
		acc.TypeMismatchesByPair[pair]++
		highRisk := isHighRiskPair(truthTy, oursTy)
		if highRisk {
			acc.Summary.HighRiskMismatches++
			incrementSection(acc, path, func(s *ComparableReportSummary) { s.HighRiskMismatches++ })
			if len(acc.HighRiskMismatchesSample) < sampleLimit {
				acc.HighRiskMismatchesSample = append(acc.HighRiskMismatchesSample, ComparableTypeMismatchSample{
					Path:       path,
					TruthType:  truthTy,
					OutputType: oursTy,
					Pair:       pair,
				})
			}
		}
		return
	}

	switch {
	case truth.Kind == ojson.Object && ours.Kind == ojson.Object:
		for _, k := range truth.Keys {
			tv := truth.Fields[k]
			childPath := joinObjectPath(path, k)
			if ov, ok := ours.Fields[k]; ok {
				compareJSONValues(tv, ov, childPath, acc)
			} else {
				acc.Summary.MissingPaths++
				incrementSection(acc, childPath, func(s *ComparableReportSummary) { s.MissingPaths++ })
				if len(acc.MissingPathsSample) < sampleLimit {
					acc.MissingPathsSample = append(acc.MissingPathsSample, childPath)
				}
			}
		}
		for _, k := range ours.Keys {
			if _, ok := truth.Fields[k]; !ok {
				childPath := joinObjectPath(path, k)
				acc.Summary.ExtraPaths++
				incrementSection(acc, childPath, func(s *ComparableReportSummary) { s.ExtraPaths++ })
				if len(acc.ExtraPathsSample) < sampleLimit {
					acc.ExtraPathsSample = append(acc.ExtraPathsSample, childPath)
				}
			}
		}
	case truth.Kind == ojson.Array && ours.Kind == ojson.Array:
		t, o := truth.Arr, ours.Arr
		shared := len(t)
		if len(o) < shared {
			shared = len(o)
		}
		for idx := 0; idx < shared; idx++ {
			childPath := joinArrayPath(path, idx)
			compareJSONValues(t[idx], o[idx], childPath, acc)
		}
		for idx := shared; idx < len(t); idx++ {
			childPath := joinArrayPath(path, idx)
			acc.Summary.MissingPaths++
			incrementSection(acc, childPath, func(s *ComparableReportSummary) { s.MissingPaths++ })
			if len(acc.MissingPathsSample) < sampleLimit {
				acc.MissingPathsSample = append(acc.MissingPathsSample, childPath)
			}
		}
		for idx := shared; idx < len(o); idx++ {
			childPath := joinArrayPath(path, idx)
			acc.Summary.ExtraPaths++
			incrementSection(acc, childPath, func(s *ComparableReportSummary) { s.ExtraPaths++ })
			if len(acc.ExtraPathsSample) < sampleLimit {
				acc.ExtraPathsSample = append(acc.ExtraPathsSample, childPath)
			}
		}
	default:
		if !jsonScalarEqual(truth, ours) {
			acc.Summary.ValueMismatches++
			incrementSection(acc, path, func(s *ComparableReportSummary) { s.ValueMismatches++ })
			if len(acc.ValueMismatchesSample) < sampleLimit {
				acc.ValueMismatchesSample = append(acc.ValueMismatchesSample, ComparableValueMismatchSample{
					Path:   path,
					Truth:  compactJSONValue(truth),
					Output: compactJSONValue(ours),
				})
			}
		}
	}
}

// serdeNumber models serde_json::Number (without arbitrary_precision):
// PosInt(u64) / NegInt(i64) / Float(f64).
type serdeNumber struct {
	kind int // 0 = PosInt, 1 = NegInt, 2 = Float
	u    uint64
	i    int64
	f    float64
}

func parseSerdeNumber(lit string) serdeNumber {
	if !strings.ContainsAny(lit, ".eE") {
		if strings.HasPrefix(lit, "-") {
			if i, err := strconv.ParseInt(lit, 10, 64); err == nil {
				if i == 0 {
					// serde_json parses "-0" as a float (-0.0).
					return serdeNumber{kind: 2, f: math.Copysign(0, -1)}
				}
				return serdeNumber{kind: 1, i: i}
			}
		} else if u, err := strconv.ParseUint(lit, 10, 64); err == nil {
			return serdeNumber{kind: 0, u: u}
		}
	}
	f, _ := strconv.ParseFloat(lit, 64)
	return serdeNumber{kind: 2, f: f}
}

// jsonScalarEqual mirrors serde_json::Value PartialEq for same-typed scalars.
func jsonScalarEqual(a, b *ojson.Value) bool {
	switch a.Kind {
	case ojson.Null:
		return b.Kind == ojson.Null
	case ojson.Bool:
		return a.Bool == b.Bool
	case ojson.String:
		return a.Str == b.Str
	case ojson.Number:
		return parseSerdeNumber(a.Num) == parseSerdeNumber(b.Num)
	}
	return string(ojson.Marshal(a)) == string(ojson.Marshal(b))
}

func incrementSection(acc *ComparableReportAccumulator, path string, f func(*ComparableReportSummary)) {
	key := sectionFromPath(path)
	entry, ok := acc.Sections[key]
	if !ok {
		entry = &ComparableReportSummary{}
		acc.Sections[key] = entry
	}
	f(entry)
}

func sectionFromPath(path string) string {
	if path == "" {
		return "root"
	}
	if strings.HasPrefix(path, "[") {
		return "list"
	}
	first := strings.SplitN(path, ".", 2)[0]
	first = strings.SplitN(first, "[", 2)[0]
	if first == "" {
		return "root"
	}
	return first
}

func joinObjectPath(parent, key string) string {
	if parent == "" {
		return key
	}
	return parent + "." + key
}

func joinArrayPath(parent string, index int) string {
	if parent == "" {
		return fmt.Sprintf("[%d]", index)
	}
	return fmt.Sprintf("%s[%d]", parent, index)
}

func jsonTypeName(v *ojson.Value) string {
	if v == nil {
		return "NULL"
	}
	switch v.Kind {
	case ojson.Bool:
		return "boolean"
	case ojson.Number:
		return "number"
	case ojson.String:
		return "string"
	case ojson.Array:
		return "array"
	case ojson.Object:
		return "object"
	}
	return "NULL"
}

func isHighRiskPair(truthTy, oursTy string) bool {
	truthContainer := truthTy == "array" || truthTy == "object"
	oursContainer := oursTy == "array" || oursTy == "object"
	if truthContainer != oursContainer {
		return true
	}
	switch truthTy + "|" + oursTy {
	case "NULL|array", "array|NULL", "NULL|object", "object|NULL":
		return true
	}
	return false
}

// serdeCompactJSON mirrors serde_json::to_string: like ojson.Marshal, but
// numbers are re-serialized the way serde_json formats them (floats via ryu).
func serdeCompactJSON(v *ojson.Value) string {
	if v == nil {
		return "null"
	}
	switch v.Kind {
	case ojson.Number:
		return formatSerdeNumber(v.Num)
	case ojson.Array:
		var b strings.Builder
		b.WriteByte('[')
		for i, item := range v.Arr {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(serdeCompactJSON(item))
		}
		b.WriteByte(']')
		return b.String()
	case ojson.Object:
		var b strings.Builder
		b.WriteByte('{')
		for i, k := range v.Keys {
			if i > 0 {
				b.WriteByte(',')
			}
			b.Write(ojson.Marshal(ojson.NewString(k)))
			b.WriteByte(':')
			b.WriteString(serdeCompactJSON(v.Fields[k]))
		}
		b.WriteByte('}')
		return b.String()
	}
	return string(ojson.Marshal(v))
}

func formatSerdeNumber(lit string) string {
	n := parseSerdeNumber(lit)
	switch n.kind {
	case 0:
		return strconv.FormatUint(n.u, 10)
	case 1:
		return strconv.FormatInt(n.i, 10)
	}
	return formatRyuF64(n.f)
}

// formatRyuF64 reproduces ryu::Buffer::format_finite (used by serde_json);
// non-finite values serialize as null in serde_json.
func formatRyuF64(f float64) string {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return "null"
	}
	neg := math.Signbit(f)
	if f == 0 {
		if neg {
			return "-0.0"
		}
		return "0.0"
	}
	// Shortest round-trip digits in scientific form: d.ddde±XX
	sci := strconv.FormatFloat(math.Abs(f), 'e', -1, 64)
	mant, expStr, _ := strings.Cut(sci, "e")
	digits := strings.Replace(mant, ".", "", 1)
	e10, _ := strconv.Atoi(expStr)
	length := len(digits)
	k := e10 - (length - 1)
	kk := length + k

	var b strings.Builder
	if neg {
		b.WriteByte('-')
	}
	switch {
	case 0 <= k && kk <= 16:
		b.WriteString(digits)
		b.WriteString(strings.Repeat("0", k))
		b.WriteString(".0")
	case 0 < kk && kk <= 16:
		b.WriteString(digits[:kk])
		b.WriteByte('.')
		b.WriteString(digits[kk:])
	case -5 < kk && kk <= 0:
		b.WriteString("0.")
		b.WriteString(strings.Repeat("0", -kk))
		b.WriteString(digits)
	case length == 1:
		b.WriteString(digits)
		b.WriteByte('e')
		b.WriteString(strconv.Itoa(kk - 1))
	default:
		b.WriteString(digits[:1])
		b.WriteByte('.')
		b.WriteString(digits[1:])
		b.WriteByte('e')
		b.WriteString(strconv.Itoa(kk - 1))
	}
	return b.String()
}

func compactJSONValue(v *ojson.Value) string {
	const limit = 220
	raw := serdeCompactJSON(v)
	if len(raw) <= limit {
		return raw
	}
	// Rust slices bytes (&raw[..LIMIT]) and would panic on a non-char boundary;
	// back off to the previous UTF-8 boundary instead.
	cut := limit
	for cut > 0 && !utf8.RuneStart(raw[cut]) {
		cut--
	}
	return raw[:cut] + "..."
}

func renderComparableMetadataReportText(report *ComparableMetadataReport) string {
	const topN = 10
	const sampleN = 20

	var out strings.Builder
	fmt.Fprintf(&out, "file: %s\n", report.File)
	fmt.Fprintf(&out, "severity_score: %d\n", report.SeverityScore)
	out.WriteString("summary:\n")
	fmt.Fprintf(&out, "  missing_paths: %d\n", report.Summary.MissingPaths)
	fmt.Fprintf(&out, "  extra_paths: %d\n", report.Summary.ExtraPaths)
	fmt.Fprintf(&out, "  type_mismatches: %d\n", report.Summary.TypeMismatches)
	fmt.Fprintf(&out, "  value_mismatches: %d\n", report.Summary.ValueMismatches)
	fmt.Fprintf(&out, "  high_risk_mismatches: %d\n", report.Summary.HighRiskMismatches)

	sectionKeys := make([]string, 0, len(report.Sections))
	for k := range report.Sections {
		sectionKeys = append(sectionKeys, k)
	}
	sort.Slice(sectionKeys, func(i, j int) bool {
		sa := sectionWeight(report.Sections[sectionKeys[i]])
		sb := sectionWeight(report.Sections[sectionKeys[j]])
		if sa != sb {
			return sa > sb
		}
		return sectionKeys[i] < sectionKeys[j]
	})
	out.WriteString("top_sections:\n")
	for i, section := range sectionKeys {
		if i >= topN {
			break
		}
		stats := report.Sections[section]
		fmt.Fprintf(&out, "  - %s: missing=%d, extra=%d, type=%d, value=%d, high_risk=%d\n",
			section,
			stats.MissingPaths,
			stats.ExtraPaths,
			stats.TypeMismatches,
			stats.ValueMismatches,
			stats.HighRiskMismatches,
		)
	}

	pairKeys := make([]string, 0, len(report.TypeMismatchesByPair))
	for k := range report.TypeMismatchesByPair {
		pairKeys = append(pairKeys, k)
	}
	sort.Slice(pairKeys, func(i, j int) bool {
		va := report.TypeMismatchesByPair[pairKeys[i]]
		vb := report.TypeMismatchesByPair[pairKeys[j]]
		if va != vb {
			return va > vb
		}
		return pairKeys[i] < pairKeys[j]
	})
	out.WriteString("top_type_pairs:\n")
	for i, pair := range pairKeys {
		if i >= topN {
			break
		}
		fmt.Fprintf(&out, "  - %s: %d\n", pair, report.TypeMismatchesByPair[pair])
	}

	suggestions := inferComparableFixCategories(report)
	out.WriteString("suggested_fix_categories:\n")
	if len(suggestions) == 0 {
		out.WriteString("  - none\n")
	} else {
		for _, suggestion := range suggestions {
			fmt.Fprintf(&out, "  - %s\n", suggestion)
		}
	}

	out.WriteString("high_risk_samples:\n")
	for i, sample := range report.HighRiskMismatchesSample {
		if i >= sampleN {
			break
		}
		fmt.Fprintf(&out, "  - %s [%s -> %s]\n", sample.Path, sample.TruthType, sample.OutputType)
	}
	out.WriteString("missing_paths_sample:\n")
	for i, path := range report.MissingPathsSample {
		if i >= sampleN {
			break
		}
		fmt.Fprintf(&out, "  - %s\n", path)
	}
	out.WriteString("extra_paths_sample:\n")
	for i, path := range report.ExtraPathsSample {
		if i >= sampleN {
			break
		}
		fmt.Fprintf(&out, "  - %s\n", path)
	}
	out.WriteString("value_mismatches_sample:\n")
	for i, sample := range report.ValueMismatchesSample {
		if i >= sampleN {
			break
		}
		fmt.Fprintf(&out, "  - %s [truth=%s, output=%s]\n", sample.Path, sample.Truth, sample.Output)
	}

	return out.String()
}

func sectionWeight(summary ComparableReportSummary) uint64 {
	return uint64(summary.HighRiskMismatches)*100 +
		uint64(summary.TypeMismatches)*10 +
		uint64(summary.ValueMismatches) +
		uint64(summary.MissingPaths) +
		uint64(summary.ExtraPaths)
}

func inferComparableFixCategories(report *ComparableMetadataReport) []string {
	categories := map[string]struct{}{}
	anyPathPrefix := func(prefix string) bool {
		for _, p := range report.MissingPathsSample {
			if strings.HasPrefix(p, prefix) {
				return true
			}
		}
		for _, p := range report.ExtraPathsSample {
			if strings.HasPrefix(p, prefix) {
				return true
			}
		}
		return false
	}
	anyPair := func(pairs ...string) bool {
		for _, p := range pairs {
			if _, ok := report.TypeMismatchesByPair[p]; ok {
				return true
			}
		}
		return false
	}
	if anyPathPrefix("arguments.") {
		categories["argument merge/resolution parity (arguments.* drift)"] = struct{}{}
	}
	if anyPathPrefix("instanceTypes.") {
		categories["instanceTypes mapping parity (virtual/interceptor target resolution)"] = struct{}{}
	}
	if anyPathPrefix("preferences.") {
		categories["preferences parity (owner -> resolved type alignment)"] = struct{}{}
	}
	if anyPair("string|number", "number|string") {
		categories["scalar normalization parity (numeric string vs numeric value)"] = struct{}{}
	}
	if anyPair("object|array", "array|object") {
		categories["array/object shape parity (list vs associative map normalization)"] = struct{}{}
	}
	if anyPair("NULL|object", "object|NULL", "NULL|array", "array|NULL") {
		categories["null-container mismatch parity (missing node vs explicit null/collection)"] = struct{}{}
	}
	if strings.Contains(report.File, "plugin-list.php") {
		categories["plugin list key/surface parity (method key expansion and owner coverage)"] = struct{}{}
	}
	if report.File == "interception.php" {
		categories["interception registry parity (interceptor set and plugin owner aggregation)"] = struct{}{}
	}
	out := make([]string, 0, len(categories))
	for c := range categories {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

func diffRelativeFiles(archiveDir, outputDir string) (*RelativeDiff, error) {
	archiveFiles, err := collectRelativeFiles(archiveDir)
	if err != nil {
		return nil, err
	}
	outputFiles, err := collectRelativeFiles(outputDir)
	if err != nil {
		return nil, err
	}

	missing := []string{}
	extra := []string{}
	changed := []string{}
	for rel := range archiveFiles {
		if _, ok := outputFiles[rel]; !ok {
			missing = append(missing, rel)
		}
	}
	for rel := range outputFiles {
		if _, ok := archiveFiles[rel]; !ok {
			extra = append(extra, rel)
		}
	}
	for rel := range archiveFiles {
		if _, ok := outputFiles[rel]; !ok {
			continue
		}
		differ, err := filesDiffer(filepath.Join(archiveDir, rel), filepath.Join(outputDir, rel))
		if err != nil {
			return nil, err
		}
		if differ {
			changed = append(changed, rel)
		}
	}

	sort.Strings(missing)
	sort.Strings(extra)
	sort.Strings(changed)

	return &RelativeDiff{Missing: missing, Extra: extra, Changed: changed}, nil
}

func collectRelativeFiles(root string) (map[string]struct{}, error) {
	out := map[string]struct{}{}
	if _, err := os.Stat(root); err != nil {
		return out, nil
	}

	stack := []string{root}
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		entries, err := os.ReadDir(dir)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			path := filepath.Join(dir, entry.Name())
			mode := entry.Type()
			if mode.IsDir() {
				stack = append(stack, path)
				continue
			}
			if !mode.IsRegular() {
				continue
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				rel = path
			}
			out[strings.ReplaceAll(filepath.ToSlash(rel), "\\", "/")] = struct{}{}
		}
	}

	return out, nil
}

func writeDiffList(path string, lines []string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var content strings.Builder
	for _, line := range lines {
		content.WriteString(line)
		content.WriteByte('\n')
	}
	return os.WriteFile(path, []byte(content.String()), 0o644)
}

func filesDiffer(left, right string) (bool, error) {
	leftMeta, err := os.Stat(left)
	if err != nil {
		return false, err
	}
	rightMeta, err := os.Stat(right)
	if err != nil {
		return false, err
	}
	if leftMeta.Size() != rightMeta.Size() {
		return true, nil
	}
	leftBytes, err := os.ReadFile(left)
	if err != nil {
		return false, err
	}
	rightBytes, err := os.ReadFile(right)
	if err != nil {
		return false, err
	}
	return !bytes.Equal(leftBytes, rightBytes), nil
}
