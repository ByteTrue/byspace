# Windows evaluation notices

The exact Metro inputs listed here declare MIT but ship no standalone license
in their npm packages. The build never requests these URLs.

For each package version, sources.json records the official npm version
metadata URL, dist.integrity matched against the lockfile, and gitHead.
For a license file, source points at the upstream LICENSE at that commit.
SHA256 is over the original UTF-8 text with LF line endings. Three Meta
repositories/revisions have byte-identical text and share meta.LICENSE.
The other two texts come from Radix Primitives and Expo. The two Metro
directories are independently checked against the lockfile.

For entries without a file, source points at the actual upstream package.json.
The recorded non-truncated Git trees at those commits contained no separate
license, notice, copying or copyright file. The package metadata declares MIT.
Neither a generic license nor the author field supplies an upstream copyright
notice. Keep these entries under review until the respective maintainers or
a verified version-specific source provide it. Recheck all pins on upgrades.

Run `node --test scripts/npm-notices.test.mjs` from the repository root.
This inventory records provenance for local evaluation. It does not authorize
redistribution or certify all transitive notices.
