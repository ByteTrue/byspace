# Generated Validation Artifacts

Files in this directory are generated from `web/src/protocol/codegen/ws-outbound.compile.ts`. The generated validator validates structural wire shapes only; consumer defaults and fallbacks are applied after validation by `normalizeWSOutboundMessage`.

Do not edit generated `*.aot.ts` files by hand. Regenerate them with:

```bash
npm run generate:validators
```
