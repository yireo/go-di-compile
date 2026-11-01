<?php
declare(strict_types=1);
ini_set('display_errors', '0');
ini_set('display_startup_errors', '0');
$root = $argv[1] ?? '';
if ($root === '' || !file_exists($root . '/vendor/autoload.php')) {
    fwrite(STDERR, "php-worker: missing magento root\n");
    exit(1);
}
@require $root . '/vendor/autoload.php';
function tstr($t): ?string {
    if ($t === null) return null;
    if ($t instanceof ReflectionNamedType) {
        $name = $t->getName();
        if ($t->allowsNull() && $name !== 'mixed' && $name !== 'null') return '?' . $name;
        return $name;
    }
    if ($t instanceof ReflectionUnionType) {
        $parts = []; foreach ($t->getTypes() as $p) $parts[] = $p->getName();
        return implode('|', $parts);
    }
    if ($t instanceof ReflectionIntersectionType) {
        $parts = []; foreach ($t->getTypes() as $p) $parts[] = $p->getName();
        return implode('&', $parts);
    }
    return null;
}
function reflect_methods(string $class): ?array {
    if (!class_exists($class) && !interface_exists($class) && !trait_exists($class)) return null;
    $ref = new ReflectionClass($class);
    $rows = [];
    foreach ($ref->getMethods(ReflectionMethod::IS_PUBLIC) as $m) {
        if ($m->isConstructor() || $m->isFinal() || $m->isStatic() || $m->isDestructor()) continue;
        $name = $m->getName();
        if (in_array($name, ['__sleep','__wakeup','__clone'], true)) continue;
        $params = [];
        foreach ($m->getParameters() as $p) {
            $dv = null; $hd = $p->isDefaultValueAvailable() && !$p->isVariadic();
            if ($hd) { $raw = $p->getDefaultValue(); $dv = is_array($raw) ? '__json__:'.json_encode($raw) : var_export($raw, true); }
            $params[] = ['name'=>$p->getName(),'type_hint'=>tstr($p->getType()),
                'has_default'=>$hd,'default_value'=>$dv,
                'is_variadic'=>$p->isVariadic(),'is_by_ref'=>$p->isPassedByReference()];
        }
        $rows[] = ['name'=>$name,'params'=>$params,
            'return_type'=>tstr($m->getReturnType()),'returns_reference'=>$m->returnsReference()];
    }
    return $rows;
}
function reflect_kind(string $class): ?string {
    if (!class_exists($class) && !interface_exists($class) && !trait_exists($class)) return null;
    $ref = new ReflectionClass($class);
    if ($ref->isInterface()) return 'interface';
    if ($ref->isTrait()) return 'trait';
    return 'class';
}
function reflect_const(string $expr) {
    $expr = ltrim($expr, '\\');
    if ($expr === '' || !defined($expr)) return null;
    return constant($expr);
}
function reflect_ctor(string $class): ?array {
    if (!class_exists($class) && !interface_exists($class) && !trait_exists($class)) return null;
    $ref = new ReflectionClass($class);
    $ctor = $ref->getConstructor();
    if ($ctor === null) return null;
    $params = [];
    foreach ($ctor->getParameters() as $p) {
        $dv = null; $hd = $p->isDefaultValueAvailable() && !$p->isVariadic();
        if ($hd) { $raw = $p->getDefaultValue(); $dv = is_array($raw) ? '__json__:'.json_encode($raw) : var_export($raw, true); }
        $params[] = ['name'=>$p->getName(),'type_hint'=>tstr($p->getType()),
            'has_default'=>$hd,'default_value'=>$dv,'is_variadic'=>$p->isVariadic()];
    }
    return $params;
}
$stdin = fopen('php://stdin', 'r');
while (($line = fgets($stdin)) !== false) {
    $line = rtrim($line, "\r\n");
    if ($line === 'exit') break;
    $colon = strpos($line, ':');
    if ($colon === false) { fwrite(STDOUT, "null\n"); fflush(STDOUT); continue; }
    $cmd = substr($line, 0, $colon);
    $class = ltrim(substr($line, $colon + 1), '\\');
    try {
        $result = match($cmd) {
            'methods' => reflect_methods($class),
            'kind'    => reflect_kind($class),
            'const'   => reflect_const($class),
            'ctor'    => reflect_ctor($class),
            default   => null,
        };
        fwrite(STDOUT, json_encode($result) . "\n");
    } catch (\Throwable $e) {
        fwrite(STDOUT, "null\n");
    }
    fflush(STDOUT);
}
