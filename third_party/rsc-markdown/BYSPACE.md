# Timeline search parser

This is the offline rsc.io/markdown snapshot from the official Go 1.27.3
toolchain, src/cmd/vendor/rsc.io/markdown. Go's cmd/go.mod and cmd/go.sum
pin v0.0.0-20240306144322-0bf8f97ee8ef with module checksum
h1:mqLYrXCXYEZOop9/Dbo6RPX11539nwiCNBb1icVPmw8=.
Go ships the source for use by golang.org/x/build/relnote. Its README labels
the parser a work in progress. This copy is maintained locally. Review the
Go toolchain snapshot and the changes below when updating. The only
nonstandard import uses the project's existing golang.org/x/text.

The Go Authors' BSD license is retained in LICENSE and
../rsc-markdown.LICENSE for binary notices.

BySpace uses only the syntax tree to count timeline matches. Preserve these
local changes when refreshing the copy.

- parse.go and inline.go disable raw HTML blocks and tags, retaining text,
  entity recognition and ordinary angle-bracket autolinks.
- para.go ends a table on a line without pipes. inline.go allows matching
  triple tildes so the timeline projection retains the outer literal pair.
- table.go separates cells outside paired backticks and leaves escapes to
  inline parsing, matching markdown-it 10 for literal pipes in code.
- emoji.go and entity.go omit upstream generation directives whose generator
  sources are absent from the Go distribution. The tables are unchanged.

Run the local Markdown tests in internal/daemon after any update. Never
render the parsed document or resolve links in the search path.
