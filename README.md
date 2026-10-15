# activedns-cli

Command line client for [ActiveDNS](https://activedns.net), built on
[activedns-go](https://github.com/activedns/activedns-go) and packaged for Debian.

```
activedns query example.com
activedns query -limit 500 '*.example.com'
activedns query -json 192.0.2.0/24                        # JSON, one record per line
activedns query -format domain,ip -sep ';' example.com    # choose fields and separator
activedns combined -domain '*.example.com' -asn 64496     # needs your own ACTIVEDNS_TOKEN
activedns version
```

By default each record is printed as `domain ip as time`, separated by spaces. `-format` picks the fields from
`domain`, `ip`, `as` and `time` (the latest observation, RFC 3339 in UTC), and `-sep` changes the separator. An
unknown AS number is printed as `-`, so every line has the same columns. `-json` prints the whole record instead,
and cannot be combined with `-format` or `-sep`.

The CLI has its own public token built in, so it works without an account. Its limits on networks, pages and
rate are shared by everyone using it. Set `ACTIVEDNS_TOKEN` to use a token of your own instead; combined searches
need one.

## Install

Download the `.deb` for your architecture from the
[releases](https://github.com/activedns/activedns-cli/releases) and install it:

```
sudo apt install ./activedns_<version>_amd64.deb
```

## Layout

```
src/                     Go module github.com/activedns/activedns-cli
  cmd/activedns/         main package: the activedns binary
  internal/cli/          commands and flag parsing
  internal/version/      version information, set at link time
.goreleaser.yaml         binaries, tarballs and .deb packages (nfpm) for linux amd64/arm64/386/armv7
.github/workflows/       ci.yml: checks and a snapshot package; release.yml: publishes a tag
Makefile                 local build and checks
man/activedns.1          the manual page
debian/                  Debian source packaging (dh-golang), for Debian and Kali
LICENSE                  MIT
```

## Debian packaging

`debian/` builds the `activedns` package the way Debian and Kali do: from source, offline, with dh-golang. It
needs Go 1.26 and the SDK packaged as `golang-github-activedns-activedns-go-dev`, a source-only package that
exists only at build time. The release `.deb` files from GoReleaser are separate and need neither.

Things to keep in step:

- the `go` line in `src/go.mod` and `//go:debug default=go1.N` in `src/cmd/activedns/main.go`: dh-golang builds
  without go.mod, and the directive keeps the current TLS and X.509 defaults in that build
- `debian/changelog` gets an entry for each new upstream version

## Development

```
make check       gofmt, go vet, go test (offline)
make e2e         tests against the live API with the public token, about ten requests
make build       bin/activedns
make snapshot    the full release build into dist/, without a tag and without publishing
```

## Releasing

A release is a tag. Push `v<version>` (e.g. `v0.1.0`) and `.github/workflows/release.yml` runs the checks,
builds the binaries and `.deb` packages with GoReleaser, and attaches them with `SHA256SUMS` to a GitHub
release. A tag with a pre-release suffix (`v0.2.0-rc.1`) is marked as a pre-release. The version shown by
`activedns version` and in the package is the tag without the `v`.

```
git tag -a v0.1.0 -m "v0.1.0"
git push origin v0.1.0
```
