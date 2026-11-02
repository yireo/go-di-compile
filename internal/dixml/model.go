// Package dixml parses and merges Magento di.xml files.
package dixml

// DiConfig is the merged DI configuration from all di.xml files.
type DiConfig struct {
	// preference @for → @type
	Preferences map[string]string
	// type @name → []Plugin
	Plugins map[string][]Plugin
	// virtualType @name → VirtualType
	VirtualTypes map[string]VirtualType
	// type @name → TypeConfig
	TypeConfigs map[string]*TypeConfig
	// Lowercased preference key -> canonical key (for fast case-insensitive lookup)
	PreferenceKeysLc map[string]string
	// Lowercased type config key -> canonical key (for fast case-insensitive lookup)
	TypeConfigKeysLc map[string]string
}

// NewDiConfig returns an empty config with all maps initialised.
func NewDiConfig() *DiConfig {
	return &DiConfig{
		Preferences:      map[string]string{},
		Plugins:          map[string][]Plugin{},
		VirtualTypes:     map[string]VirtualType{},
		TypeConfigs:      map[string]*TypeConfig{},
		PreferenceKeysLc: map[string]string{},
		TypeConfigKeysLc: map[string]string{},
	}
}

// Clone returns a deep copy.
func (c *DiConfig) Clone() *DiConfig {
	out := NewDiConfig()
	for k, v := range c.Preferences {
		out.Preferences[k] = v
	}
	for k, v := range c.Plugins {
		out.Plugins[k] = append([]Plugin(nil), v...)
	}
	for k, v := range c.VirtualTypes {
		out.VirtualTypes[k] = v
	}
	for k, v := range c.TypeConfigs {
		out.TypeConfigs[k] = v.Clone()
	}
	for k, v := range c.PreferenceKeysLc {
		out.PreferenceKeysLc[k] = v
	}
	for k, v := range c.TypeConfigKeysLc {
		out.TypeConfigKeysLc[k] = v
	}
	return out
}

// RefreshLookupIndexes rebuilds case-insensitive lookup indexes.
// When multiple keys share a lowercase form, the lexicographically smallest
// canonical key wins so results are deterministic.
func (c *DiConfig) RefreshLookupIndexes() {
	c.PreferenceKeysLc = make(map[string]string, len(c.Preferences))
	for key := range c.Preferences {
		lower := AsciiLower(key)
		if cur, ok := c.PreferenceKeysLc[lower]; !ok || key < cur {
			c.PreferenceKeysLc[lower] = key
		}
	}
	c.TypeConfigKeysLc = make(map[string]string, len(c.TypeConfigs))
	for key := range c.TypeConfigs {
		lower := AsciiLower(key)
		if cur, ok := c.TypeConfigKeysLc[lower]; !ok || key < cur {
			c.TypeConfigKeysLc[lower] = key
		}
	}
}

// InsertPreference inserts a preference and updates the lowercase index.
// Preserves first-seen canonical casing.
func (c *DiConfig) InsertPreference(from, to string) {
	lower := AsciiLower(from)
	if _, ok := c.PreferenceKeysLc[lower]; !ok {
		c.PreferenceKeysLc[lower] = from
	}
	c.Preferences[from] = to
}

// InsertTypeConfigKey updates the lowercase index for a type config key.
// Preserves first-seen canonical casing.
func (c *DiConfig) InsertTypeConfigKey(name string) {
	lower := AsciiLower(name)
	if _, ok := c.TypeConfigKeysLc[lower]; !ok {
		c.TypeConfigKeysLc[lower] = name
	}
}

type Plugin struct {
	Name      string
	TypeName  string // normalized (no leading backslash); "" when no type attribute
	SortOrder int32
	Disabled  bool
	// RawTypeName is the type attribute as written (Magento keeps it verbatim
	// in plugin-list pluginData).
	RawTypeName string
	// HasSortOrder/HasDisabled record whether the merged XML node carries the
	// attribute; Magento's DOM merge only overrides attributes that are set.
	HasSortOrder bool
	HasDisabled  bool
}

type VirtualType struct {
	Name     string
	TypeName string
}

type TypeConfig struct {
	Shared    *bool
	Arguments []Argument
}

// Clone returns a deep copy.
func (t *TypeConfig) Clone() *TypeConfig {
	if t == nil {
		return nil
	}
	out := &TypeConfig{}
	if t.Shared != nil {
		v := *t.Shared
		out.Shared = &v
	}
	out.Arguments = CloneArguments(t.Arguments)
	return out
}

type Preference struct {
	ForType string
	ToType  string
}

// ArgumentKind mirrors Magento's `xsi:type` attribute.
type ArgumentKind int

const (
	ArgObject ArgumentKind = iota
	ArgString
	ArgBoolean
	ArgNumber
	ArgNull
	ArgArray
	ArgInit
	ArgConst
)

// Argument is a tagged union over ArgumentKind.
//
//   - ArgObject:  Name, Value, Shared, SortOrder
//   - ArgString/ArgNumber/ArgInit/ArgConst: Name, Value, SortOrder
//   - ArgBoolean: Name, BoolValue, SortOrder
//   - ArgNull:    Name, SortOrder
//   - ArgArray:   Name, Items, SortOrder
type Argument struct {
	Kind      ArgumentKind
	Name      string
	Value     string
	BoolValue bool
	Shared    *bool
	Items     []Argument
	// sortOrder attribute from di.xml (for sorting within parent Array)
	SortOrder int32
}

// CloneArguments deep-copies a slice of arguments.
func CloneArguments(args []Argument) []Argument {
	if args == nil {
		return nil
	}
	out := make([]Argument, len(args))
	for i, a := range args {
		out[i] = a.Clone()
	}
	return out
}

// Clone returns a deep copy.
func (a Argument) Clone() Argument {
	if a.Shared != nil {
		v := *a.Shared
		a.Shared = &v
	}
	a.Items = CloneArguments(a.Items)
	return a
}

// BoolPtr returns a pointer to b.
func BoolPtr(b bool) *bool { return &b }

// AsciiLower mirrors Rust `str::to_ascii_lowercase` (non-ASCII bytes untouched).
func AsciiLower(s string) string {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c >= 'A' && c <= 'Z' {
			b := []byte(s)
			for j := i; j < len(b); j++ {
				if b[j] >= 'A' && b[j] <= 'Z' {
					b[j] += 'a' - 'A'
				}
			}
			return string(b)
		}
	}
	return s
}
