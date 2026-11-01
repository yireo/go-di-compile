package compiler

import (
	"fmt"

	"github.com/yireo/go-di-compile/internal/resolver"
)

func printSummary(
	interceptors []resolver.InterceptorSpec,
	factories []resolver.FactorySpec,
	proxies []resolver.ProxySpec,
	argsMap map[string][]resolver.ResolvedArg,
	allFqcns map[string]bool,
) {
	fmt.Println("Dry run summary:")
	fmt.Printf("  Interceptors:   %d\n", len(interceptors))
	fmt.Printf("  Factories:      %d\n", len(factories))
	fmt.Printf("  Proxies:        %d\n", len(proxies))
	fmt.Printf("  Classes with resolved args: %d\n", len(argsMap))
	fmt.Printf("  Total FQCNs (for interception.php): %d\n", len(allFqcns))
}
