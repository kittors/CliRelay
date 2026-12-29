/**
 * 构建前的检查：每张图都拍了、说明条数和图上的编号对得上、没有拍了不用的图、
 * 页面里没有 emoji 和对勾、星号这类系统字形（要图标就用 <Icon>）。`npm run build` 会先跑它。
 */
import { readdirSync, readFileSync } from "node:fs";
import { SHOTS } from "./shots.ts";

const root = new URL("..", import.meta.url).pathname;
const manifest = JSON.parse(readFileSync(`${root}data/shots.json`, "utf8"));
const files = (readdirSync(root, { recursive: true }) as string[]).filter(
  (file) => /\.(md|vue|ts|css)$/.test(file) && !/(^|\/)(node_modules|cache|dist)\//.test(file),
);
const problems: string[] = [];
const used: Record<string, Set<string>> = { zh: new Set(), en: new Set() };

// 注释里可以提到这些符号；正文里的 → 和对勾（U+2713）由 theme/marks.ts 换成图标。
const comments = /\/\*[\s\S]*?\*\/|<!--[\s\S]*?-->|\/\/ .*$/gm;
const glyph = /\p{Emoji_Presentation}|[\u2600-\u27BF\u2B00-\u2BFF\u25A0-\u25FF]\uFE0F?/gu;

for (const file of files) {
  const text = readFileSync(`${root}${file}`, "utf8");
  const page = file.endsWith(".md");
  const visible = page ? text.replaceAll("\u2713", "") : file.endsWith("marks.ts") ? "" : text.replace(comments, "");
  const found = new Set(visible.match(glyph));
  if (found.size) problems.push(`${file} 里有系统字形 ${[...found].join(" ")}，换成 <Icon>`);

  if (!page) continue;
  const lang = file.startsWith("en/") ? "en" : "zh";
  for (const [, name, attributes, body = ""] of text.matchAll(/<Shot name="([\w-]+)"([^>]*?)(?:\/>|>([\s\S]*?)<\/Shot>)/g)) {
    used[lang]!.add(name!);
    const entry = manifest[lang][name!];
    if (!entry) {
      problems.push(`${file} 用到的「${name}」还没拍，运行 npm run shots ${lang} ${name}`);
      continue;
    }
    if (!/alt="[^"]+"/.test(attributes!)) problems.push(`${file} 的「${name}」缺 alt`);
    const notes = body.match(/^\d+\. /gm)?.length ?? 0;
    if (notes !== entry.marks.length) {
      problems.push(`${file} 的「${name}」图上有 ${entry.marks.length} 个编号，下面写了 ${notes} 条说明`);
    }
  }
}
/** 首页的画面和手机里的那张写在组件里，不在 markdown 里。 */
const home = ["HomeHero", "HomeDoors", "Phone"].map((name) => readFileSync(`${root}.vitepress/theme/components/${name}.vue`, "utf8")).join("\n");
for (const id of Object.keys(SHOTS)) {
  for (const lang of ["zh", "en"]) {
    if (!used[lang]!.has(id) && !new RegExp(`["'/]${id}["'.]`).test(home)) problems.push(`「${id}」拍了，但 ${lang} 的页面里没用到`);
  }
}
if (problems.length) {
  console.error(problems.join("\n"));
  process.exit(1);
}
console.log(`${Object.keys(SHOTS).length} 张图，中英文说明都对得上`);
