// TKT-021: Area config PHP codegen.
//
// Generates `generated/metadata/{area}.php` with three top-level sections:
//   - `arguments`   — FQCN → constructor arg map (from arguments resolver)
//   - `preferences` — interface → implementation map (from DiConfig)
//   - `instanceTypes` — virtualType name → concrete type map

package codegen

import (
	"fmt"
	"sort"
	"strings"

	"github.com/yireo/go-di-compile/internal/dixml"
	"github.com/yireo/go-di-compile/internal/resolver"
)

// Static pad strings eliminate strings.Repeat allocations in hot serialization loops.
var areaPads = []string{
	"",               // 0
	" ",              // 1
	"  ",             // 2
	"   ",            // 3
	"    ",           // 4
	"     ",          // 5
	"      ",         // 6
	"       ",        // 7
	"        ",       // 8
	"         ",      // 9
	"          ",     // 10
	"           ",    // 11
	"            ",   // 12
	"             ",  // 13
	"              ", // 14
}

func spad(n int) string {
	if n < len(areaPads) {
		return areaPads[n]
	}
	return strings.Repeat(" ", n)
}

// GenerateAreaConfig generates the PHP source for one area config file.
//
// argsMap: FQCN → constructor args (from arguments resolver).
// diConfig: merged DI configuration for the area.
func GenerateAreaConfig(argsMap map[string][]resolver.ResolvedArg, diConfig *dixml.DiConfig) string {
	return GenerateAreaConfigWithOverrides(argsMap, nil, diConfig, nil, nil)
}

// GenerateAreaConfigWithExtraPreferences generates area config while injecting
// additional preferences that should appear in metadata output (for example
// interception preferences).
func GenerateAreaConfigWithExtraPreferences(
	argsMap map[string][]resolver.ResolvedArg,
	diConfig *dixml.DiConfig,
	extraPreferences map[string]string,
) string {
	return GenerateAreaConfigWithOverrides(argsMap, nil, diConfig, extraPreferences, extraPreferences)
}

