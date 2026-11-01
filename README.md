# go-di-compile

A Go port of [speedupmate/di-compiler](https://github.com/speedupmate/di-compiler) (`fast-di-compile`), a fast
replacement for Magento's `bin/magento setup:di:compile`.

It generates Magento's DI code (interceptors, factories, proxies, extension attributes, search results) and
metadata (`generated/metadata/*.php`) by scanning PHP files and `di.xml` in parallel. Unchanged files are not
rewritten.

## Differences from the Rust version

- Pure Go, no cgo: a single static binary that is easy to cross-compile.
- PHP parsing uses two tiers: a hand-written lexer, then a PHP fallback. The Rust tree-sitter tier is left out.
- Flags are the same, except the binary is called `go-di-compile`.
- The lexer also accepts by-reference parameters written with a space (`array & $items`). The Rust lexer
  rejected these and relied on tree-sitter.

## Parity

On three Magento 2.4 projects (up to 3,740 interceptors and 5,449 generated files), `generated/code` and
`generated/metadata` are byte-identical to the output of `fast-di-compile` v1.0.3. On the largest project the
compile took 6.0s, against 11.6s for the Rust binary.

## Build

Requires Go 1.22+:

```bash
sudo add-apt-repository ppa:longsleep/golang-backports
sudo apt update
sudo apt install golang-go
```

Build the actual binary:

```bash
make build-release        # bin/go-di-compile
make cross                # linux/darwin, amd64/arm64 binaries in bin/
```

## Usage

```bash
./bin/go-di-compile --magento-root /path/to/magento
```

Output goes to `<magento-root>/generated/code` and `<magento-root>/generated/metadata` by default.

| Option | What it does |
| --- | --- |
| `--magento-root DIR` | Magento root (default `.`) |
| `--output DIR` | Output folder (default `<magento-root>/generated`) |
| `-j`, `--jobs N` | Parallel workers (default: CPU count) |
| `--fallback-php BIN` | PHP executable for reflection workers and fallback parsing (default `php`) |
| `--incremental` | Skip unchanged inputs using a fingerprint cache |
| `--dry-run` | Do not write output files |
| `-v`, `--verbose` | Detailed logs and timings |
| `--validate --php-generated DIR` | Validate output against PHP ground truth |
| `--compare-archive [--archive-root DIR] [--compare-report-dir DIR] [--compare-fail-on-diff]` | Compare against a Magento baseline (`_code`, `_metadata`) |
| `--ignore-constructor-integrity` | Continue when Magento-style constructor integrity checks fail |
| `--version` | Print version |

A PHP CLI that can load `<magento-root>/vendor/autoload.php` is required at runtime. Long-lived PHP workers
use reflection to inspect classes, constructors, constants and methods.

## Comparing with Magento's compiler

```bash
cd /path/to/magento
bin/magento setup:di:compile
mkdir /tmp/magento-di-baseline
cp -R generated/code /tmp/magento-di-baseline/_code
cp -R generated/metadata /tmp/magento-di-baseline/_metadata

go-di-compile --magento-root /path/to/magento --output /tmp/go-di-output \
  --compare-archive --archive-root /tmp/magento-di-baseline
```

Reports are written to `/tmp/go-di-output/diff/`: `summary.json`, `.txt` lists of missing, extra and changed
files, and `comparable_metadata/*_report.txt`.

## Development

```bash
make ci   # gofmt check, go vet, go test
```

## License

MIT. Based on fast-di-compile, Copyright © 2026 Anton Siniorg.
