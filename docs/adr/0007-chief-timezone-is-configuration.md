# Chief Timezone Is Configuration, Not Prompt

We now keep the Chief timezone in daemon config — `chief.timezone` and `chief.timezoneMode` — and use it only to compute schedules. It never enters the context region: `internal/chief/workspace.go` reads no zone. `auto` detects the host zone from `TZ`, then `/etc/timezone` and the `/etc/localtime` link on Unix or the `TimeZoneKeyName` registry value on Windows, and falls back to `UTC`; `manual` loads the configured IANA name and falls back to the host zone with a warning when the name does not load (`internal/chief/timezone.go:23`).

Cron and Dream are built on `Config.Location()` (`internal/server/chief_bridge.go:205`, `:211`), and `byspace chief cron add --at` parses its time in the same zone (`internal/cli/chief.go:240`). A timezone written without a `timezoneMode` pins `manual`, so an explicit zone is never silently ignored; validation rejects an unknown zone and `Local` (`internal/store/config_validation.go`). `byspace chief config get|set` is the surface for both keys (`internal/cli/chief_config.go`).

## Considered Options

- **Put the timezone in the context region**: rejected because the region is a file the model reads once per session. A zone change would need a region rewrite and a session reload before the model saw it, and the model would still compute times itself.
- **Always use the host zone**: rejected because a laptop travels and a container's zone is not the user's. A pinned zone keeps cron and Dream firing at the hours the user set.
- **Let the model infer the zone from the conversation**: rejected because schedules are computed by the daemon, not by the model.

## Consequences

- Changing the zone changes when cron and Dream fire and nothing else; the model sees no zone, because nothing in the prompt carries one.
- The bundled `time/tzdata` import keeps zone names resolvable on hosts without a system zone database (`internal/chief/timezone.go:9`).
- Heartbeat is interval-based and takes no zone.