// GenerateAreaConfigWithOverrides generates area config while injecting separate override maps:
//   - argsDelta entries override argsBaseline entries in the arguments section
//     (avoids a full clone of argsBaseline in the delta-resolve path).
//   - preferenceOverrides are applied to the preferences section.
//   - instanceTypeOverrides are applied only to resolved instanceTypes targets.
//
// nil maps are treated as empty.
func GenerateAreaConfigWithOverrides(
	argsBaseline map[string][]resolver.ResolvedArg,
	argsDelta map[string][]resolver.ResolvedArg,
	diConfig *dixml.DiConfig,
	preferenceOverrides map[string]string,
	instanceTypeOverrides map[string]string,
) string {
	// Pre-allocate: estimate output size from entry counts to avoid reallocations.
	// ~100 bytes/arg-entry (NULL entries ~50, non-empty ~150), ~60/pref, ~80/VT.
	capacity := (len(argsBaseline)+len(argsDelta))*100 +
		(len(diConfig.Preferences)+len(preferenceOverrides))*60 +
		len(diConfig.VirtualTypes)*80 +
		64
	var out strings.Builder
	out.Grow(capacity)

	out.WriteString("<?php return array (\n  'arguments' => \n  array (\n")

	// Section: arguments — union baseline + delta keys, sorted for deterministic output.
	// Delta entries shadow baseline entries (area-specific resolution overrides global).
	sortedFqcns := make([]string, 0, len(argsBaseline)+len(argsDelta))
	for k := range argsBaseline {
		sortedFqcns = append(sortedFqcns, k)
	}
	for k := range argsDelta {
		if _, ok := argsBaseline[k]; !ok {
			sortedFqcns = append(sortedFqcns, k)
		}
	}
	sort.Strings(sortedFqcns)
	for _, fqcn := range sortedFqcns {
		args, ok := argsDelta[fqcn]
		if !ok {
			args = argsBaseline[fqcn]
		}
		if len(args) == 0 {
			// PHP emits NULL for types whose constructor args resolve to nothing.
			fmt.Fprintf(&out, "    '%s' => NULL,\n", EscapePhp(fqcn))
			continue
		}
		fmt.Fprintf(&out, "    '%s' => \n    array (\n", EscapePhp(fqcn))
		for i := range args {
			serializeArgIndent(&out, args[i].Name, &args[i].Resolved, 6)
		}
		out.WriteString("    ),\n")
	}
	out.WriteString("  ),\n")

	// Section: preferences — merge di.xml preferences with interception overrides.
	// Virtual type names must NOT appear here; VTs go in instanceTypes.
	out.WriteString("  'preferences' => \n  array (\n")
	mergedPreferences := make(map[string]string, len(diConfig.Preferences)+len(preferenceOverrides))
	for from, to := range diConfig.Preferences {
		mergedPreferences[from] = to
	}
	for from, to := range preferenceOverrides {
		mergedPreferences[from] = to
	}
	sortedPrefs := make([]string, 0, len(mergedPreferences))
	for k := range mergedPreferences {
		sortedPrefs = append(sortedPrefs, k)
	}
	sort.Strings(sortedPrefs)
	for _, from := range sortedPrefs {
		fmt.Fprintf(&out, "    '%s' => '%s',\n", EscapePhp(from), EscapePhp(mergedPreferences[from]))
	}
	out.WriteString("  ),\n")

	// Section: instanceTypes — fully-resolved VT chains (VT → VT → Concrete → Concrete).
	out.WriteString("  'instanceTypes' => \n  array (\n")
	sortedVt := make([]string, 0, len(diConfig.VirtualTypes))
	for k := range diConfig.VirtualTypes {
		sortedVt = append(sortedVt, k)
	}
	sort.Strings(sortedVt)
	for _, name := range sortedVt {
		concrete := diConfig.VirtualTypes[name].TypeName
		steps := 0
		for {
			vt, ok := diConfig.VirtualTypes[concrete]
			if !ok {
				break
			}
			concrete = vt.TypeName
			steps++
			if steps > 64 {
				break
			}
		}
		resolved := concrete
		if o, ok := instanceTypeOverrides[strings.TrimLeft(concrete, "\\")]; ok {
			resolved = o
		}
		fmt.Fprintf(&out, "    '%s' => '%s',\n", EscapePhp(name), EscapePhp(resolved))
	}
	out.WriteString("  ),\n);\n")
	return out.String()
}

func serializeArgIndent(out *strings.Builder, name string, value *resolver.ResolvedArgValue, indent int) {
	p := spad(indent)
	if value.Kind == resolver.RGlobalArgRef {
		ds := "NULL"
		if value.Default != nil {
			ds = renderUntypedDefault(*value.Default)
		}
		fmt.Fprintf(out, "%s'%s' => \n%sarray (\n%s  '_a_' => '%s',\n%s  '_d_' => %s,\n%s),\n",
			p, EscapePhp(name), p, p, EscapePhp(value.ArgName), p, ds, p)
		return
	}
	fmt.Fprintf(out, "%s'%s' => \n%sarray (\n", p, EscapePhp(name), p)
	switch value.Kind {
	case resolver.RSharedInstance:
		fmt.Fprintf(out, "%s  '_i_' => '%s',\n", p, EscapePhp(value.Instance))
	case resolver.RNonSharedInstance:
		fmt.Fprintf(out, "%s  '_ins_' => '%s',\n", p, EscapePhp(value.Instance))
	case resolver.RScalar:
		fmt.Fprintf(out, "%s  '_v_' => %s,\n", p, renderScalar(&value.Scalar))
	case resolver.RNull:
		fmt.Fprintf(out, "%s  '_vn_' => true,\n", p)
	case resolver.RArray:
		fmt.Fprintf(out, "%s  '_vac_' => \n%s  array (\n", p, p)
		for i := range value.Array {
			areaSerializeVacEntry(out, value.Array[i].Name, &value.Array[i].Resolved, indent+4)
		}
		fmt.Fprintf(out, "%s  ),\n", p)
	case resolver.RPlainArray:
		fmt.Fprintf(out, "%s  '_v_' => \n%s  array (\n", p, p)
		areaSerializePlainArrayItems(out, value.PlainArray, indent+4)
		fmt.Fprintf(out, "%s  ),\n", p)
	}
	fmt.Fprintf(out, "%s),\n", p)
}

