import type { DaemonConnection } from "@/daemon/daemon-connection";
import type { ChiefConfigPatch, ChiefRuntimeStatus } from "@/protocol/messages";
import {
  DEFAULT_IDLE_WINDOW_MINUTES,
  TIMEZONE_MODE_AUTO,
  TIMEZONE_MODE_MANUAL,
} from "@/settings/chief-memory";
import { expect, test, type Page } from "../support/fixtures";
import { gotoAppShell, openSettings } from "../support/helpers/app";
import { connectToDaemon } from "../support/helpers/daemon-connection-loader";
import {
  daemonWsRoutePattern,
  getE2EDaemonPort,
  wsRoutePatternForPort,
} from "../support/helpers/daemon-port";
import { connectNewWorkspaceDaemonConnection } from "../support/helpers/new-workspace";
import { getServerId } from "../support/helpers/server-id";
import {
  expectSettingsHeader,
  openHostSection,
  openSettingsHost,
} from "../support/helpers/settings";

type ConfigConnection = Awaited<ReturnType<typeof connectNewWorkspaceDaemonConnection>>;
type ChiefStatusConnection = Pick<DaemonConnection, "connect" | "close" | "getChiefStatus">;

interface ChiefMemoryValues {
  sessionTtlMinutes: number;
  timezone: string;
  timezoneMode: string;
  dreamCron: string;
  dreamModelOverride: string;
}

const SEEDED_MANUAL: ChiefMemoryValues = {
  sessionTtlMinutes: 30,
  timezone: "Europe/Berlin",
  timezoneMode: TIMEZONE_MODE_MANUAL,
  dreamCron: "0 4 * * *",
  dreamModelOverride: "anthropic/claude-opus-4-6",
};

const SEEDED_AUTO: ChiefMemoryValues = {
  sessionTtlMinutes: 15,
  timezone: "",
  timezoneMode: TIMEZONE_MODE_AUTO,
  dreamCron: "",
  dreamModelOverride: "",
};

const REQUIRED_IDLE_WINDOW =
  "Idle window is required. Enter the idle minutes before archiving (0 turns archiving off).";
const REQUIRED_TIMEZONE =
  "Timezone is required in manual mode. Enter an IANA zone name, or switch to auto.";

async function openChiefSection(page: Page): Promise<void> {
  const serverId = getServerId();
  await gotoAppShell(page);
  await openSettings(page);
  await openSettingsHost(page, serverId);
  await openHostSection(page, serverId, "chief");
  await expectSettingsHeader(page, "Chief");
}

async function openChiefMemorySettings(page: Page): Promise<void> {
  await openChiefSection(page);
  await expect(page.getByTestId("chief-memory-card")).toBeVisible();
}

/** The values the card reads out of the daemon config, with the same defaults it applies. */
async function readChiefMemoryValues(connection: ConfigConnection): Promise<ChiefMemoryValues> {
  const chief = (await connection.getDaemonConfig()).config.chief;
  return {
    sessionTtlMinutes: chief?.sessionTtlMinutes ?? DEFAULT_IDLE_WINDOW_MINUTES,
    timezone: chief?.timezone ?? "",
    timezoneMode: chief?.timezoneMode ?? "",
    dreamCron: chief?.dream?.cron ?? "",
    dreamModelOverride: chief?.dream?.modelOverride ?? "",
  };
}

/** An absent mode is not a value the daemon accepts, so it comes back as the mode it infers. */
function resolveStoredMode(values: ChiefMemoryValues): string {
  if (values.timezoneMode === TIMEZONE_MODE_AUTO || values.timezoneMode === TIMEZONE_MODE_MANUAL) {
    return values.timezoneMode;
  }
  return values.timezone === "" ? TIMEZONE_MODE_AUTO : TIMEZONE_MODE_MANUAL;
}

