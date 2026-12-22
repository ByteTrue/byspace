import { describe, expect, test } from "vitest";
import {
  DAEMON_PASSWORD_MAX_BYTES,
  DAEMON_PASSWORD_MIN_CHARS,
  openDaemonPasswordForm,
  shouldSyncHostProfilePassword,
} from "./daemon-password-form-model";

describe("daemon password form model", () => {
  test("disabling access control removes the password and cannot become a password change", () => {
    const form = openDaemonPasswordForm({
      mode: "disableAccessControl",
      isLocalCredential: false,
    });

    form.backToChangeStep();
    expect(form.getState().step).toBe("disableAccessControl");

    expect(form.beginSubmit()).toEqual({ valid: false });
    expect(form.getState().fieldErrors.currentPassword).toBe("current_password_required");

    form.setCurrentPassword("secret-pass");
    expect(form.beginSubmit()).toEqual({
      valid: true,
      payload: { password: null, currentPassword: "secret-pass" },
    });

    form.finishSubmitError({
      code: "incorrect_password",
      message: "Current password is incorrect",
    });
    expect(form.getState().fieldErrors.currentPassword).toBe("incorrect_password");
  });

  test("set mode validates min 8 chars, max 72 UTF-8 bytes, and confirmation match", () => {
    const form = openDaemonPasswordForm({ mode: "set", isLocalCredential: false });
    form.setNewPassword("        ");
    form.setConfirmPassword("        ");
    expect(form.beginSubmit()).toEqual({ valid: false });
    expect(form.getState().fieldErrors.newPassword).toBe("invalid_password");

    form.setNewPassword("1234567");
    form.setConfirmPassword("1234567");
    expect(form.beginSubmit()).toEqual({ valid: false });
    expect(form.getState().fieldErrors.newPassword).toBe("too_short");

    form.setNewPassword("12345678");
    form.setConfirmPassword("87654321");
    expect(form.beginSubmit()).toEqual({ valid: false });
    expect(form.getState().fieldErrors.newPassword).toBeNull();
    expect(form.getState().fieldErrors.confirmPassword).toBe("mismatch");

    const over72Bytes = "🔐".repeat(19);
    form.setNewPassword(over72Bytes);
    form.setConfirmPassword(over72Bytes);
    expect(form.beginSubmit()).toEqual({ valid: false });
    expect(form.getState().fieldErrors.newPassword).toBe("too_long");

    const exact72 = "a".repeat(DAEMON_PASSWORD_MAX_BYTES);
    form.setNewPassword(exact72);
    form.setConfirmPassword(exact72);
    expect(form.beginSubmit()).toEqual({ valid: true, payload: { password: exact72 } });
    expect(form.getState().submitting).toBe(true);
    form.finishSubmitSuccess();
    expect(form.getState().submitting).toBe(false);

    const exactMin = "a".repeat(DAEMON_PASSWORD_MIN_CHARS);
    form.setNewPassword(exactMin);
    form.setConfirmPassword(exactMin);
    expect(form.beginSubmit()).toEqual({ valid: true, payload: { password: exactMin } });
  });

  test("change mode requires current password remotely and maps server errors", () => {
    const form = openDaemonPasswordForm({ mode: "change", isLocalCredential: false });
    const next = "new-secret-123";
    form.setNewPassword(next);
    form.setConfirmPassword(next);
    expect(form.beginSubmit()).toEqual({ valid: false });
    expect(form.getState().fieldErrors.currentPassword).toBe("current_password_required");

    form.setCurrentPassword("wrong-current");
    expect(form.beginSubmit()).toEqual({
      valid: true,
      payload: { password: next, currentPassword: "wrong-current" },
    });

    form.finishSubmitError({
      code: "incorrect_password",
      message: "Current password is incorrect",
    });
    expect(form.getState().submitting).toBe(false);
    expect(form.getState().fieldErrors.currentPassword).toBe("incorrect_password");
    expect(form.getState().submitError).toBeNull();
    expect(form.getState().newPassword).toBe(next);
    expect(form.getState().confirmPassword).toBe(next);

    form.finishSubmitError({ message: "Network timeout" });
    expect(form.getState().submitError).toBe("Network timeout");
  });

  test("change mode omits current password on local-credential sessions", () => {
    const form = openDaemonPasswordForm({ mode: "change", isLocalCredential: true });
    form.setNewPassword("recovered-secret");
    form.setConfirmPassword("recovered-secret");
    expect(form.beginSubmit()).toEqual({
      valid: true,
      payload: { password: "recovered-secret" },
    });
  });

  test("remove step carries current password and submits password=null", () => {
    const form = openDaemonPasswordForm({ mode: "change", isLocalCredential: false });
    form.setCurrentPassword("my-current-pw");
    form.enterRemoveStep();
    expect(form.getState().step).toBe("remove");
    expect(form.getState().currentPassword).toBe("my-current-pw");
    expect(form.beginSubmit()).toEqual({
      valid: true,
      payload: { password: null, currentPassword: "my-current-pw" },
    });
    form.finishSubmitError({
      code: "incorrect_password",
      message: "Current password is incorrect",
    });
    expect(form.getState().fieldErrors.currentPassword).toBe("incorrect_password");
    form.backToChangeStep();
    expect(form.getState().step).toBe("change");
  });

  test("shouldSyncHostProfilePassword skips local-only profiles using local credential", () => {
    expect(
      shouldSyncHostProfilePassword({
        localCredentialAuth: true,
        connections: [
          { id: "direct:127.0.0.1:6777", type: "directTcp", endpoint: "127.0.0.1:6777" },
        ],
      }),
    ).toBe(false);
    expect(
      shouldSyncHostProfilePassword({
        localCredentialAuth: true,
        connections: [
          { id: "direct:127.0.0.1:6777", type: "directTcp", endpoint: "127.0.0.1:6777" },
          {
            id: "relay:relay.example:443",
            type: "relay",
            relayEndpoint: "relay.example:443",
            daemonPublicKeyB64: "pk",
          },
        ],
      }),
    ).toBe(true);
    expect(
      shouldSyncHostProfilePassword({
        localCredentialAuth: false,
        connections: [
          { id: "direct:127.0.0.1:6777", type: "directTcp", endpoint: "127.0.0.1:6777" },
        ],
      }),
    ).toBe(true);
  });
});

describe("daemon password form concurrent errors", () => {
  test("set step surfaces current_password_required as a visible submit error", () => {
    const form = openDaemonPasswordForm({ mode: "set", isLocalCredential: false });
    form.setNewPassword("valid-password-123");
    form.setConfirmPassword("valid-password-123");
    expect(form.beginSubmit()).toEqual({
      valid: true,
      payload: { password: "valid-password-123" },
    });
    form.finishSubmitError({
      code: "current_password_required",
      message: "Current password is required",
    });
    expect(form.getState().submitError).toBe("Current password is required");
    expect(form.getState().fieldErrors.currentPassword).toBeNull();
  });
});
