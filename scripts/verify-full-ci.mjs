import { readGh, verifyFullCi } from "./release-reads.mjs";

const repository = "ByteTrue/byspace";
const [option, sha, ...extra] = process.argv.slice(2);
const usageError = option !== "--sha" || !sha || extra.length > 0;
if (usageError) throw new TypeError("Usage: node scripts/verify-full-ci.mjs --sha <40hex>");
const source = process.env.GITHUB_REPOSITORY;
const unexpected = source !== undefined && source !== repository;
if (unexpected) throw new TypeError("Unexpected release repository");

async function api(path) {
  const response = await readGh(["api", `repos/${repository}/${path}`]);
  return JSON.parse(response);
}

process.env.GH_HOST = "github.com";
await verifyFullCi({ api, sha });
console.log("Verified full CI and successful main push for " + sha);
