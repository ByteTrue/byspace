import path from "node:path";
import { fileURLToPath } from "node:url";
import { playwright } from "@vitest/browser-playwright";
import { configDefaults, defineConfig, mergeConfig } from "vitest/config";
import viteConfig from "./vite.config.ts";

const webRoot = path.dirname(fileURLToPath(import.meta.url));
const BROWSER_TESTS = "src/**/*.browser.{test,spec}.{ts,tsx}";

// The app's own resolution (src/core under `@/`), so a test loads what the build loads.
export default defineConfig((env) =>
  mergeConfig(viteConfig(env), {
    define: {
      __DEV__: "false",
      global: "globalThis",
    },
    resolve: {
      alias: [
        // The ligatures addon reads Node's diagnostics_channel at import time, which a test browser
        // does not have; nothing under test draws ligatures.
        {
          find: /^@xterm\/addon-ligatures(\/lib\/addon-ligatures\.mjs)?$/,
          replacement: path.join(webRoot, "test-stubs/xterm-addon-ligatures.ts"),
        },
      ],
    },
    test: {
      maxWorkers: 2,
      // 失败截图与附件落在仓库的 .dev/ 下，不在 web/ 里留产物目录。
      attachmentsDir: path.resolve(webRoot, "../.dev/vitest/attachments"),
      projects: [
        {
          extends: true,
          test: {
            name: "unit",
            environment: "node",
            include: ["src/**/*.{test,spec}.{ts,tsx}", "e2e/support/**/*.test.ts"],
            exclude: [...configDefaults.exclude, BROWSER_TESTS],
            setupFiles: [path.join(webRoot, "vitest.setup.ts")],
          },
        },
        {
          extends: true,
          // A linked worktree can resolve the bundled font outside its workspace root.
          server: {
            fs: {
              allow: [
                fileURLToPath(
                  new URL("./files/", import.meta.resolve("@fontsource-variable/geist")),
                ),
              ],
            },
          },
          test: {
            name: "browser",
            include: [BROWSER_TESTS],
            fileParallelism: false,
            browser: {
              enabled: true,
              // Windows can reserve port 63315. Set the override on the browser project itself.
              api: process.env.VITEST_BROWSER_PORT
                ? { host: "127.0.0.1", port: Number(process.env.VITEST_BROWSER_PORT) }
                : undefined,
              provider: playwright(),
              headless: true,
              connectTimeout: 180_000,
              instances: [{ browser: "chromium" }],
              screenshotDirectory: path.resolve(webRoot, "../.dev/vitest/screenshots"),
            },
            globalSetup: path.join(webRoot, "src/runtime/websocket-test-global-setup.ts"),
          },
        },
      ],
    },
  }),
);
