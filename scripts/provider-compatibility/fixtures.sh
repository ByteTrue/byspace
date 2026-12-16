#!/usr/bin/env bash
set -euo pipefail

# Fail on renamed or removed contract tests too: go test -run alone succeeds
# when nothing matches. Each package runs once, including its helper processes.
fixtures() {
  local package=$1 name output
  shift
  local IFS='|'
  output=$(go test -count=1 -v -run "^($*)$" "$package") || { echo "$output"; exit 1; }
  for name in "$@"; do
    if [[ $goos == windows ]] && grep -B1 "^--- SKIP: $name " <<<"$output" | grep -q 'spawns /bin/sh'; then
      echo "SKIP $name (requires /bin/sh)"
      continue
    fi
    if ! grep -Eq "^--- PASS: $name " <<<"$output"; then
      echo "$output"
      echo "Missing or skipped fixture: $name" >&2
      exit 1
    fi
    echo "PASS $name"
  done
}

goos=$(go env GOOS)
fixtures ./internal/agent/providers \
  TestEveryProviderForwardsImageBlocks \
  TestClaudeStreamJSONSessionAndSubagentTracking TestClaudeTaskRegistersSubagent \
  TestClaudeResumeNativeTranscriptByID TestClaudeResultAfterInterrupt TestClaudeNativePermissionCardsAndResponses \
  TestCodexAppServerSession TestCodexCancellationSettlesInteractions TestCodexNativeQuestionAnswerShape \
  TestCodexToolOutcomeLiveAndHistory TestCodexNativeSubagentRoutesTimeline \
  TestOpenCodeHTTPSession TestOpenCodeV2NativeHistoryAndSessionListing TestOpenCodeV2StopAndReplace \
  TestOpenCodeV2NativeForm TestOpenCodeV2LiveApprovalOwnership TestOpenCodeV2HistoryTool TestOpenCodeV2SubagentsUseFlatSessionParentID \
  TestACPConformanceAdvertisedCapabilitiesPass TestACPAbortRequiresPromptSettlement \
  TestACPPermissionReturnsExactNativeOption TestACPElicitationForm TestACPToolUpdatesPreserveSnapshotsAndTerminalTransitions

fixtures ./internal/agent/pi \
  TestPiSessionPromptStreamingToolCallsAndWaitForFinish TestAgentEndWaitsForFollowUpAndSettlement \
  TestAbortReleasesPiConfirmation TestPiQuestionResponses TestPromptForwardsImageBlocksToPi \
  TestSubagentContinuationKeepsOneSession