// areaSerializeVacEntry is area_config.rs `serialize_vac_entry` (renamed: same
// Go package as metadata.go's serializeVacEntry).
func areaSerializeVacEntry(out *strings.Builder, name string, value *resolver.ResolvedArgValue, indent int) {
	p := spad(indent)
	switch value.Kind {
	case resolver.RSharedInstance:
		fmt.Fprintf(out, "%s'%s' => \n%sarray (\n%s  '_i_' => '%s',\n%s),\n",
			p, EscapePhp(name), p, p, EscapePhp(value.Instance), p)
	case resolver.RNonSharedInstance:
		fmt.Fprintf(out, "%s'%s' => \n%sarray (\n%s  '_ins_' => '%s',\n%s),\n",
			p, EscapePhp(name), p, p, EscapePhp(value.Instance), p)
	case resolver.RGlobalArgRef:
		ds := "NULL"
		if value.Default != nil {
			ds = renderUntypedDefault(*value.Default)
		}
		fmt.Fprintf(out, "%s'%s' => \n%sarray (\n%s  '_a_' => '%s',\n%s  '_d_' => %s,\n%s),\n",
			p, EscapePhp(name), p, p, EscapePhp(value.ArgName), p, ds, p)
	case resolver.RScalar:
		fmt.Fprintf(out, "%s'%s' => %s,\n", p, EscapePhp(name), renderScalar(&value.Scalar))
	case resolver.RNull:
		fmt.Fprintf(out, "%s'%s' => NULL,\n", p, EscapePhp(name))
	case resolver.RArray:
		fmt.Fprintf(out, "%s'%s' => \n%sarray (\n", p, EscapePhp(name), p)
		for i := range value.Array {
			areaSerializeVacEntry(out, value.Array[i].Name, &value.Array[i].Resolved, indent+2)
		}
		fmt.Fprintf(out, "%s),\n", p)
	case resolver.RPlainArray:
		fmt.Fprintf(out, "%s'%s' => \n%sarray (\n", p, EscapePhp(name), p)
		areaSerializePlainArrayItems(out, value.PlainArray, indent+2)
		fmt.Fprintf(out, "%s),\n", p)
	}
}

func areaSerializePlainArrayItems(out *strings.Builder, items []resolver.ResolvedArrayItem, indent int) {
	p := spad(indent)
	for i := range items {
		fmt.Fprintf(out, "%s'%s' => ", p, EscapePhp(items[i].Name))
		areaSerializePlainArrayValue(out, &items[i].Value, indent)
		out.WriteString(",\n")
	}
}

func areaSerializePlainArrayValue(out *strings.Builder, value *resolver.ResolvedArrayValue, indent int) {
	p := spad(indent)
	switch value.Kind {
	case resolver.RArrScalar:
		out.WriteString(renderScalar(&value.Scalar))
	case resolver.RArrNull:
		out.WriteString("NULL")
	case resolver.RArrArray:
		fmt.Fprintf(out, "\n%sarray (\n", p)
		areaSerializePlainArrayItems(out, value.Items, indent+2)
		fmt.Fprintf(out, "%s)", p)
	}
}

// Areas lists the standard area names in Magento DI (Rust `AREAS`).
var Areas = []string{
	"global",
	"frontend",
	"adminhtml",
	"crontab",
	"webapi_rest",
	"webapi_soap",
	"graphql",
}
