<?php
// go-di-compile --strict helper. Loads <magento-root>/vendor/autoload.php plus
// an optional second argument: a folder with this run's generated classes
// (PSR-0 layout, used when the autoloader cannot find a class), then answers
// one request per stdin line with one JSON line on stdout:
//
//   class<TAB>FQCN<TAB>FILE   load the class like ClassesScanner (require_once
//                             when not autoloadable) and run Magento's
//                             ConstructorIntegrity validator when VALIDATE=1
//                             is appended as a fourth field
//   exists<TAB>FQCN           class_exists() || interface_exists()
//   pref<TAB>FQCN             class_exists() and whether the class comes from
//                             a PHP extension (preference targets)
//   xml<TAB>FILE<TAB>SCHEMA   load the XML file and validate it against the
//                             schema URN (empty: well-formedness only). With
//                             MERGED=1 as a fourth field, schema errors are
//                             only warnings: Magento merges such files (di.xml)
//                             and validates the merged result, never the file;
//                             see xmlmerge. An optional fifth field names an
//                             identity constraint whose violations are ignored.
//   xmlmerge<TAB>SCHEMA<TAB>IGNORED<TAB>FILE...
//                             merge the di.xml files of one scope in the given
//                             order like Magento's ObjectManager config reader
//                             and validate the result against the schema URN.
//                             IGNORED names an identity constraint whose
//                             violations are ignored (may be empty). On failure
//                             "file" names the file after which the merged
//                             document became invalid, as Magento reports it.
//                             Files that cannot be loaded are skipped: the xml
//                             request reports them.
//
// A PHP fatal error kills the process; the shutdown handler still reports it
// so the caller can attribute it to the current request and respawn.
declare(strict_types=1);
ini_set('display_errors', '0');
ini_set('display_startup_errors', '0');
error_reporting(E_ALL);

$root = $argv[1] ?? '';
if ($root === '' || !is_file($root . '/vendor/autoload.php')) {
    fwrite(STDERR, "strict: missing magento root\n");
    exit(1);
}
require $root . '/vendor/autoload.php';

$codeDir = $argv[2] ?? '';
if ($codeDir !== '' && is_dir($codeDir)) {
    spl_autoload_register(function (string $class) use ($codeDir): void {
        $file = $codeDir . '/' . str_replace('\\', '/', ltrim($class, '\\')) . '.php';
        if (is_file($file)) {
            require_once $file;
        }
    });
}

$answered = true;
register_shutdown_function(function () use (&$answered) {
    if ($answered) {
        return;
    }
    $e = error_get_last();
    $msg = $e ? ($e['message'] . ' in ' . $e['file'] . ':' . $e['line']) : 'PHP process exited unexpectedly';
    echo json_encode(['error' => 'PHP fatal error: ' . $msg]), "\n";
});

function respond(array $data): void
{
    global $answered;
    echo json_encode($data, JSON_UNESCAPED_SLASHES | JSON_INVALID_UTF8_SUBSTITUTE), "\n";
    $answered = true;
}

function xml_errors(): string
{
    $out = [];
    foreach (libxml_get_errors() as $err) {
        $out[] = trim($err->message) . ' (line ' . $err->line . ')';
    }
    libxml_clear_errors();
    return implode('; ', $out);
}

/**
 * Merges di.xml contents like Magento\Framework\ObjectManager\Config\Reader\Dom
 * (same merger, id attributes and type attribute) and validates the result.
 * With $stopAtFirstError, validates after every file and returns the file
 * after which the document became invalid, like Config\Reader\Filesystem.
 *
 * @param array<string, string> $contents file => XML, in merge order
 * @return array{0: string[], 1: string} errors, culprit file
 */
function merged_di_errors(array $contents, string $schema, string $ignored, bool $stopAtFirstError): array
{
    $state = new class implements \Magento\Framework\Config\ValidationStateInterface {
        public function isValidationRequired()
        {
            return true;
        }
    };
    $reader = new \ReflectionClass(\Magento\Framework\ObjectManager\Config\Reader\Dom::class);
    $idAttributes = $reader->getDefaultProperties()['_idAttributes'] ?? [];
    $typeAttribute = $reader->hasConstant('TYPE_ATTRIBUTE') ? (string)$reader->getConstant('TYPE_ATTRIBUTE') : 'xsi:type';

    $validate = static function (\Magento\Framework\Config\Dom $merger) use ($schema, $ignored): array {
        $errors = [];
        $merger->validate($schema, $errors);
        $errors = array_map('strval', $errors);
        if ($ignored !== '') {
            $errors = array_values(array_filter($errors, static fn (string $error): bool =>
                !str_contains($error, "identity-constraint '" . $ignored . "'")));
        }
        return $errors;
    };

    $merger = null;
    foreach ($contents as $file => $content) {
        try {
            if ($merger === null) {
                $merger = new \Magento\Framework\Config\Dom($content, $state, $idAttributes, $typeAttribute, null);
            } else {
                $merger->merge($content);
            }
        } catch (\Throwable $e) {
            continue;
        }
        if ($stopAtFirstError) {
            $errors = $validate($merger);
            if ($errors !== []) {
                return [$errors, (string)$file];
            }
        }
    }
    if ($merger === null || $stopAtFirstError) {
        return [[], ''];
    }
    return [$validate($merger), ''];
}

