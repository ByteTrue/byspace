import { describe, expect, it } from "vitest";
import {
  acceptMessageSubmission,
  beginMessageSubmission,
  getActiveMessageSubmissions,
  getSendingOptimisticMessageIds,
  observeMessageSubmissionCanonical,
  rejectMessageSubmission,
} from "./model";

describe("message submission transactions", () => {
  it("tracks every in-flight submission independently", () => {
    const first = beginMessageSubmission([], { optimisticMessageId: "client-1" });
    const both = beginMessageSubmission(first, { optimisticMessageId: "client-2" });

    expect(getActiveMessageSubmissions(both).map((item) => item.optimisticMessageId)).toEqual([
      "client-1",
      "client-2",
    ]);
    expect(getSendingOptimisticMessageIds(both)).toEqual(["client-1", "client-2"]);
  });

  it("settles only the accepted transaction on RPC acceptance", () => {
    const both = beginMessageSubmission(
      beginMessageSubmission([], { optimisticMessageId: "client-1" }),
      { optimisticMessageId: "client-2" },
    );
    const acknowledged = observeMessageSubmissionCanonical(both, ["client-1"]);

    expect(acceptMessageSubmission(acknowledged, "client-1")).toEqual([
      {
        optimisticMessageId: "client-2",
        providerAcknowledged: false,
        rpcSettled: false,
      },
    ]);
  });

  it("keeps activity until an accepted RPC's canonical row is observed", () => {
    const sending = beginMessageSubmission([], { optimisticMessageId: "client-1" });
    const accepted = acceptMessageSubmission(sending, "client-1");

    expect(accepted).toEqual([
      {
        optimisticMessageId: "client-1",
        providerAcknowledged: false,
        rpcSettled: true,
      },
    ]);
    expect(getActiveMessageSubmissions(accepted).map((item) => item.optimisticMessageId)).toEqual([
      "client-1",
    ]);
    expect(observeMessageSubmissionCanonical(accepted, ["client-1"])).toEqual([]);
  });

  it("records provider acknowledgement without settling another transaction", () => {
    const both = beginMessageSubmission(
      beginMessageSubmission([], { optimisticMessageId: "client-1" }),
      { optimisticMessageId: "client-2" },
    );
    const observed = observeMessageSubmissionCanonical(both, ["client-1"]);

    expect(observed).toEqual([
      {
        optimisticMessageId: "client-1",
        providerAcknowledged: true,
        rpcSettled: false,
      },
      {
        optimisticMessageId: "client-2",
        providerAcknowledged: false,
        rpcSettled: false,
      },
    ]);
    expect(getSendingOptimisticMessageIds(observed)).toEqual(["client-2"]);
  });

  it("does not roll back a provider-acknowledged prompt on a later transport error", () => {
    const sending = beginMessageSubmission([], { optimisticMessageId: "client-1" });
    const observed = observeMessageSubmissionCanonical(sending, ["client-1"]);

    expect(rejectMessageSubmission(observed, "client-1")).toEqual({
      outcome: "accepted",
      submissions: [],
    });
  });

  it("rejects an unacknowledged transaction", () => {
    const sending = beginMessageSubmission([], { optimisticMessageId: "client-1" });

    expect(rejectMessageSubmission(sending, "client-1")).toEqual({
      outcome: "rejected",
      submissions: [],
    });
  });

  it("does not create duplicate transaction identity", () => {
    const sending = beginMessageSubmission([], { optimisticMessageId: "client-1" });

    expect(() => beginMessageSubmission(sending, { optimisticMessageId: "client-1" })).toThrow(
      "Message submission already exists",
    );
  });
});
