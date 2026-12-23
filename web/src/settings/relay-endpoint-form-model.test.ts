import { describe, expect, test } from "vitest";
import type { RelayEndpoint } from "@/protocol/messages";
import { openRelayEndpointForm } from "./relay-endpoint-form-model";

const existing: RelayEndpoint[] = [
  {
    id: "relay_home",
    label: "Home VPS",
    address: "relay-home.example.com:443",
    useTls: true,
    internalAddress: null,
    internalUseTls: null,
    enabled: true,
  },
];

describe("relay endpoint form model", () => {
  test("derives the insecure warning from the normalized address", () => {
    const model = openRelayEndpointForm({ existingEndpoints: existing });
    model.setLabel("Work");
    model.setAddress("ws://relay-work.example.com:8080");
    expect(model.getState()).toMatchObject({
      insecureWarning: true,
      canSubmit: true,
    });

    model.setAddress("ws://127.0.0.1:8787");
    expect(model.getState().insecureWarning).toBe(false);

    model.setUseTls(true);
    model.setAddress("relay-work.example.com");
    expect(model.getState()).toMatchObject({ insecureWarning: false, canSubmit: true });
  });

  test("rejects missing, invalid, and duplicate normalized addresses", () => {
    const model = openRelayEndpointForm({ existingEndpoints: existing });
    model.submit();
    expect(model.getState()).toMatchObject({
      showErrors: true,
      canSubmit: false,
      errors: { label: "required", address: "required", internalAddress: null },
    });
    expect(model.submit()).toBeNull();

    model.setLabel("Bad");
    model.setAddress("not a host");
    expect(model.submit()).toBeNull();
    expect(model.getState().errors.address).toBe("invalid");

    model.setAddress("wss://RELAY-HOME.example.com");
    expect(model.submit()).toBeNull();
    expect(model.getState().errors.address).toBe("duplicate");

    model.setInternalAddress("invalid internal");
    expect(model.getState().errors.internalAddress).toBe("invalid");
  });

  test("edits preserve identity and normalize addresses on submit", () => {
    const model = openRelayEndpointForm({
      endpoint: existing[0],
      existingEndpoints: existing,
    });
    model.setLabel("Home updated");
    model.setAddress("WSS://Relay-Home.Example.com/ws");
    model.setInternalAddress("ws://10.0.0.5:8787");
    model.setInternalUseTls(false);
    expect(model.submit()).toEqual({
      id: "relay_home",
      label: "Home updated",
      address: "relay-home.example.com:443",
      useTls: true,
      internalAddress: "10.0.0.5:8787",
      internalUseTls: false,
      enabled: true,
    });
  });
});
