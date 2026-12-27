# Install and verify varco

`v0.2.0` is published as a pre-alpha release on the
[release page](https://github.com/HarnageaGabriel/varco/releases/tag/v0.2.0).
The commands below download and verify the signed artifacts that the release
workflow published.

## Release archive

Choose the archive for your operating system and architecture on the
[release page](https://github.com/HarnageaGabriel/varco/releases/tag/v0.2.0).
The example uses `v0.2.0` on Linux amd64:

```sh
set -euo pipefail

version=v0.2.0
archive=varco_0.2.0_linux_amd64.tar.gz
base=https://github.com/HarnageaGabriel/varco/releases/download/$version
curl -fLO "$base/$archive"
curl -fLO "$base/checksums.txt"
curl -fLO "$base/checksums.txt.sigstore.json"

cosign verify-blob \
  --bundle checksums.txt.sigstore.json \
  --certificate-identity-regexp '^https://github\.com/HarnageaGabriel/varco/\.github/workflows/release\.yml@refs/tags/v[0-9]+\.[0-9]+\.[0-9]+$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  checksums.txt

checksum_line=$(awk -v file="$archive" '
  ($2 == file || $2 == "*" file) { count++; line = $1 "  " file }
  END { if (count == 1) print line; else exit 1 }
' checksums.txt)
printf '%s\n' "$checksum_line" | sha256sum -c -
gh attestation verify "$archive" --repo HarnageaGabriel/varco

tar -xzf "$archive"
./varco version
```

On macOS, replace `sha256sum` with `shasum -a 256`. On Windows PowerShell,
verify `checksums.txt` and the archive with `Get-FileHash -Algorithm SHA256`
before using `Expand-Archive`.

`gh attestation verify` requires `gh auth login` or `GH_TOKEN`. Each archive
also has an SBOM (Syft, SPDX/JSON) beside it as `<archive>.sbom.json`.

## Container image

Releases after 0.3.0 <!-- keep-version --> also publish a signed multi-architecture (`linux/amd64` and
`linux/arm64`) image to `ghcr.io/harnageagabriel/varco`, tagged only with the
release version. For example:

```sh
version=0.4.0
image=ghcr.io/harnageagabriel/varco

cosign verify \
  --certificate-identity-regexp '^https://github\.com/HarnageaGabriel/varco/\.github/workflows/release\.yml@refs/tags/v[0-9]+\.[0-9]+\.[0-9]+$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com \
  "$image:$version"
gh attestation verify "oci://$image:$version" --repo HarnageaGabriel/varco
docker run --rm "$image:$version" version
```

The image contains `varco` only; it does not include `kubectl`, so it cannot
run the Krew or `kubectl varco` installation path. The image is not claimed to
be reproducible; verify its signature and provenance attestation instead.

## Go

```sh
go install github.com/HarnageaGabriel/varco/cmd/varco@latest
varco version
```

## Homebrew (planned)

Homebrew support is planned after `v0.1.0` (GoReleaser deprecated its `brews` section, so the tap format is being decided). After the release and <!-- keep-version -->
`HarnageaGabriel/homebrew-tap` are published:

```sh
brew tap HarnageaGabriel/tap
brew install HarnageaGabriel/tap/varco
```

## Krew (planned)

Krew support is prepared, not published: `.krew.yaml` in the repository has
the final `v0.2.0` archive hashes but is not submitted to a Krew index yet.
Once it is available in a configured Krew index:

```sh
kubectl krew update
kubectl krew install varco
kubectl varco version
```

Krew resolves the plugin name from `metadata.name: varco`. The manifest's
`bin` must point to the archive's `varco` executable (`varco.exe` on Windows);
GoReleaser ships that binary, after which Krew exposes it as `kubectl varco`.

## Rebuild a release and compare hashes

Every release from the next one on (`v0.1.2`) can be rebuilt bit for bit: the
release binaries carry the commit metadata, not the build time. `v0.1.0` and
`v0.1.1` stamped the build time into the binary, so they cannot be reproduced
bit for bit; a rebuild of those two differs in that field and in the Go build
ID that follows from it. <!-- keep-version -->

To rebuild a release and compare the hashes:

```sh
set -euo pipefail

version=v0.2.0
tag=v0.2.0
archive=varco_0.2.0_linux_amd64.tar.gz
base=https://github.com/HarnageaGabriel/varco/releases/download/$version
mkdir -p /tmp/varco-release
curl -fLo "/tmp/varco-release/$archive" "$base/$archive"

git clone https://github.com/HarnageaGabriel/varco.git
cd varco
git checkout "$tag"

sh scripts/verify-reproducible.sh "/tmp/varco-release/$archive"
```

The script prints the SHA-256 of the released binary and of the rebuild and
reports whether they are identical. It needs `git`, a SHA-256 tool and the
exact Go version recorded in the released binary. Put that Go installation's
`bin` directory first on `PATH`; setting `GOTOOLCHAIN` does not select it
because the script deliberately builds with `GOTOOLCHAIN=local`. If the local
and recorded versions differ, the script prints both versions and exits 2
before rebuilding. Exit 0 means byte-for-byte identical, and exit 1 means a
real difference (or another verification failure) with matching toolchains.

The `v0.2.0` linux/amd64 and windows/amd64 binaries record Go 1.26.12; with Go
1.26.12 first on `PATH`, both were byte for byte identical to their rebuilds.
Use the same archive name (`varco_VERSION_os_arch.tar.gz`, `.zip` on Windows)
as the one you downloaded. The repository keeps the line endings of its files
at LF (`.gitattributes`), so a clone has the same bytes as the release; a
checkout with CRLF line endings produces a different binary.

## Build from source

Requires Go 1.26 or newer:

```sh
git clone https://github.com/HarnageaGabriel/varco.git
cd varco
make build
./bin/varco version
```
