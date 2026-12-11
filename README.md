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
- Modules come from Magento's own `ComponentRegistrar` and deployment config, like `setup:di:compile`: only
  enabled modules are scanned, with the same `Test`/`tests` exclusions, following symlinks. Use
  `--legacy-discovery` for the old `registration.php` scan.
- Plugin lists follow `PluginListGenerator` more closely: stable sorting by `sortOrder` (no name tie-break),
  `disabled`-only plugin references that switch off inherited plugins, and Magento's class-parent rules.
- Heredoc/nowdoc parsing handles PHP 7.3+ indented closing markers and class constants.
- Return types are written as `): type` when the installed laminas-code does so.

## Parity

On three Magento 2.4 projects (up to 3,740 interceptors and 5,449 generated files), `generated/code` and
`generated/metadata` were byte-identical to the output of `fast-di-compile` v1.0.3. On the largest project the
compile took 6.0s, against 11.6s for the Rust binary.

Against Magento's own `setup:di:compile` (Magento 2.4 with framework 103.0.9, 395 enabled modules, 5,500
generated files), `generated/code` is byte-identical apart from four classes that `bin/magento` itself
generates at runtime for a disabled module. The metadata still differs in some details (for example plugin-list
cache entries for library classes outside the scanned modules); check your own project with
`--compare-archive`. That compile takes about 1.3s, against 31s for PHP.

### How safe is a successful run?

By default go-di-compile generates code; it does not check it. A successful run does not prove that
`setup:di:compile` would succeed. Run with `--strict` to check for the problems that make the PHP compile fail:

- PHP fatal errors when loading a scanned class (syntax errors, missing parents, unimplemented methods)
- Magento's `ConstructorIntegrity` validator (wrong `parent::__construct()` calls, missing constructor types)
- malformed `di.xml` and `extension_attributes.xml`, and XSD violations such as unknown nodes. Like Magento,
  `di.xml` files are validated after merging the files of each scope (`app/etc/di.xml`, the global
  `etc/di.xml` files and each area's `etc/<area>/di.xml` files), and a failure names the file after which
  the merged document became invalid. Schema errors of a single `di.xml` file that merging resolves, such as
  an `<argument>` without `xsi:type` that extends an argument declared in another module, are only warnings
- plugin classes, factory and proxy source classes that do not exist
- preference targets that do not exist or are outside the compiled modules (only when the installed
  Magento checks this itself, as 2.4.8 and later do)
- files the lexer cannot parse

These checks use Magento's own PHP code where possible. Factories, proxies and extension classes are
generated into a temporary folder first, so the checks also work on an empty `generated/` without writing to
it. They add a few seconds. Even with `--strict`,
keep running `bin/magento setup:di:compile` in CI or before deployment.

## Install

Download a ready-made binary for Linux or macOS:

```bash
curl -fsSL https://raw.githubusercontent.com/yireo/go-di-compile/main/releases/install.sh | sh
```

For CI, use `uses: yireo/go-di-compile@v1` on GitHub Actions or the included template on GitLab CI.
See [releases/README.md](releases/README.md) for details.

## Build

To build from source, you need Go 1.22+:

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
| `--incremental` | Skip the whole compile when no input or generated file changed since the last run |
| `--strict` | Fail on problems that `setup:di:compile` would reject (see above) |
| `--allow-duplicate-types` | With `--strict`, accept `di.xml` files that declare the same `<type>` twice (XSD `uniqueType` constraint); defaults to the environment variable `GO_DI_COMPILE_ALLOW_DUPLICATE_TYPES` |
| `--prune` | Delete files under `generated/code` that this run did not generate |
| `--legacy-discovery` | Find modules by scanning for `registration.php` instead of asking Magento |
| `--dry-run` | Do not write output files |
| `-v`, `--verbose` | Detailed logs and timings |
| `--validate --php-generated DIR` | Validate output against PHP ground truth |
| `--compare-archive [--archive-root DIR] [--compare-report-dir DIR] [--compare-fail-on-diff]` | Compare against a Magento baseline (`_code`, `_metadata`) |
| `--ignore-constructor-integrity` | Continue when Magento-style constructor integrity checks fail |
| `--version` | Print version |

A PHP CLI that can load `<magento-root>/vendor/autoload.php` and `app/bootstrap.php` is required at runtime.
Long-lived PHP workers use reflection to inspect classes, constructors, constants and methods.

Unchanged files are not rewritten; changed files are written to a temporary file and renamed, so a running
shop never loads a half-written class. Like `setup:di:compile`, files already in `generated/code` are kept
and scanned; use `--prune` (or empty `generated/` first) to drop files left over from removed modules or
plugins.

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

### CI against Magento and Mage-OS

`.github/workflows/magento-di-compile.yml` creates a Magento or Mage-OS project with Composer, enables all
modules and runs `bin/go-di-compile --strict` on it. The combinations are listed in
`.github/di-compile-matrix.json`; each entry has these fields:

| Field | Example |
| --- | --- |
| `name` | `magento-2.4.8` |
| `repository_url` | `https://mirror.mage-os.org/`, `https://repo.mage-os.org/` or `https://repo.magento.com/` |
| `package` | `magento/project-community-edition` or `mage-os/project-community-edition` |
| `version` | `2.4.8-p5`, `4.0.0` |
| `php_image` | `php:8.4-cli` (the job runs inside this image; Magento's PHP extensions are added) |
| `db_image` | `mysql:8.4`, `mariadb:11.4` (started as a service) |

To test one combination without a commit, run the workflow manually and paste a JSON array of entries into
the `matrix` input. For `repo.magento.com`, add your Marketplace keys as the repository secret
`MAGENTO_COMPOSER_AUTH`, for example `{"http-basic":{"repo.magento.com":{"username":"...","password":"..."}}}`.

## License

MIT. Based on fast-di-compile, Copyright © 2026 Anton Siniorg.