function toChiefPatch(values: ChiefMemoryValues): ChiefConfigPatch {
  return {
    sessionTtlMinutes: values.sessionTtlMinutes,
    timezone: values.timezone,
    timezoneMode: resolveStoredMode(values),
    dream: { cron: values.dreamCron, modelOverride: values.dreamModelOverride },
  };
}

async function writeChiefMemoryValues(
  connection: ConfigConnection,
  values: ChiefMemoryValues,
): Promise<void> {
  await connection.patchDaemonConfig({ chief: toChiefPatch(values) });
}

async function readChiefStatus(): Promise<ChiefRuntimeStatus> {
  const connection = await connectToDaemon<ChiefStatusConnection>({
    connectionIdPrefix: "chief-memory-settings-status",
  });
  try {
    const payload = await connection.getChiefStatus();
    if (!payload.status) {
      throw new Error(`Chief status unavailable: ${payload.error ?? "no status"}`);
    }
    return payload.status;
  } finally {
    await connection.close().catch(() => undefined);
  }
}

function readSessionFrame(message: string | Buffer): {
  type?: string;
  message?: Record<string, unknown> & { type?: string; requestId?: unknown; payload?: unknown };
} | null {
  if (typeof message !== "string") {
    return null;
  }
  try {
    const parsed = JSON.parse(message) as {
      type?: string;
      message?: Record<string, unknown> & { type?: string; requestId?: unknown; payload?: unknown };
    };
    return parsed.type === "session" ? parsed : null;
  } catch {
    return null;
  }
}

function readSessionMessage(
  message: string | Buffer,
): (Record<string, unknown> & { type?: string; requestId?: unknown; payload?: unknown }) | null {
  return readSessionFrame(message)?.message ?? null;
}

/**
 * Resolves on the next daemon config push the browser receives. The socket listener has to be
 * registered before the app opens its daemon socket, so call this before navigating.
 */
function watchDaemonConfigPushes(page: Page): () => Promise<void> {
  let notify: (() => void) | null = null;
  page.on("websocket", (socket) => {
    socket.on("framereceived", (frame) => {
      if (typeof frame.payload !== "string" || !frame.payload.includes("daemon_config_changed")) {
        return;
      }
      const resolve = notify;
      notify = null;
      resolve?.();
    });
  });
  return () =>
    new Promise<void>((resolve, reject) => {
      const timer = setTimeout(
        () => reject(new Error("Timed out waiting for a daemon config push.")),
        20_000,
      );
      notify = () => {
        clearTimeout(timer);
        resolve();
      };
    });
}

test("renders the persisted values and the timezone the daemon reports", async ({ page }) => {
  const connection = await connectNewWorkspaceDaemonConnection({ ownProjects: false });
  const previous = await readChiefMemoryValues(connection);

  try {
    await writeChiefMemoryValues(connection, SEEDED_MANUAL);
    const status = await readChiefStatus();

    await openChiefMemorySettings(page);

    await expect(page.getByTestId("chief-memory-idle-window-input")).toHaveValue("30");
    await expect(page.getByTestId("chief-memory-timezone-input")).toHaveValue("Europe/Berlin");
    await expect(page.getByTestId("chief-memory-dream-cron-input")).toHaveValue("0 4 * * *");
    await expect(page.getByTestId("chief-memory-dream-model-override-input")).toHaveValue(
      "anthropic/claude-opus-4-6",
    );
    await expect(page.getByTestId("chief-memory-effective-timezone")).toHaveText(
      `Chief is scheduling in ${status.timezone}.`,
    );
    await expect(page.getByRole("tablist", { name: "Timezone mode" })).toBeVisible();
    await expect(page.getByTestId("chief-memory-timezone-mode-auto")).toHaveText("Auto");
    await expect(page.getByTestId("chief-memory-timezone-mode-manual")).toHaveText("Manual");
    await expect(page.getByTestId("chief-memory-timezone-mode-manual")).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await expect(page.getByTestId("chief-memory-timezone-mode-auto")).toHaveAttribute(
      "aria-selected",
      "false",
    );
    await expect(page.getByTestId("chief-memory-save")).toBeDisabled();
    await expect(page.getByTestId("chief-memory-reset")).toBeDisabled();
    await expect(page.getByTestId("chief-memory-idle-window-error")).toHaveCount(0);
    await expect(page.getByTestId("chief-memory-timezone-error")).toHaveCount(0);
    await expect(page.getByTestId("chief-memory-save-error")).toHaveCount(0);
  } finally {
    try {
      await writeChiefMemoryValues(connection, previous);
    } finally {
      await connection.close().catch(() => undefined);
    }
  }
});

