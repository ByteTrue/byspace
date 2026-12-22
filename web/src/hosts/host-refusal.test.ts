import { describe, expect, test } from "vitest";
import { i18n } from "@/i18n/i18next";
import { canRecoverWithPassword, resolveHostRefusal } from "./host-refusal";

const t = i18n.t.bind(i18n);

describe("resolveHostRefusal", () => {
  test("maps password refusals to the password form", () => {
    expect(
      resolveHostRefusal({
        rejection: { reason: "password_required", accepts: ["password"] },
        hostName: "Laptop",
        t,
      }),
    ).toMatchObject({ title: "Password required", canEnterPassword: true });
    expect(
      resolveHostRefusal({
        rejection: { reason: "incorrect_password", accepts: ["password"] },
        hostName: "Laptop",
        t,
      }),
    ).toMatchObject({ title: "Incorrect password", canEnterPassword: true });
  });

  test("maps protocol mismatch to update guidance without a password form", () => {
    const presentation = resolveHostRefusal({
      rejection: { reason: "incompatible_protocol", accepts: [] },
      hostName: "Laptop",
      t,
    });
    expect(presentation.title).toContain("Update BySpace");
    expect(presentation.canEnterPassword).toBe(false);
  });

  test("keeps unknown host messages and allows password as a follow-up when accepted", () => {
    const rejection = { reason: "custom_reason", accepts: ["password"], message: "Ask the owner" };
    const presentation = resolveHostRefusal({ rejection, hostName: "Laptop", t });
    expect(presentation.hostMessage).toContain("Ask the owner");
    expect(presentation.canEnterPassword).toBe(true);
    expect(canRecoverWithPassword(rejection)).toBe(true);
  });
});
