import { existsSync, readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { describe, expect, it } from "vitest";
import { SPONSORS, SPONSOR_CONTACT_HREF, sponsorHref } from "./sponsors";

const REPO_ROOT = fileURLToPath(new URL("../../../../", import.meta.url));
const WEBSITE_PUBLIC = fileURLToPath(new URL("../../public", import.meta.url));
const READMES = ["README.md", "README.zh-CN.md", "README.ja.md", "README.ko.md"];

const ACME = {
  name: "Acme",
  url: "https://acme.dev",
  logo: { onDark: "", onLight: "" },
  description: "",
};

describe("sponsorHref", () => {
  it("tags a website link with the surface it is shown on", () => {
    expect(sponsorHref(ACME, "website", "docs-footer")).toBe(
      "https://acme.dev/?utm_source=paseo&utm_medium=website&utm_campaign=sponsor&utm_content=docs-footer",
    );
  });

  it("tags a link outside the website with its channel only", () => {
    expect(sponsorHref(ACME, "x")).toBe(
      "https://acme.dev/?utm_source=paseo&utm_medium=x&utm_campaign=sponsor",
    );
  });
});

// This website still describes upstream Paseo. Attribution does not imply sponsorship of the fork.
describe("BySpace README attribution", () => {
  it.each(READMES)("credits upstream without claiming its sponsors in %s", (readme) => {
    const text = readFileSync(`${REPO_ROOT}${readme}`, "utf8");
    expect(text).toMatch(/^# BySpace\r?\n/);
    expect(text).toContain("[PASEO](https://github.com/getpaseo/paseo)");
    expect(text).toContain("](LICENSE)");
    expect(text).toContain("](third_party/)");
    expect(text).not.toContain("<!-- Sponsors:");
    expect(text).not.toContain("utm_campaign=sponsor");
    expect(text).not.toMatch(/paseo\.sh\/(?:zh-CN\/)?sponsor/);
  });
});

describe("SPONSORS", () => {
  it.each(SPONSORS)("ships both logo inks for $name", (sponsor) => {
    expect(existsSync(`${WEBSITE_PUBLIC}${sponsor.logo.onDark}`)).toBe(true);
    expect(existsSync(`${WEBSITE_PUBLIC}${sponsor.logo.onLight}`)).toBe(true);
  });

  it.each(SPONSORS)("tags the upstream README URL for $name", (sponsor) => {
    const url = new URL(sponsorHref(sponsor, "readme"));
    expect(url.searchParams.get("utm_source")).toBe("paseo");
    expect(url.searchParams.get("utm_medium")).toBe("readme");
    expect(url.searchParams.get("utm_campaign")).toBe("sponsor");
  });
});

describe("SPONSOR_CONTACT_HREF", () => {
  it("opens an email to Mo about sponsorship", () => {
    expect(SPONSOR_CONTACT_HREF).toBe("mailto:mo@paseo.sh?subject=Paseo%20sponsorship");
  });
});