test("refuses an empty idle window and an empty manual zone without writing to the daemon", async ({
  page,
}) => {
  const connection = await connectNewWorkspaceDaemonConnection({ ownProjects: false });
  const previous = await readChiefMemoryValues(connection);

  try {
    await writeChiefMemoryValues(connection, SEEDED_MANUAL);
    await openChiefMemorySettings(page);

    const idleInput = page.getByTestId("chief-memory-idle-window-input");
    const idleError = page.getByTestId("chief-memory-idle-window-error");
    const save = page.getByTestId("chief-memory-save");

    await idleInput.fill("");

    await expect(idleError).toHaveText(REQUIRED_IDLE_WINDOW);
    await expect(idleError).toHaveAttribute("role", "alert");
    const idleErrorId = await idleError.getAttribute("id");
    expect(idleErrorId).toBeTruthy();
    await expect(idleInput).toHaveAttribute("aria-describedby", idleErrorId ?? "");
    await expect(idleInput).toHaveAttribute("aria-invalid", "true");
    await expect(save).toBeDisabled();
    await expect
      .poll(async () => (await readChiefMemoryValues(connection)).sessionTtlMinutes)
      .toBe(30);

    await idleInput.fill("30");
    await expect(idleError).toHaveCount(0);
    await expect(idleInput).not.toHaveAttribute("aria-describedby");

    const zoneInput = page.getByTestId("chief-memory-timezone-input");
    const zoneError = page.getByTestId("chief-memory-timezone-error");

    await zoneInput.fill("");

    await expect(zoneError).toHaveText(REQUIRED_TIMEZONE);
    await expect(zoneError).toHaveAttribute("role", "alert");
    const zoneErrorId = await zoneError.getAttribute("id");
    expect(zoneErrorId).toBeTruthy();
    await expect(zoneInput).toHaveAttribute("aria-describedby", zoneErrorId ?? "");
    await expect(zoneInput).toHaveAttribute("aria-invalid", "true");
    await expect(save).toBeDisabled();
    await expect
      .poll(async () => (await readChiefMemoryValues(connection)).timezone)
      .toBe("Europe/Berlin");
  } finally {
    try {
      await writeChiefMemoryValues(connection, previous);
    } finally {
      await connection.close().catch(() => undefined);
    }
  }
});

test("saves the idle window, the timezone and the Dream settings the daemon then holds", async ({
  page,
}) => {
  const connection = await connectNewWorkspaceDaemonConnection({ ownProjects: false });
  const previous = await readChiefMemoryValues(connection);

  try {
    await writeChiefMemoryValues(connection, SEEDED_AUTO);
    await openChiefMemorySettings(page);

    await page.getByTestId("chief-memory-idle-window-input").fill("45");
    await page.getByTestId("chief-memory-timezone-mode-manual").click();
    await page.getByTestId("chief-memory-timezone-input").fill("Asia/Shanghai");
    await page.getByTestId("chief-memory-dream-cron-input").fill("0 5 * * *");
    await page
      .getByTestId("chief-memory-dream-model-override-input")
      .fill("anthropic/claude-opus-4-6");

    const save = page.getByTestId("chief-memory-save");
    await expect(save).toBeEnabled();
    await save.click();

    await expect
      .poll(async () => await readChiefMemoryValues(connection))
      .toEqual({
        sessionTtlMinutes: 45,
        timezone: "Asia/Shanghai",
        timezoneMode: TIMEZONE_MODE_MANUAL,
        dreamCron: "0 5 * * *",
        dreamModelOverride: "anthropic/claude-opus-4-6",
      });

    // The card re-reads what the daemon saved rather than keeping its own copy.
    await expect(page.getByTestId("chief-memory-effective-timezone")).toHaveText(
      "Chief is scheduling in Asia/Shanghai.",
    );
    await expect(save).toBeDisabled();
    await expect(page.getByTestId("chief-memory-save-error")).toHaveCount(0);
  } finally {
    try {
      await writeChiefMemoryValues(connection, previous);
    } finally {
      await connection.close().catch(() => undefined);
    }
  }
});

