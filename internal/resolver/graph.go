// Package resolver resolves the DI dependency graph.
package resolver

import "github.com/yireo/go-di-compile/internal/phpextract"

// ResolvedGraph is the fully resolved dependency graph ready for code generation.
type ResolvedGraph struct {
	ClassesNeedingInterceptor []InterceptorSpec
	ClassesNeedingFactory     []FactorySpec
	ClassesNeedingProxy       []ProxySpec
	// FQCN → resolved constructor args (for metadata generation)
	ConstructorMap map[string][]ResolvedArg
	// All FQCNs encountered during scan (for interception.php)
	AllFqcns map[string]bool
}

type InterceptorSpec struct {
	Fqcn          string
	Plugins       []PluginRef
	PublicMethods []phpextract.MethodSignature
}

type PluginRef struct {
	Name      string
	TypeName  string
	SortOrder int32
}

type FactorySpec struct {
	TargetFqcn  string
	FactoryFqcn string
}

type ProxySpec struct {
	TargetFqcn string
	ProxyFqcn  string
}

type ResolvedTypeKind int

const (
	RTypeClass ResolvedTypeKind = iota
	RTypeInterface
	RTypeVirtualType
	RTypeScalar
)

type ResolvedType struct {
	Kind ResolvedTypeKind
	Name string
}

type ResolvedArg struct {
	Name     string
	Resolved ResolvedArgValue
}

type ResolvedArgValueKind int

const (
	RSharedInstance ResolvedArgValueKind = iota
	RNonSharedInstance
	RScalar
	RNull
	RArray
	RPlainArray
	RGlobalArgRef
)

// ResolvedArgValue is a tagged union over ResolvedArgValueKind.
//
//   - RSharedInstance/RNonSharedInstance: Instance
//   - RScalar:      Scalar
//   - RNull:        (no data)
//   - RArray:       Array
//   - RPlainArray:  PlainArray
//   - RGlobalArgRef: ArgName, Default
type ResolvedArgValue struct {
	Kind       ResolvedArgValueKind
	Instance   string
	Scalar     ResolvedScalar
	Array      []ResolvedArg
	PlainArray []ResolvedArrayItem
	ArgName    string
	Default    *string
}

type ResolvedArrayItem struct {
	Name  string
	Value ResolvedArrayValue
}

type ResolvedArrayValueKind int

const (
	RArrScalar ResolvedArrayValueKind = iota
	RArrNull
	RArrArray
)

// ResolvedArrayValue: RArrScalar uses Scalar, RArrArray uses Items.
type ResolvedArrayValue struct {
	Kind   ResolvedArrayValueKind
	Scalar ResolvedScalar
	Items  []ResolvedArrayItem
}

type ResolvedScalarKind int

const (
	ScalarString ResolvedScalarKind = iota
	ScalarNumber
	ScalarBool
)

// ResolvedScalar: ScalarString/ScalarNumber use Str, ScalarBool uses Bool.
type ResolvedScalar struct {
	Kind ResolvedScalarKind
	Str  string
	Bool bool
}