$integrity = null;
while (($line = fgets(STDIN)) !== false) {
    $line = rtrim($line, "\r\n");
    if ($line === '') {
        continue;
    }
    $answered = false;
    $parts = explode("\t", $line);
    try {
        switch ($parts[0]) {
            case 'class':
                $class = $parts[1] ?? '';
                $file = $parts[2] ?? '';
                $validate = ($parts[3] ?? '') === '1';
                $exists = false;
                try {
                    $exists = class_exists($class) || interface_exists($class) || trait_exists($class);
                } catch (\RuntimeException $e) {
                    $exists = false;
                }
                if (!$exists && $file !== '') {
                    require_once $file;
                }
                if ($validate && class_exists($class, false)) {
                    if ($integrity === null) {
                        $integrity = new \Magento\Framework\Code\Validator\ConstructorIntegrity();
                    }
                    try {
                        $integrity->validate($class);
                    } catch (\Magento\Framework\Exception\ValidatorException $e) {
                        respond(['error' => $e->getMessage()]);
                        break;
                    }
                }
                respond(['ok' => true]);
                break;
            case 'exists':
                $class = $parts[1] ?? '';
                $exists = false;
                try {
                    $exists = class_exists($class) || interface_exists($class);
                } catch (\RuntimeException $e) {
                    $exists = false;
                }
                respond(['exists' => $exists]);
                break;
            case 'pref':
                $class = $parts[1] ?? '';
                $exists = false;
                try {
                    $exists = class_exists($class);
                } catch (\RuntimeException $e) {
                    $exists = false;
                }
                $internal = $exists && (new \ReflectionClass($class))->getExtension() !== null;
                respond(['exists' => $exists, 'internal' => $internal]);
                break;
            case 'xml':
                $file = $parts[1] ?? '';
                $schema = $parts[2] ?? '';
                libxml_use_internal_errors(true);
                libxml_clear_errors();
                $dom = new \DOMDocument();
                $content = @file_get_contents($file);
                if ($content === false || !$dom->loadXML($content)) {
                    respond(['error' => 'Malformed XML: ' . xml_errors()]);
                    break;
                }
                $warnings = [];
                if ($schema !== '') {
                    $errors = array_map('strval', \Magento\Framework\Config\Dom::validateDomDocument($dom, $schema));
                    $ignored = $parts[4] ?? '';
                    if ($ignored !== '') {
                        $errors = array_values(array_filter($errors, static fn ($error): bool =>
                            !str_contains($error, "identity-constraint '" . $ignored . "'")));
                    }
                    if (($parts[3] ?? '') === '1') {
                        $warnings = $errors;
                        $errors = [];
                    }
                    if ($errors) {
                        respond(['error' => 'XSD validation failed: ' . implode('; ', $errors)]);
                        break;
                    }
                }
                respond($warnings ? ['ok' => true, 'warnings' => $warnings] : ['ok' => true]);
                break;
            case 'xmlmerge':
                $schema = $parts[1] ?? '';
                $ignored = $parts[2] ?? '';
                $contents = [];
                foreach (array_slice($parts, 3) as $file) {
                    $content = @file_get_contents($file);
                    if ($content !== false) {
                        $contents[$file] = $content;
                    }
                }
                [$errors] = merged_di_errors($contents, $schema, $ignored, false);
                if ($errors === []) {
                    respond(['ok' => true]);
                    break;
                }
                [, $culprit] = merged_di_errors($contents, $schema, $ignored, true);
                if ($culprit === '') {
                    $culprit = (string)array_key_last($contents);
                }
                respond(['error' => 'XSD validation failed: ' . implode('; ', $errors), 'file' => $culprit]);
                break;
            default:
                respond(['error' => 'unknown request']);
        }
    } catch (\Throwable $e) {
        respond(['error' => get_class($e) . ': ' . $e->getMessage()]);
    }
}