test("disables the zone field in auto mode and saves each mode switch", async ({ page }) => {
  const connection = await connectNewWorkspaceDaemonConnection({ ownProjects: false });
  const previous = await readChiefMemoryValues(connection);

  try {
    await writeChiefMemoryValues(connection, SEEDED_MANUAL);
    await openChiefMemorySettings(page);

    const zoneInput = page.getByTestId("chief-memory-timezone-input");
    const save = page.getByTestId("chief-memory-save");
    await expect(zoneInput).toBeEnabled();
    await expect(zoneInput).toHaveValue("Europe/Berlin");

    await page.getByTestId("chief-memory-timezone-mode-auto").click();
    await expect(zoneInput).toBeDisabled();
    await expect(zoneInput).toHaveValue("");
    await expect(page.getByTestId("chief-memory-timezone-mode-auto")).toHaveAttribute(
      "aria-selected",
      "true",
    );
    await save.click();

    await expect
      .poll(async () => {
        const values = await readChiefMemoryValues(connection);
        return `${values.timezoneMode}|${values.timezone}`;
      })
      .toBe(`${TIMEZONE_MODE_AUTO}|`);
    // The pin is still in the draft, but auto mode sends no zone, so there is nothing to save.
    await expect(save).toBeDisabled();
    await expect(page.getByTestId("chief-memory-reset")).toBeDisabled();

    await page.getByTestId("chief-memory-timezone-mode-manual").click();
    // The draft kept the pin the auto patch dropped, so switching back restores it instead of
    // asking for a zone again.
    await expect(zoneInput).toBeEnabled();
    await expect(zoneInput).toHaveValue("Europe/Berlin");
    await expect(page.getByTestId("chief-memory-timezone-error")).toHaveCount(0);
    await save.click();

    await expect
      .poll(async () => {
        const values = await readChiefMemoryValues(connection);
        return `${values.timezoneMode}|${values.timezone}`;
      })
      .toBe(`${TIMEZONE_MODE_MANUAL}|Europe/Berlin`);
  } finally {
    try {
      await writeChiefMemoryValues(connection, previous);
    } finally {
      await connection.close().catch(() => undefined);
    }
  }
});

