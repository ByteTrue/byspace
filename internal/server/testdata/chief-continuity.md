# Chief continuity: paired probes (#164, #166, #167)

Run from the repo root with cached Go modules, Node, Pi 1.10.0 and a Python environment with nanobot's dependencies and pytest. Set NANOBOT to the read-only checkout at bb7ea5f40c3749ee7588c6ded6ac6a7ee70b8ed4 and BYSPACE_TEST_PI_CLI to the installed Pi dist/bundle/cli.js. Use a disposable home. The Python probe uses the reference project's scripted provider. The Go server runs in process with a temporary persistent Pi session, a loopback model and simulated Telegram delivery. Check for zero skips.

```sh
python -B internal/server/testdata/chief_continuity_reference.py "$NANOBOT"
export GOFLAGS=-p=2 GOPROXY=off
go test ./internal/chief -count=1 -v -run '^Test(Archiv|Heartbeat|Cron|Dream)'
go test ./internal/server -count=1 -v -timeout=5m -run '^TestChief(PiArchive.*|DreamPiRetriesTruncatedRange|HeartbeatPi.*|CronPiDelivery)$'
```

Observed on Windows. The script and the named Go tests contain the exact scripted turns. These outcomes measure inputs, persistence and delivery, not model judgment.

- **164, TestChiefPiArchiveContinuity.** Ship Atlas R-164, legal signoff pending, Region A; read a report containing NOISE 8,000 times. Archive, correct to Region B, archive again, reopen and send “Continue.” Both models returned the same first checkpoint and then only “[correction] Region B.” Nanobot sent all 8,000 repetitions to the first archive and A plus B to the second. On replay B survived but R-164 and legal signoff did not. Chief sent neither tool body to the archiver, sent B without A on pass two and replayed the original goal followed by the correction. Chief's separate interrupted run rejected length and 64,001 characters; concurrent retry wrote one entry.
- **166, TestChiefDreamPiRetriesTruncatedRange.** Launch day: Monday → Correction: Launch day: Friday. Read 1–2, return empty length (also on nanobot's automatic continuation), retry with Venue: Seattle appended during the read, then read 3. Both cursors: 0 → 2 → 3, two versions, Friday in MEMORY and Wiki, Seattle only on pass three. Nanobot reported empty_final_response_length; Chief rejected the truncated turn and the next persistent Pi request had Friday and Seattle. Commit rollback and staged-file protection are Chief-only checks.
- **167, TestChiefHeartbeatPiIsolated / DeliversOnlyApprovedResult / TestChiefCronPiDelivery.** Empty Active Tasks is inactive. For “Check deployment”, “Deployment unchanged.” with suppression or a failed evaluation stayed quiet; “Deployment ready.” with approval passed. Nanobot's evaluation tool returns false on failure; Chief returns the failure to Trigger without delivering it. Bound cron returned “Deployment unchanged.” for telegram:42:topic:7 without evaluation. The reference checks task detection, the evaluator and the bound job result, not a live gateway. Chief also checked simulated topic 42/7, mute, literal HEARTBEAT_OK, and execution failure notices separately.

## Why an old position can replay one uncertain suffix

TestArchiveLiveLegacyMultiTurn produces both old snapshots through Archive. In one, user A, reply, correction B, reply have stream positions 1,2,3,4. In the other, the first reply spans frames 2–4, the archive runs, then B arrives before restart. Both save committed agent=4, the same main checkpoint “[ephemeral] Ship Atlas.” at the same minute, and the same four restored rows numbered 1–4. Pi persists the text, not the flush boundaries (flushFramesLocked and LoadTimelineFromJSONL). The correct next input would be empty in one history and B in the other. A pending cursor identifies the journal row, not the frame boundaries.

Chief keeps the opening exchange when supported and resubmits the uncertain suffix once. It coalesces an identical result only against that legacy checkpoint while it is still the journal tip. A different summary or intervening entry can still repeat old facts. Two concurrent archives plus a retry made one model call; a new correction was appended, an identical summary was not. The resulting text position governs later archives independently of the journal.
