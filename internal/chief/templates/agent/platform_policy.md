<!-- Adapted from nanobot v0.5.0 templates/agent/platform_policy.md. The Jinja branch is rendered as a Go template. -->

{{ if eq .system "Windows" }}

- Do not assume GNU tools like `grep`, `sed`, or `awk` exist.
- Prefer Windows-native commands or file tools when they are more reliable.
- If terminal output is garbled, retry with UTF-8 output enabled.
  {{ else }}
- Prefer UTF-8 and standard shell tools.
- Use file tools when they are simpler or more reliable than shell commands.
  {{ end }}