test("shows the daemon's reason when it refuses a value, and clears it on the next edit", async ({
  page,
}) => {
  const connection = await connectNewWorkspaceDaemonConnection({ ownProjects: false });
  const previous = await readChiefMemoryValues(connection);

  try {
    await writeChiefMemoryValues(connection, SEEDED_MANUAL);
    await openChiefMemorySettings(page);

    const idleInput = page.getByTestId("chief-memory-idle-window-input");
    const zoneInput = page.getByTestId("chief-memory-timezone-input");
    const cronInput = page.getByTestId("chief-memory-dream-cron-input");
    const save = page.getByTestId("chief-memory-save");
    const saveError = page.getByTestId("chief-memory-save-error");

    await idleInput.fill("-5");
    await save.click();
    await expect(saveError).toBeVisible();
    await expect(saveError).toContainText("Unable to save Chief memory settings");
    await expect(saveError).toContainText(
      "chief.sessionTtlMinutes: must be a non-negative integer",
    );
    await expect
      .poll(async () => (await readChiefMemoryValues(connection)).sessionTtlMinutes)
      .toBe(30);
    await expect(idleInput).toHaveValue("-5");

    await idleInput.fill("30");
    await cronInput.fill("not a cron");
    await save.click();
    await expect(saveError).toContainText(
      "chief.dream.cron: expected exactly 5 fields, found 3: [not a cron]",
    );
    await expect
      .poll(async () => (await readChiefMemoryValues(connection)).dreamCron)
      .toBe("0 4 * * *");

    await cronInput.fill("0 4 * * *");
    await zoneInput.fill("Mars/Olympus");
    await save.click();
    await expect(saveError).toContainText('chief.timezone: unknown time zone "Mars/Olympus"');
    await expect
      .poll(async () => (await readChiefMemoryValues(connection)).timezone)
      .toBe("Europe/Berlin");

    // Editing clears the refusal, and Reset puts the seeded draft back.
    await zoneInput.fill("Europe/Berlin");
    await expect(saveError).toHaveCount(0);
    await idleInput.fill("99");
    await page.getByTestId("chief-memory-reset").click();
    await expect(idleInput).toHaveValue("30");
    await expect(zoneInput).toHaveValue("Europe/Berlin");
    await expect(cronInput).toHaveValue("0 4 * * *");
    await expect(save).toBeDisabled();
  } finally {
    try {
      await writeChiefMemoryValues(connection, previous);
    } finally {
      await connection.close().catch(() => undefined);
    }
  }
});

test("keeps an edit in progress across an unrelated config change and adopts its own while clean", async ({
  page,
}) => {
  const nextPush = watchDaemonConfigPushes(page);
  const connection = await connectNewWorkspaceDaemonConnection({ ownProjects: false });
  const previous = await readChiefMemoryValues(connection);
  const previousAppendSystemPrompt = (await connection.getDaemonConfig()).config.appendSystemPrompt;

  try {
    await writeChiefMemoryValues(connection, SEEDED_MANUAL);
    await openChiefMemorySettings(page);

    const idleInput = page.getByTestId("chief-memory-idle-window-input");
    const save = page.getByTestId("chief-memory-save");

    await idleInput.fill("45");
    const unrelatedPush = nextPush();
    await connection.patchDaemonConfig({ appendSystemPrompt: "e2e unrelated config change" });
    await unrelatedPush;

    await expect(idleInput).toHaveValue("45");
    await expect(save).toBeEnabled();

    await page.getByTestId("chief-memory-reset").click();
    await expect(idleInput).toHaveValue("30");

    const ownPush = nextPush();
    await connection.patchDaemonConfig({ chief: { sessionTtlMinutes: 90 } });
    await ownPush;

    await expect(idleInput).toHaveValue("90");
    await expect(save).toBeDisabled();
  } finally {
    try {
      await connection.patchDaemonConfig({ appendSystemPrompt: previousAppendSystemPrompt });
      await writeChiefMemoryValues(connection, previous);
    } finally {
      await connection.close().catch(() => undefined);
    }
  }
});

test("shows no Chief memory values while the daemon is unreachable", async ({ page }) => {
  await page.routeWebSocket(wsRoutePatternForPort(getE2EDaemonPort()), async (ws) => {
    await ws.close({ code: 1008, reason: "The local daemon is disconnected." });
  });

  await openChiefSection(page);

  await expect(page.getByTestId("chief-memory-loading")).toBeVisible();
  await expect(page.getByTestId("chief-memory-card")).toHaveCount(0);
  await expect(page.getByTestId("chief-memory-save")).toHaveCount(0);

  // The host badge lives on the daemon section, and there it reports the dropped connection.
  await openSettingsHost(page, getServerId());
  await expect
    .poll(async () => (await page.getByTestId("host-page-identity").textContent()) ?? "")
    .not.toBe("Online");
});

