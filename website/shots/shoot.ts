/**
 * 拍文档站的界面图，并量出每个编号圆点该放在哪。
 *
 *   PANEL_DIST=<解压后的 panel-dist.zip> npm run shots [zh|en] [图名…]
 *
 * 用 codeProxy 发布附件里的正式面板，配上 data/ 里编的示例数据，不连任何真实服务。
 * 图写到 public/shots/<语言>/<图名>.webp；圆点的位置来自页面里元素的真实坐标，写进
 * data/shots.json，界面改了重跑一遍即可，不用手工挪点。本机要有 Chrome 和 cwebp。
 */
import { execFileSync } from "node:child_process";
import { mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { chromium, type Browser, type Locator, type Page } from "playwright-core";
import { NOW } from "./data/panel.ts";
import type { Lang } from "./data/zh.ts";
import { install, ORIGIN, unknown } from "./mock.ts";
import { SHOTS, type Shot } from "./shots.ts";

const root = new URL("..", import.meta.url).pathname;
const manifest = `${root}data/shots.json`;
type Box = { x: number; y: number; width: number; height: number };
type Entry = { width: number; height: number; marks: [number, number, number, number, string?][] };

const args = process.argv.slice(2);
const langs = (["zh", "en"] as Lang[]).filter((l) => !args.some((a) => a === "zh" || a === "en") || args.includes(l));
const names = args.filter((a) => a !== "zh" && a !== "en");
const missing = names.filter((n) => !(n in SHOTS));
if (missing.length) throw new Error(`没有这些图：${missing.join("、")}`);

/** 点和裁剪框都要落在能看见的那个元素上：同一个控件常有手机版和电脑版两份，文字还可能有一份只给读屏用的，只有几像素大。 */
const visible = async (locator: Locator, what: string): Promise<Box> => {
  for (const item of await locator.all()) {
    const box = await item.boundingBox();
    if (box && box.width >= 8 && box.height >= 8) return box;
  }
  throw new Error(`找不到 ${what}`);
};

/** 只截弹窗时，背后压暗的页面换成一块干净的底色，图里只剩要讲的东西。 */
const isolateDialog = (page: Page) =>
  page.addStyleTag({ content: "dialog::backdrop { background: #e9eef7 !important; backdrop-filter: none !important; }" });

const round = (value: number) => Math.round(value * 10000) / 10000;

async function shoot(browser: Browser, id: string, shot: Shot, lang: Lang): Promise<Entry> {
  const [width, height] = shot.size ?? [1280, 860];
  const context = await browser.newContext({
    viewport: { width, height },
    deviceScaleFactor: 2,
    reducedMotion: "reduce",
    locale: lang === "zh" ? "zh-CN" : "en-US",
    timezoneId: "Asia/Shanghai",
  });
  const page: Page = await context.newPage();
  const errors: string[] = [];
  page.on("pageerror", (error) => errors.push(error.message.slice(0, 160)));
  await page.clock.install({ time: NOW });
  await install(page, shot.mode ?? "admin", lang, shot.options ?? {});
  await page.goto(`${ORIGIN}/manage${shot.path}`);
  await page.waitForTimeout(shot.wait ?? 2200);
  const say = <T>(zh: T, en: T) => (lang === "zh" ? zh : en);
  await shot.prepare?.(page, say);
  await page.waitForTimeout(700);
  await page.mouse.move(1, 1);

  if (shot.crop) await isolateDialog(page);
  // 裁剪框：给了元素就取它们合起来的范围，再留一圈边。
  let clip: Box = { x: 0, y: 0, width, height };
  if (shot.crop) {
    const pad = shot.pad ?? 16;
    const boxes = await Promise.all(shot.crop(page, say).map((l, i) => visible(l, `${id} 的第 ${i + 1} 个裁剪元素`)));
    const x = Math.max(0, Math.min(...boxes.map((b) => b.x)) - pad);
    const y = Math.max(0, Math.min(...boxes.map((b) => b.y)) - pad);
    const right = Math.min(width, Math.max(...boxes.map((b) => b.x + b.width)) + pad);
    const bottom = Math.min(height, Math.max(...boxes.map((b) => b.y + b.height)) + pad);
    clip = { x, y, width: right - x, height: Math.min(bottom - y, shot.maxHeight ?? Infinity) };
  }
  const marks: Entry["marks"] = [];
  for (const [i, mark] of (shot.marks?.(page, say) ?? []).entries()) {
    const [locator, at] = Array.isArray(mark) ? mark : [mark];
    const box = await visible(locator, `${id} 的第 ${i + 1} 个标记`);
    const inside = box.x + box.width > clip.x && box.x < clip.x + clip.width && box.y + box.height > clip.y && box.y < clip.y + clip.height;
    if (!inside) throw new Error(`${id} 的第 ${i + 1} 个标记不在图里`);
    const at4: [number, number, number, number] = [
      round((box.x - clip.x) / clip.width),
      round((box.y - clip.y) / clip.height),
      round(box.width / clip.width),
      round(box.height / clip.height),
    ];
    marks.push(at ? [...at4, at] : at4);
  }
  const png = `${tmpdir()}/clirelay-shot-${lang}-${id}.png`;
  await page.screenshot({ path: png, clip });
  const out = `${root}public/shots/${lang}`;
  mkdirSync(out, { recursive: true });
  execFileSync("cwebp", ["-quiet", "-q", "86", "-m", "6", "-sharp_yuv", png, "-o", `${out}/${id}.webp`]);
  rmSync(png);
  await context.close();
  if (errors.length) console.log(`  ${lang}/${id} 页面报错：${errors.join(" | ")}`);
  return { width: Math.round(clip.width), height: Math.round(clip.height), marks };
}

const all: Record<Lang, Record<string, Entry>> = (() => {
  try {
    return JSON.parse(readFileSync(manifest, "utf8"));
  } catch {
    return { zh: {}, en: {} };
  }
})();
const jobs = langs.flatMap((lang) => (names.length ? names : Object.keys(SHOTS)).map((id) => ({ lang, id })));
const browser = await chromium.launch({ channel: "chrome" });
let failed = 0;
const worker = async () => {
  for (let job = jobs.shift(); job; job = jobs.shift()) {
    try {
      all[job.lang][job.id] = await shoot(browser, job.id, SHOTS[job.id]!, job.lang);
      const { width, height, marks } = all[job.lang][job.id]!;
      console.log(`${job.lang}/${job.id} ${width}×${height}，${marks.length} 个标记`);
    } catch (error) {
      failed += 1;
      console.log(`失败 ${job.lang}/${job.id}：${String(error).split("\n")[0]}`);
    }
  }
};
await Promise.all([worker(), worker(), worker(), worker()]);
await browser.close();
// 图删掉或改名后，清单里跟着去掉；按名字排好序，重拍时差异只剩真正变了的。
for (const lang of ["zh", "en"] as Lang[]) {
  all[lang] = Object.fromEntries(
    Object.entries(all[lang]).filter(([id]) => id in SHOTS).sort(([a], [b]) => a.localeCompare(b)),
  );
}
writeFileSync(manifest, `${JSON.stringify(all, null, 1).replace(/\n\s{5,}/g, " ").replace(/\n\s{4}\]/g, " ]")}\n`);
if (unknown.size) console.log(`没准备数据的接口：\n${[...unknown].sort().join("\n")}`);
process.exitCode = failed ? 1 : 0;
