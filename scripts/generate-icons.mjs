import sharp from "sharp";
import { mkdirSync, writeFileSync } from "node:fs";
import { dirname, isAbsolute, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { isMainModule } from "./is-main-module.mjs";

const __dirname = fileURLToPath(new URL(".", import.meta.url));
const repoRoot = resolve(__dirname, "..");

// 导入单一事实来源的品牌矢量路径
const { BYSPACE_LOGO_PATH, BYSPACE_LOGO_VIEWBOX } =
  await import("../web/src/components/icons/byspace-logo-path.ts");

const S = 1024;
const RX = 228; // 标准 App Icon 平滑圆角半径

/**
 * 构建基础 SVG 模板
 * @param {object} opts
 * @param {boolean} [opts.rounded=true] 是否带圆角背景 (false 为全出血全黑底)
 * @param {number} [opts.scale=1.0] 缩放比例 (maskable 安全区使用)
 * @param {"none" | "running" | "attention"} [opts.status="none"]
 */
function makeSvg({ rounded = true, scale = 1.0, status = "none" } = {}) {
  const bg = rounded
    ? `<rect width="${S}" height="${S}" rx="${RX}" fill="#000000"/>`
    : `<rect width="${S}" height="${S}" fill="#000000"/>`;

  let glyphTransform = "";
  if (scale !== 1.0) {
    const offset = ((1 - scale) * S) / 2;
    glyphTransform = `transform="translate(${offset.toFixed(1)}, ${offset.toFixed(1)}) scale(${scale.toFixed(4)})"`;
  }

  let badge = "";
  if (status === "running") {
    // 右下角 running 状态指示灯 (蓝)
    badge = `<circle cx="834" cy="834" r="176" fill="#3b82f6"/>`;
  } else if (status === "attention") {
    // 右下角 attention 状态指示灯 (绿)
    badge = `<circle cx="834" cy="834" r="176" fill="#22c55e"/>`;
  }

  return `<svg xmlns="http://www.w3.org/2000/svg" viewBox="${BYSPACE_LOGO_VIEWBOX}">
${bg}
<g ${glyphTransform}>
  <path d="${BYSPACE_LOGO_PATH}" fill="#FFFFFF"/>
</g>
${badge}
</svg>`;
}

async function renderPng(svgStr, size, outPath) {
  mkdirSync(dirname(outPath), { recursive: true });
  await sharp(Buffer.from(svgStr)).resize(size, size).png().toFile(outPath);
  console.log(`Generated: ${outPath} (${size}x${size})`);
}

// Every path this writes is committed, so the guard in scripts/generated-assets.test.mjs renders
// into a temp root and compares bytes. Keep the list and the writes in step.
export const OUTPUTS = [
  "web/public/pwa-icon-512.png",
  "web/public/pwa-icon-192.png",
  "web/public/apple-touch-icon.png",
  "web/public/pwa-maskable-512.png",
  "web/public/pwa-maskable-192.png",
  "web/src/assets/images/notification-icon.png",
  "web/src/assets/images/favicon.png",
  "web/src/assets/images/favicon-light.png",
  "web/src/assets/images/favicon-dark.png",
  "web/src/assets/images/favicon-light-running.png",
  "web/src/assets/images/favicon-dark-running.png",
  "web/src/assets/images/favicon-light-attention.png",
  "web/src/assets/images/favicon-dark-attention.png",
  "assets/logo.svg",
  "internal/tray/icon.png",
  "internal/tray/tray.png",
  "internal/tray/tray-template.png",
  "build/windows/icon-256.png",
  "build/windows/icon-128.png",
  "build/windows/icon-64.png",
  "build/windows/icon-48.png",
  "build/windows/icon-32.png",
  "build/windows/icon-16.png",
];

export async function generateIcons(root = repoRoot) {
  console.log("Generating BySpace icons from vector mark...");

  // 1. 标准圆角应用图标与大尺寸资产
  const appIconSvg = makeSvg({ rounded: true });
  await renderPng(appIconSvg, 512, resolve(root, "web/public/pwa-icon-512.png"));
  await renderPng(appIconSvg, 192, resolve(root, "web/public/pwa-icon-192.png"));
  await renderPng(appIconSvg, 96, resolve(root, "web/src/assets/images/notification-icon.png"));

  // 2. 全出血 Apple Touch Icon (180x180, iOS 规范: 纯黑无透明圆角，避免黑色脏硬边)
  const appleTouchSvg = makeSvg({ rounded: false });
  await renderPng(appleTouchSvg, 180, resolve(root, "web/public/apple-touch-icon.png"));

  // 3. PWA 自适应遮罩图标 Maskable (必须全出血全黑底，内容缩放至 ~82% 严格落在中央安全区内)
  const maskableSvg = makeSvg({ rounded: false, scale: 0.82 });
  await renderPng(maskableSvg, 512, resolve(root, "web/public/pwa-maskable-512.png"));
  await renderPng(maskableSvg, 192, resolve(root, "web/public/pwa-maskable-192.png"));

  // 4. Favicon 家族 (48x48 PNG)
  // none 状态
  const favNoneSvg = makeSvg({ rounded: true, status: "none" });
  await renderPng(favNoneSvg, 48, resolve(root, "web/src/assets/images/favicon.png"));
  await renderPng(favNoneSvg, 48, resolve(root, "web/src/assets/images/favicon-light.png"));
  await renderPng(favNoneSvg, 48, resolve(root, "web/src/assets/images/favicon-dark.png"));

  // running 状态 (右下角蓝点)
  const favRunningSvg = makeSvg({ rounded: true, status: "running" });
  await renderPng(
    favRunningSvg,
    48,
    resolve(root, "web/src/assets/images/favicon-light-running.png"),
  );
  await renderPng(
    favRunningSvg,
    48,
    resolve(root, "web/src/assets/images/favicon-dark-running.png"),
  );

  // attention 状态 (右下角绿点)
  const favAttentionSvg = makeSvg({ rounded: true, status: "attention" });
  await renderPng(
    favAttentionSvg,
    48,
    resolve(root, "web/src/assets/images/favicon-light-attention.png"),
  );
  await renderPng(
    favAttentionSvg,
    48,
    resolve(root, "web/src/assets/images/favicon-dark-attention.png"),
  );

  // 5. README.md 顶层 Logo (assets/logo.svg)
  // 带圆角黑底卡片，确保在 GitHub 浅色和深色主题下都完美可见
  mkdirSync(dirname(resolve(root, "assets/logo.svg")), { recursive: true });
  writeFileSync(resolve(root, "assets/logo.svg"), appIconSvg);
  console.log("Generated: assets/logo.svg");

  // 6. 桌面客户端图标 (internal/tray/icon.png)
  // Apple macOS Big Sur+ HIG 规范：1024x1024 画布内主体圆角矩形为 824x824（四周各 100px 透明边距），
  // 否则在 macOS Dock 栏中会比标准系统图标大一圈（1024/824 = 1.24x）。
  const macScale = 824 / 1024;
  const macOffset = (1024 - 824) / 2;
  const macDesktopSvg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="${BYSPACE_LOGO_VIEWBOX}">
<g transform="translate(${macOffset}, ${macOffset}) scale(${macScale.toFixed(6)})">
  <rect width="${S}" height="${S}" rx="${RX}" fill="#000000"/>
  <path d="${BYSPACE_LOGO_PATH}" fill="#FFFFFF"/>
</g>
</svg>`;
  await renderPng(macDesktopSvg, 1024, resolve(root, "internal/tray/icon.png"));
  await renderPng(favNoneSvg, 48, resolve(root, "internal/tray/tray.png"));

  // 7. macOS 菜单栏 Template 透明单色矢量图标 (internal/tray/tray-template.png)
  // 透明背景 + 纯黑 (#000000) BS 徽标，macOS NSImage setTemplate:YES 会随浅色/深色菜单栏自动反转颜色。
  const trayTemplateSvg = `<svg xmlns="http://www.w3.org/2000/svg" viewBox="${BYSPACE_LOGO_VIEWBOX}">
<g transform="translate(81.92, 81.92) scale(0.84)">
  <path d="${BYSPACE_LOGO_PATH}" fill="#000000"/>
</g>
</svg>`;
  await renderPng(trayTemplateSvg, 44, resolve(root, "internal/tray/tray-template.png"));

  // 8. Windows .exe PE 资源图标 (build/windows/icon-{256,128,64,48,32,16}.png)
  const winIconDir = resolve(root, "build/windows");
  mkdirSync(winIconDir, { recursive: true });
  for (const size of [256, 128, 64, 48, 32, 16]) {
    await renderPng(appIconSvg, size, resolve(winIconDir, `icon-${size}.png`));
  }

  console.log("All BySpace icon assets generated successfully!");
}

if (isMainModule(import.meta.url)) {
  // An explicit output root lets the drift guard render without touching committed assets.
  const target = process.argv[2] ? resolve(process.argv[2]) : repoRoot;
  if (!isAbsolute(target)) throw new Error("output root must be absolute");
  await generateIcons(target).catch((err) => {
    console.error("Icon generation failed:", err);
    process.exit(1);
  });
}
