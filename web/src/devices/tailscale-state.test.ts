import { describe, expect, it } from "vitest";
import type { TailscaleStatus } from "@/protocol/messages";
import { resolveTailscaleControlState, type TailscaleControlStateInput } from "./tailscale-state";

const baseInput: TailscaleControlStateInput = {
  status: undefined,
  statusUpdatedAt: 0,
  statusError: false,
  changePending: false,
  changeError: false,
  refreshPending: false,
  refreshError: false,
  refreshSubmittedAt: 0,
};
const unavailable: TailscaleStatus = { ip: null, address: null, state: "unavailable" };
const waiting: TailscaleStatus = { ip: null, address: "100.101.102.103:6767", state: "waiting" };
const off: TailscaleStatus = { ip: "100.101.102.103", address: null, state: "off" };
const on: TailscaleStatus = { ip: "100.101.102.103", address: "100.101.102.103:6767", state: "on" };

describe("resolveTailscaleControlState", () => {
  it("reserves the switch space without Refresh during initial load", () => {
    expect(resolveTailscaleControlState(baseInput)).toEqual({
      value: null,
      showSwitch: true,
      switchDisabled: true,
      showRefresh: false,
      refreshing: false,
      refreshDisabled: false,
      showInstallLink: false,
      address: null,
      errorKey: null,
    });
  });
  it("shows Refresh, install link, and a disabled switch when unavailable", () => {
    expect(
      resolveTailscaleControlState({ ...baseInput, status: unavailable, statusUpdatedAt: 1000 }),
    ).toEqual({
      value: false,
      showSwitch: true,
      switchDisabled: true,
      showRefresh: true,
      refreshing: false,
      refreshDisabled: false,
      showInstallLink: true,
      address: null,
      errorKey: null,
    });
  });
  it("shows Refresh alongside the enabled switch when waiting", () => {
    expect(
      resolveTailscaleControlState({ ...baseInput, status: waiting, statusUpdatedAt: 1000 }),
    ).toMatchObject({ value: true, showRefresh: true, switchDisabled: false });
  });
  it("hides Refresh when off or on and reports address only when on", () => {
    expect(
      resolveTailscaleControlState({ ...baseInput, status: off, statusUpdatedAt: 2000 }),
    ).toMatchObject({ value: false, showRefresh: false, address: null });
    expect(
      resolveTailscaleControlState({ ...baseInput, status: on, statusUpdatedAt: 3000 }),
    ).toMatchObject({ value: true, showRefresh: false, address: "100.101.102.103:6767" });
  });
  it("reports status errors and blocks concurrent actions", () => {
    expect(resolveTailscaleControlState({ ...baseInput, statusError: true })).toMatchObject({
      showSwitch: false,
      showRefresh: true,
      errorKey: "devices.tailscale.statusError",
    });
    expect(
      resolveTailscaleControlState({
        ...baseInput,
        status: waiting,
        statusUpdatedAt: 1000,
        changePending: true,
        changePendingEnabled: false,
      }),
    ).toMatchObject({ value: false, switchDisabled: true, refreshDisabled: true });
  });
});
