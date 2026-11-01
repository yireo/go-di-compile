// SearchResults PHP code generator.

package codegen

import "strings"

// GenerateSearchResults generates the PHP source for a SearchResults class.
func GenerateSearchResults(resultFqcn, sourceFqcn string) string {
	ns, className := splitFqcn(resultFqcn)

	return `<?php
namespace ` + ns + `;

class ` + className + ` extends \Magento\Framework\Api\SearchResults
{
    /**
     * Returns array of items
     *
     * @return \` + sourceFqcn + `[]
     */
    public function getItems()
    {
        return parent::getItems();
    }
}
`
}

// SearchResultsPath returns the file path for a SearchResults class.
func SearchResultsPath(resultFqcn string) string {
	return strings.ReplaceAll(resultFqcn, `\`, "/") + ".php"
}
