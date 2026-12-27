// Fixtures that only run on one host platform. CI routes the Windows list through the
// go-tests-windows rest shard, and verify:parity includes the current platform's list once
// alongside the shared repo guards.
const PLATFORM_FIXTURES = {
  win32: ["scripts/windows-process.fixture.mjs"],
};

export function fixturesForPlatform(platform = process.platform) {
  return PLATFORM_FIXTURES[platform] ?? [];
}
