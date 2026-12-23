package server

import (
	"fmt"
	"net/http"
	"strings"
)

const mcpPageContentSecurityPolicy = "default-src 'none'; style-src 'unsafe-inline'; frame-ancestors 'none'"
const mcpWaitingPageRefreshSeconds = 2

func setMCPPageSecurityHeaders(w http.ResponseWriter) {
	w.Header().Set("Content-Security-Policy", mcpPageContentSecurityPolicy)
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
}

func mcpEscapeHTML(value string) string {
	replacer := strings.NewReplacer(
		"&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;", "'", "&#39;",
	)
	return replacer.Replace(value)
}

const mcpPageStyle = `
  :root { color-scheme: light dark; }
  body { margin: 0; font: 15px/1.5 system-ui, -apple-system, "Segoe UI", sans-serif;
    display: flex; min-height: 100vh; align-items: center; justify-content: center;
    background: Canvas; color: CanvasText; }
  main { width: min(420px, calc(100vw - 32px)); padding: 24px; border-radius: 12px;
    border: 1px solid color-mix(in srgb, CanvasText 14%, transparent); }
  h1 { font-size: 18px; margin: 0 0 12px; }
  p { margin: 0 0 12px; }
  .muted { opacity: 0.7; font-size: 13px; }
  .code { font: 600 28px/1.2 ui-monospace, SFMono-Regular, Menlo, monospace;
    letter-spacing: 0.08em; margin: 16px 0; }
  .error { color: #d33; }
  dl { display: grid; grid-template-columns: auto 1fr; gap: 4px 12px; margin: 0 0 12px; }
  dt { opacity: 0.7; }
  dd { margin: 0; overflow-wrap: anywhere; }
  input { font: inherit; padding: 8px; width: 100%; box-sizing: border-box; margin: 0 0 12px;
    text-transform: uppercase; letter-spacing: 0.08em; }
  button { font: inherit; padding: 8px 14px; border-radius: 8px; cursor: pointer; }
  a { color: inherit; }
`

func mcpPageHTML(title, body string, refreshSeconds int) string {
	refresh := ""
	if refreshSeconds > 0 {
		refresh = fmt.Sprintf(`<meta http-equiv="refresh" content="%d">`, refreshSeconds)
	}
	return `<!doctype html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="robots" content="noindex">
` + refresh + `
<title>` + mcpEscapeHTML(title) + `</title>
<style>` + mcpPageStyle + `</style>
</head>
<body><main>` + body + `</main></body>
</html>`
}

func sendMCPPage(w http.ResponseWriter, status int, html string) {
	setMCPPageSecurityHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write([]byte(html))
}

func mcpErrorPage(title, message string) string {
	return mcpPageHTML(title, `<h1>`+mcpEscapeHTML(title)+`</h1><p>`+mcpEscapeHTML(message)+`</p>`, 0)
}

func mcpWaitingPageHTML(clientName, redirectHost, verificationCode, codePath string) string {
	body := `<h1>Approve this sign-in in BySpace</h1>
<p>Open BySpace on any device connected to this computer. Check that it shows the same code.</p>
<p class="code">` + mcpEscapeHTML(verificationCode) + `</p>
<dl>
<dt>App</dt><dd>` + mcpEscapeHTML(clientName) + `</dd>
<dt>Returns to</dt><dd>` + mcpEscapeHTML(redirectHost) + `</dd>
</dl>
<p class="muted">This page continues on its own after you approve.</p>
<p class="muted">Have an approval code? <a href="` + mcpEscapeHTML(codePath) + `">Enter an approval code</a></p>`
	return mcpPageHTML("Approve in BySpace", body, mcpWaitingPageRefreshSeconds)
}

type mcpCodePageInput struct {
	ClientName   string
	RedirectHost string
	FormPath     string
	WaitingPath  string
	Notice       string
	Error        string
}

func mcpCodePageHTML(input mcpCodePageInput) string {
	notice := ""
	if input.Notice != "" {
		notice = `<p>` + mcpEscapeHTML(input.Notice) + `</p>`
	}
	errHTML := ""
	if input.Error != "" {
		errHTML = `<p class="error">` + mcpEscapeHTML(input.Error) + `</p>`
	}
	body := `<h1>Enter an approval code</h1>
` + notice + `<p>Create a code in BySpace under Settings, MCP Server.</p>
<dl>
<dt>App</dt><dd>` + mcpEscapeHTML(input.ClientName) + `</dd>
<dt>Returns to</dt><dd>` + mcpEscapeHTML(input.RedirectHost) + `</dd>
</dl>
` + errHTML + `
<form method="post" action="` + mcpEscapeHTML(input.FormPath) + `">
<input name="code" autocomplete="one-time-code" autocapitalize="characters" spellcheck="false"
  maxlength="32" placeholder="XXXXX-XXXXX" required autofocus aria-label="Approval code">
<button type="submit">Approve</button>
</form>
<p class="muted"><a href="` + mcpEscapeHTML(input.WaitingPath) + `">Approve in BySpace instead</a></p>`
	return mcpPageHTML("Enter an approval code", body, 0)
}
