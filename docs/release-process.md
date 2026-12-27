# Release process

No release is created by the release-check target. Publishing starts only
after a maintainer pushes a matching `vMAJOR.MINOR.PATCH` tag.

## Required setup

1. (After v0.1.0) Create `HarnageaGabriel/homebrew-tap`; the release workflow does not publish to it yet.
2. Add a `HOMEBREW_TAP_TOKEN` secret to `HarnageaGabriel/varco` with write
   access to that tap. If the secret is absent or empty, the release still
   completes as a draft.
3. Keep every action in `.github/workflows/release.yml` pinned to a full
   commit SHA with a version comment.
4. After the first image release, check that the
   `ghcr.io/harnageagabriel/varco` package is linked to this repository and set
   its visibility to public: a new package is private. Do this before announcing
   the release.

The workflow uses GitHub's automatically provided `GITHUB_TOKEN` for the draft
release, checksum signature, and build attestation. No signing private key is
stored in the repository.

## Checklist

1. Run `go test -race ./...`, the repository lint command, and
   `make release-check`.
2. Move the intended entries from `CHANGELOG.md` under `[Unreleased]` to
   `[0.1.0] - YYYY-MM-DD`, and commit the release preparation.
3. Push the annotated tag `v0.1.0`. Do not move or delete a published tag.
4. Review the workflow's draft release, archives, checksums,
   `checksums.txt.sigstore.json`, SBOMs, attestations, and the
   `ghcr.io/harnageagabriel/varco:VERSION` multi-architecture manifest.
   The image is pushed during the build, before it is signed and before the
   Reproducibility job, and does not wait for the draft to be published. If the
   workflow fails after the push, delete that package version.
   The image is signed by digest and contains an attached SBOM; it is published
   only under its release version, with no `latest` tag.
5. After the draft assets exist, replace every placeholder hash value in
   `.krew.yaml` with the corresponding hash from `checksums.txt`, then commit
   and publish the Krew index manifest. Done for v0.1.0: every hash is filled
   in; the Krew index submission is still pending. The script in step 7 does
   the same replacement once the release is published.
6. Publish the draft only after verification and maintainer review.
7. Right after publishing, update the version strings and the Krew hashes:

   ```sh
   sh scripts/update-release-docs.sh X.Y.Z
   ```

   The version is `MAJOR.MINOR.PATCH` without the leading `v`. The script
   reads the current version from `.krew.yaml`, takes the hash of every
   archive from the `checksums.txt` of the release - downloaded with
   `gh release download vX.Y.Z --pattern checksums.txt`, or passed as the
    second argument - and rewrites `.krew.yaml`, `README.md`,
    `docs/install.md`, `docs/ci.md`, `action.yml`,
    `examples/github-actions/varco-action.yml` and
    `examples/github-actions/varco-compare.yml`. It fails when an archive is
   missing from the checksums, refuses to run when the files it would change
   have uncommitted changes (unless `--force` is given) and changes nothing
   on a second run. A paragraph that carries the HTML comment marker
   `<!-- keep-version -->` on any of its lines is never rewritten; use it on
   sentences that name an older version on purpose. A paragraph is a run of
   consecutive non-blank lines; each list item starts a new paragraph.
   It touches no other file: `CHANGELOG.md`, the ADRs and
   the release notes stay as they are. Review the diff and commit it.
   The script does not check the reproducibility sentence in
   [install.md](install.md): run `scripts/verify-reproducible.sh` on the
   published archives with the Go version they record and update the version
   in that sentence by hand.
   `sh scripts/test-update-release-docs.sh` runs the script against the
   fixtures in `scripts/testdata/release-docs/`.

## Verify a release

Follow [install.md](install.md) to verify the Sigstore checksum signature,
archive SHA-256, and GitHub artifact attestation before extracting a binary.
Confirm the reported version matches the tag:

```sh
varco version
gh release view v0.1.0 --repo HarnageaGabriel/varco
gh attestation verify varco_0.1.0_linux_amd64.tar.gz --repo HarnageaGabriel/varco
gh attestation verify oci://ghcr.io/harnageagabriel/varco:0.4.0 --repo HarnageaGabriel/varco
```

## Verify reproducibility

The release binaries are reproducible: two builds of the same commit have the
same SHA-256. Run the check from the root of the repository:

```sh
make verify-reproducible
```

The target runs `sh scripts/verify-reproducible.sh`, which builds the
linux/amd64 and the windows/amd64 binary twice with the flags of
`.goreleaser.yaml` and compares the SHA-256 of the two builds of every
target. The script also takes one optional argument, the path of a released
archive (`varco_0.1.2_linux_amd64.tar.gz` or `varco_0.1.2_windows_amd64.zip`).
It then rebuilds the same version from the matching tag in a temporary
checkout of the tag and compares the SHA-256 of the released binary and of the
rebuild:

```sh
sh scripts/verify-reproducible.sh varco_0.1.2_linux_amd64.tar.gz
```

The release workflow runs this archive check automatically: a read-only
`Reproducibility` job checks out the tag again and runs the script above on
the `varco_VERSION_linux_amd64.tar.gz` archive that GoReleaser produced in the
`Release` job, the same file that was uploaded to the draft release. The
archive is handed over as a workflow artifact instead of being downloaded
from the draft, which a read-only token cannot see. The job fails when the
SHA-256 of the released binary differs from the rebuild (both hashes are
printed) or when the toolchains differ, so a reproducibility regression is
visible before the draft is published. Only a tag push exercises this path;
the `workflow_dispatch` dry-run (snapshot) path does not run this job.

The toolchain must exactly match the toolchain recorded in the released
binary. Put that Go installation's `bin` directory first on `PATH`; setting
`GOTOOLCHAIN` does not select it because the script deliberately builds with
`GOTOOLCHAIN=local`. The script prints the local and released versions and
exits 2 before rebuilding when they differ. Exit 0 means byte-for-byte
identical, and exit 1 means a real difference (or another verification
failure) with matching toolchains. The `v0.1.2` linux/amd64 and windows/amd64
binaries record Go 1.26.10; with Go 1.26.10 first on `PATH`, both were byte for
byte identical to their rebuilds.

The build metadata of a release is the commit metadata: `version.Version`,
`version.Commit` and `version.Date` hold the version, the commit SHA and the
commit timestamp (`.CommitDate`, RFC 3339 in UTC). The build time is not
stamped, so a rebuild of a tag has the same bytes as the release. Do not
stamp `version.Date` with the build time (`.Date`) again: two builds of the
same commit would then differ in that field and in the SHA-256 of the binary.
The releases `v0.1.0` and `v0.1.1` stamped the build time and cannot be
reproduced bit for bit.

## Yank a bad release

1. Do not delete or force-move the tag; preserve the evidence and signed
   artifacts.
2. Edit the GitHub release, mark it as a pre-release, and add a prominent
   yanked notice explaining the failure and safe replacement version.
3. Remove or disable the bad Homebrew formula and Krew index entry so new
   installs cannot select it.
4. Revert or fix the defect on `main`, add a changelog entry, and release a new
   higher version. Never reuse the bad version number.
