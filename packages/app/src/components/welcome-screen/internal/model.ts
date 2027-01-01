import type { AddHostCapabilities, AddHostMethod } from "@/hosts/add-host";

/** `manual` opens the methods the user types or pastes, behind the QR scanner. */
export type ConnectAction = AddHostMethod | "manual";

export interface ConnectButton {
  action: ConnectAction;
  variant: "default" | "secondary" | "ghost";
}

/**
 * The connect buttons, by row. They depend on what this app can do and on nothing the user picks
 * on the screen, so they never move or swap while the user reads the setup steps.
 */
export function connectButtonRows({ scan, ssh }: AddHostCapabilities): ConnectButton[][] {
  if (scan) {
    return [[{ action: "scan", variant: "default" }], [{ action: "manual", variant: "ghost" }]];
  }
  if (ssh) {
    return [
      [{ action: "link", variant: "default" }],
      [
        { action: "direct", variant: "secondary" },
        { action: "ssh", variant: "secondary" },
      ],
    ];
  }
  return [
    [
      { action: "link", variant: "default" },
      { action: "direct", variant: "secondary" },
    ],
  ];
}

export const INSTALL_METHODS = ["npm", "docker", "desktop"] as const;
export type InstallMethod = (typeof INSTALL_METHODS)[number];

export const DOWNLOAD_URL = "https://github.com/ByteTrue/byspace/releases";
export const DOCKER_GUIDE_URL =
  "https://github.com/ByteTrue/byspace/blob/HEAD/public-docs/server/docker.md";

const DOCKER_COMMAND = `docker run --pull=never -d --name byspace \\
  -p 127.0.0.1:6867:6867 \\
  -v byspace-home:/home/byspace \\
  byspace:local`;

export type InstallStepDetail =
  /** Text to copy. `copies` is what lands on the clipboard when it is more than what is shown. */
  | { kind: "copy"; text: string; copies?: string }
  | { kind: "download" }
  | { kind: "guide"; href: string };

export interface InstallStep {
  textKey: string;
  /** The label of the control the step names, so the step always matches what the user will see. */
  mentionsKey?: string;
  linkField?: "links.local" | "links.localIPv4";
  detail?: InstallStepDetail;
}

export interface InstallContext {
  /** Browser hostname, omitted on native and desktop. */
  hostname?: string;
  /** The app has a QR scanner, so pairing ends in a code to scan instead of a link to paste. */
  canScan: boolean;
  /** The app runs on a phone, where a download would land on the wrong device. */
  onPhone: boolean;
}

export function installSteps(
  method: InstallMethod,
  { canScan, onPhone, hostname }: InstallContext,
): InstallStep[] {
  switch (method) {
    case "npm":
      if (!onPhone && !canScan && (hostname === "localhost" || hostname === "127.0.0.1")) {
        return [
          {
            textKey: "onboarding.install.npm.localInvite",
            detail: {
              kind: "copy",
              text: "byspace access invite --add-device owner --expires 10m",
            },
          },
          {
            textKey: "onboarding.install.npm.pasteLocalInvite",
            mentionsKey: "pairing.connectionMethods.pasteLink.title",
            linkField: hostname === "localhost" ? "links.local" : "links.localIPv4",
          },
        ];
      }
      return [
        {
          textKey: "onboarding.install.npm.install",
          detail: { kind: "download" },
        },
        {
          textKey: "onboarding.install.npm.start",
          detail: { kind: "copy", text: "byspace daemon start" },
        },
        {
          textKey: canScan
            ? "onboarding.install.npm.getQrCode"
            : "onboarding.install.npm.getPairingLink",
        },
      ];
    case "docker":
      return [
        {
          textKey: "onboarding.install.docker.run",
          detail: { kind: "copy", text: DOCKER_COMMAND },
        },
        {
          textKey: "onboarding.install.docker.connect",
          mentionsKey: "pairing.connectionMethods.direct.title",
          detail: { kind: "guide", href: DOCKER_GUIDE_URL },
        },
      ];
    case "desktop":
      return [
        {
          textKey: "onboarding.install.desktop.install",
          detail: onPhone
            ? { kind: "copy", text: "github.com/ByteTrue/byspace/releases", copies: DOWNLOAD_URL }
            : { kind: "download" },
        },
        { textKey: "onboarding.install.desktop.openSettings" },
        { textKey: "onboarding.install.desktop.selectHost" },
        {
          textKey: "onboarding.install.desktop.pairDevice",
          mentionsKey: "settings.host.pairDevices.rowTitle",
        },
      ];
  }
}
