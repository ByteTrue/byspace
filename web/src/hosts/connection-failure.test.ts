import { describe, expect, it } from "vitest";
import { DaemonConnectionTestError } from "@/utils/test-daemon-connection";
import { classifyConnectionFailure, formatConnectionFailureDetails } from "./connection-failure";

describe("classifyConnectionFailure", () => {
  it.each([
    ["connect ETIMEDOUT", "timeout"],
    ["Connection timed out", "timeout"],
    ["getaddrinfo ENOTFOUND example.test", "dns"],
    ['Unable to resolve host "ssl-example.invalid": No address associated with hostname', "dns"],
    ["connect ECONNREFUSED 127.0.0.1:6777", "refused"],
    ["SSL handshake failed", "tls"],
    ["TLS handshake failed", "tls"],
    [
      "java.security.cert.CertPathValidatorException: Trust anchor for certification path not found.",
      "tls",
    ],
    ["certificate not found", "tls"],
    ["EHOSTUNREACH", "host_unreachable"],
    ["unexpected transport failure", "unknown"],
  ])("classifies %s as %s", (message, kind) => {
    const failure = classifyConnectionFailure(new Error(message));
    expect(failure.kind).toBe(kind);
  });

  it("classifies E2EE handshake failures distinctly from TLS", () => {
    const failure = classifyConnectionFailure(new Error("E2EE handshake failed"));
    expect(failure).toMatchObject({ kind: "e2ee", phase: "e2ee" });
  });

  it("classifies hello refusals with structured retry actions", () => {
    const failure = classifyConnectionFailure(
      new DaemonConnectionTestError("Password required", {
        reason: "password_required",
        lastError: "Password required",
        helloRejection: { reason: "password_required", accepts: ["password"] },
      }),
    );
    expect(failure).toMatchObject({
      kind: "hello_refusal",
      phase: "hello",
      retryAction: "enter_password",
      helloRejection: { reason: "password_required" },
    });

    const update = classifyConnectionFailure(
      new DaemonConnectionTestError("Incompatible protocol version", {
        reason: "incompatible_protocol",
        lastError: "Incompatible protocol version",
        helloRejection: { reason: "incompatible_protocol", accepts: [] },
      }),
    );
    expect(update).toMatchObject({ kind: "hello_refusal", retryAction: "update_app" });
  });

  it("uses a relay health probe to distinguish an unreachable relay", () => {
    const failure = classifyConnectionFailure(new Error("Connection timed out"), {
      connectionType: "relay",
      relayHealth: { reachable: false, error: "health probe timed out" },
    });
    expect(failure).toMatchObject({ kind: "relay_unreachable", phase: "relay" });
    expect(formatConnectionFailureDetails(failure)).toContain("Relay health probe: unreachable");

    const hostTimeout = classifyConnectionFailure(new Error("Connection timed out"), {
      connectionType: "relay",
      relayHealth: { reachable: true, status: 200 },
    });
    expect(hostTimeout.kind).toBe("timeout");
  });

  it("keeps close code, reason, phase, and transport from structured errors", () => {
    const error = Object.assign(new Error("Transport closed"), {
      closeCode: 1006,
      closeReason: "abnormal closure",
      phase: "transport",
      transport: "relay",
    });
    const failure = classifyConnectionFailure(error);
    expect(failure).toMatchObject({
      closeCode: 1006,
      closeReason: "abnormal closure",
      transport: "relay",
    });
    expect(formatConnectionFailureDetails(failure)).toContain("Close code: 1006");
  });
});
