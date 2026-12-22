module github.com/ByteTrue/byspace

go 1.27.3

ignore (
	./.dev
	./dist
	./node_modules
)

require (
	github.com/Microsoft/go-winio v0.6.2
	github.com/aymanbagabas/go-pty v0.2.3
	github.com/coder/websocket v1.8.15
	github.com/go-telegram/bot v1.14.0
	github.com/modelcontextprotocol/go-sdk v1.8.0
	github.com/robfig/cron/v3 v3.0.1
	github.com/skip2/go-qrcode v0.0.0-20200617195104-da1b6568686e
	github.com/syumai/workers-go v0.36.1-0.20260923184945-a38be30753a4
	golang.org/x/crypto v0.58.0
	golang.org/x/net v0.60.0
	golang.org/x/sys v0.49.0
	golang.org/x/term v0.47.0
)

require (
	github.com/creack/pty v1.1.24 // indirect
	github.com/google/jsonschema-go v0.4.3 // indirect
	github.com/segmentio/asm v1.1.3 // indirect
	github.com/segmentio/encoding v0.5.4 // indirect
	github.com/u-root/u-root v0.16.0 // indirect
	github.com/yosida95/uritemplate/v3 v3.0.2 // indirect
	golang.org/x/oauth2 v0.35.0 // indirect
	golang.org/x/sync v0.24.0 // indirect
	golang.org/x/text v0.43.0 // indirect
	golang.org/x/time v0.15.0 // indirect
)

// Bundled copy: the upstream Windows implementation only uses the inbox ConPTY, which drops
// mouse-mode DECSETs; the fork loads the bundled OpenConsole and falls back when it cannot.
replace github.com/aymanbagabas/go-pty => ./third_party/go-pty