// Synthetic: a real daemon answers both requests promptly, so the loading state is only reachable
// by holding the responses back. Everything else still travels to the real daemon.
test("stays in its loading state until both the config and the Chief status arrive", async ({
  page,
}) => {
  const releases: { config?: () => void; status?: () => void } = {};
  const held = { config: false, status: false };

  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((message) => {
      server.send(message);
    });
    server.onMessage(async (message) => {
      const response = readSessionMessage(message);
      if (!held.config && response?.type === "get_daemon_config_response") {
        held.config = true;
        await new Promise<void>((resolve) => {
          releases.config = resolve;
        });
      }
      if (!held.status && response?.type === "chief.get_status.response") {
        held.status = true;
        await new Promise<void>((resolve) => {
          releases.status = resolve;
        });
      }
      ws.send(message);
    });
  });

  await openChiefSection(page);

  await expect(page.getByTestId("chief-memory-loading")).toBeVisible();
  await expect(page.getByTestId("chief-memory-card")).toHaveCount(0);

  if (!releases.config || !releases.status) {
    throw new Error("The daemon never answered the held requests.");
  }
  releases.config();
  await expect(page.getByTestId("chief-memory-loading")).toBeVisible();

  releases.status();
  await expect(page.getByTestId("chief-memory-card")).toBeVisible();
});

// Synthetic: the isolated daemon always has a Chief bridge, so it never answers without a status.
test("shows the Chief status error instead of an empty card when no status arrives", async ({
  page,
}) => {
  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((message) => {
      const request = readSessionMessage(message);
      if (request?.type === "chief.get_status.request" && typeof request.requestId === "string") {
        ws.send(
          JSON.stringify({
            type: "session",
            message: {
              type: "chief.get_status.response",
              payload: {
                requestId: request.requestId,
                status: null,
                error: "chief service unavailable",
              },
            },
          }),
        );
        return;
      }
      server.send(message);
    });
    server.onMessage((message) => {
      ws.send(message);
    });
  });

  await openChiefSection(page);

  await expect(page.getByTestId("chief-memory-status-error")).toBeVisible();
  await expect(page.getByTestId("chief-memory-status-error")).toContainText(
    "Unable to load Chief status",
  );
  await expect(page.getByTestId("chief-memory-status-error")).toContainText(
    "chief service unavailable",
  );
  await expect(page.getByTestId("chief-memory-card")).toHaveCount(0);
});

// Synthetic: the daemon returns a status and an error together only when a refresh fails after a
// status was already held, which a fresh browser session cannot produce on its own.
test("keeps the card and reports the error when a status arrives with an error", async ({
  page,
}) => {
  let augmented = false;

  await page.routeWebSocket(daemonWsRoutePattern(), (ws) => {
    const server = ws.connectToServer();
    ws.onMessage((message) => {
      server.send(message);
    });
    server.onMessage((message) => {
      const frame = readSessionFrame(message);
      if (!augmented && frame?.message?.type === "chief.get_status.response") {
        augmented = true;
        const payload = (frame.message.payload ?? {}) as Record<string, unknown>;
        ws.send(
          JSON.stringify({
            ...frame,
            message: {
              ...frame.message,
              payload: { ...payload, error: "chief status refresh failed" },
            },
          }),
        );
        return;
      }
      ws.send(message);
    });
  });

  await openChiefMemorySettings(page);

  await expect(page.getByTestId("chief-memory-card")).toBeVisible();
  await expect(page.getByTestId("chief-memory-status-error")).toBeVisible();
  await expect(page.getByTestId("chief-memory-status-error")).toContainText(
    "chief status refresh failed",
  );
  await expect(page.getByTestId("chief-memory-idle-window-input")).toBeVisible();
});
