# Releases

Ready-made `go-di-compile` binaries are attached to every [GitHub Release](https://github.com/yireo/go-di-compile/releases)
for Linux and macOS, on both amd64 and arm64. They are static, so you need no Go toolchain to use them.
You still need a PHP CLI that can boot your Magento install (see the main [README](../README.md#usage)).

| File in this folder | Use it for |
| --- | --- |
| [`install.sh`](install.sh) | Download, verify and install a binary on any Linux or macOS machine |
| [`gitlab-ci/go-di-compile.yml`](gitlab-ci/go-di-compile.yml) | GitLab CI template to `include:` |
| [`examples/github-actions.yml`](examples/github-actions.yml) | Copy-paste GitHub Actions workflow |
| [`examples/gitlab-ci.yml`](examples/gitlab-ci.yml) | Copy-paste GitLab CI jobs |

The GitHub Action itself is [`action.yml`](../action.yml) in the repository root.

## Quick install

```bash
curl -fsSL https://raw.githubusercontent.com/yireo/go-di-compile/main/releases/install.sh | sh
go-di-compile --magento-root /path/to/magento
```

The script detects your OS and CPU and checks the SHA256 checksum before installing. You can set these environment variables:

| Variable | Default |
| --- | --- |
| `VERSION` | `latest`, or a tag like `v1.2.0` |
| `INSTALL_DIR` | `/usr/local/bin` if writable, else `~/.local/bin` |
| `DOWNLOAD_URL` | GitHub release download URL; override for a mirror |

### Manual download

Every release contains `go-di-compile_<version>_<os>_<arch>.tar.gz` and a `SHA256SUMS` file:

```bash
v=v1.2.0
curl -fsSLO https://github.com/yireo/go-di-compile/releases/download/$v/go-di-compile_${v}_linux_amd64.tar.gz
curl -fsSLO https://github.com/yireo/go-di-compile/releases/download/$v/SHA256SUMS
sha256sum --check --ignore-missing SHA256SUMS
tar xzf go-di-compile_${v}_linux_amd64.tar.gz
./go-di-compile_${v}_linux_amd64/go-di-compile --version
```

On macOS, use `shasum -a 256 -c` instead of `sha256sum --check`.

## GitHub Actions

```yaml
- uses: shivammathur/setup-php@v2
  with:
    php-version: '8.3'
- run: composer install --no-interaction
- uses: yireo/go-di-compile@v1
  with:
    args: --strict
```

| Input | Default | Description |
| --- | --- | --- |
| `version` | the action ref if it is a full version (`@v1.2.0`), else `latest` | Release tag to install |
| `args` | empty | Arguments for `go-di-compile`. When empty, the tool is only installed and added to `PATH` |
| `working-directory` | `.` | Where to run it (your Magento root) |

The `version` output holds the installed version.

## GitLab CI

```yaml
include:
  - remote: https://raw.githubusercontent.com/yireo/go-di-compile/v1/releases/gitlab-ci/go-di-compile.yml

di-compile:
  extends: .go-di-compile
  image: composer:2
  variables:
    GO_DI_COMPILE_ARGS: "--strict"
  before_script:
    - composer install --no-interaction
```

| Variable | Default |
| --- | --- |
| `GO_DI_COMPILE_VERSION` | `latest` |
| `GO_DI_COMPILE_MAGENTO_ROOT` | `.` |
| `GO_DI_COMPILE_ARGS` | empty |
| `GO_DI_COMPILE_INSTALL_URL` | `install.sh` on `main` |

The job saves `generated/` as an artifact. If you only want the binary inside your own job, add
`!reference [.go-di-compile-install, script]` to its `script`.

## Versioning

Tags follow [semver](https://semver.org). The release workflow moves a major tag (`v1`) to the newest
`v1.x.y` release, so `@v1` and `.../v1/...` always point to the latest compatible version. Tags with a
suffix, such as `v1.3.0-rc.1`, are published as pre-releases and do not move the major tag.

To cut a release:

```bash
git tag v1.2.0 && git push origin v1.2.0
```
