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
//                             MERGED=1 as a fourth field, duplicate keys of
//                             unique identity-constraints are only warnings:
//                             Magento merges such files by id attribute and
//                             validates the merged result, never the file.
//                             An optional fifth field names an identity
//                             constraint whose violations are ignored.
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

function is_duplicate_key_error(string $error): bool
{
    return str_contains($error, 'Duplicate key-sequence') && str_contains($error, 'identity-constraint');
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
                        $warnings = array_values(array_filter($errors, 'is_duplicate_key_error'));
                        $errors = array_values(array_diff($errors, $warnings));
                    }
                    if ($errors) {
                        respond(['error' => 'XSD validation failed: ' . implode('; ', $errors)]);
                        break;
                    }
                }
                respond($warnings ? ['ok' => true, 'warnings' => $warnings] : ['ok' => true]);
                break;
            default:
                respond(['error' => 'unknown request']);
        }
    } catch (\Throwable $e) {
        respond(['error' => get_class($e) . ': ' . $e->getMessage()]);
    }
}
