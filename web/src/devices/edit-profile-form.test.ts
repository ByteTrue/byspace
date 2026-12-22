import { Buffer } from "buffer";
import { describe, expect, it } from "vitest";
import {
  openEditProfileForm,
  type EditProfileForm,
  type EditProfileSnapshot,
  type ProfileHost,
} from "./edit-profile-form";

const PNG = Uint8Array.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 1, 2, 3]);
const PNG_BASE64 = Buffer.from(PNG).toString("base64");
const FILE_AT_PROTOCOL_LIMIT = new Uint8Array(540_000);
const FILE_ONE_BYTE_OVER_PROTOCOL_LIMIT = new Uint8Array(540_001);

const mo: EditProfileSnapshot = { label: "Mo", avatarRevision: null, currentAvatarUri: null };
const moWithImage: EditProfileSnapshot = {
  label: "Mo",
  avatarRevision: "custom:1",
  currentAvatarUri: "data:image/png;base64,AAAA",
};

function pick(form: EditProfileForm, bytes: Uint8Array, mimeType = "image/png") {
  return form.chooseImage(async () => ({ mimeType, readBytes: async () => bytes }));
}

function createFakeHost(
  options: { holdRename?: boolean; refuse?: { name?: string; avatar?: string } } = {},
) {
  const sent: string[] = [];
  let renameStarted: () => void = () => {};
  const renameStartedSignal = new Promise<void>((resolve) => {
    renameStarted = resolve;
  });
  let releaseRename: () => void = () => {};
  const renameHeld = options.holdRename
    ? new Promise<void>((resolve) => {
        releaseRename = resolve;
      })
    : Promise.resolve();
  const host: ProfileHost = {
    updateAccessAccount: async ({ label }) => {
      sent.push(`name:${label}`);
      renameStarted();
      await renameHeld;
      if (options.refuse?.name) throw new Error(options.refuse.name);
      return undefined;
    },
    setAccessAccountAvatar: async ({ source }) => {
      sent.push(source.type === "upload" ? `avatar:upload:${source.data}` : "avatar:default");
      if (options.refuse?.avatar) throw new Error(options.refuse.avatar);
      return undefined;
    },
  };
  return { host, sent, renameStarted: renameStartedSignal, releaseRename: () => releaseRename() };
}

describe("edit profile form", () => {
  it("saves a trimmed changed name only, and refuses invalid names", async () => {
    const form = openEditProfileForm(mo);
    expect(form.getState().canSubmit).toBe(false);
    form.setName("  Moe  ");
    expect(form.getState().canSubmit).toBe(true);
    const fake = createFakeHost();
    expect(await form.save(fake.host)).toBe(true);
    expect(fake.sent).toEqual(["name:Moe"]);

    for (const invalid of ["   ", "x".repeat(129)]) {
      form.setName(invalid);
      expect(form.getState().canSubmit).toBe(false);
      expect(await form.save({ ...createFakeHost().host })).toBe(false);
    }
  });

  it("previews an upload, validates protocol size, and keeps previous choice on refused pick", async () => {
    const form = openEditProfileForm(mo);
    await pick(form, PNG);
    expect(form.getState().previewUri).toBe(`data:image/png;base64,${PNG_BASE64}`);
    await pick(form, FILE_AT_PROTOCOL_LIMIT);
    expect(form.getState().error).toBeNull();
    await pick(form, FILE_ONE_BYTE_OVER_PROTOCOL_LIMIT);
    expect(form.getState().error).toEqual({ scope: "avatar", reason: "tooLarge" });
    const fake = createFakeHost();
    await form.save(fake.host);
    expect(fake.sent).toEqual([`avatar:upload:${"A".repeat(720_000)}`]);
  });

  it("sends the name first and does not resend it when retrying a refused avatar", async () => {
    const refused = createFakeHost({ refuse: { avatar: "Avatar must be a square image" } });
    const form = openEditProfileForm(mo);
    form.setName("Moe");
    await pick(form, PNG);
    expect(await form.save(refused.host)).toBe(false);
    expect(refused.sent).toEqual(["name:Moe", `avatar:upload:${PNG_BASE64}`]);
    expect(form.getState().error).toEqual({
      scope: "avatar",
      message: "Avatar must be a square image",
    });
    const retry = createFakeHost();
    expect(await form.save(retry.host)).toBe(true);
    expect(retry.sent).toEqual([`avatar:upload:${PNG_BASE64}`]);
  });

  it("drops the host image when using initials", async () => {
    const form = openEditProfileForm(moWithImage);
    expect(form.getState().canUseInitials).toBe(true);
    form.useInitials();
    expect(form.getState().previewUri).toBeNull();
    const fake = createFakeHost();
    await form.save(fake.host);
    expect(fake.sent).toEqual(["avatar:default"]);
  });
});
