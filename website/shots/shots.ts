/**
 * 文档里的每一张界面图：打开哪一页、点几下、截哪一块、圈哪几处。
 * marks 的顺序就是图上的编号，要和文档里那张图下面 1. 2. 3. 的说明一一对应。
 * 编号都贴在框外面：默认左上角，写成 [元素, "tr"] 换到右上角；目标很小就用 "l" "r" "t" "b" 放到旁边。
 */
import type { Locator, Page } from "playwright-core";
import type { Mode } from "./mock.ts";

type Say = <T extends string | RegExp>(zh: T, en: T) => T;
type At = "tl" | "tr" | "bl" | "br" | "l" | "r" | "t" | "b";
type Mark = Locator | [Locator, At];
export type Shot = {
  path: string;
  mode?: Mode;
  options?: Record<string, unknown>;
  size?: [width: number, height: number];
  wait?: number;
  prepare?: (page: Page, say: Say) => Promise<unknown>;
  crop?: (page: Page, say: Say) => Locator[];
  pad?: number;
  maxHeight?: number;
  marks?: (page: Page, say: Say) => Mark[];
};

const WINDOW: [number, number] = [1100, 700];
const TALL: [number, number] = [1100, 1400];
const PORTAL: [number, number] = [1080, 820];

const pause = (page: Page, ms = 1100) => page.waitForTimeout(ms);
const button = (page: Page, name: string | RegExp) => page.getByRole("button", { name, exact: true });
const dialog = (page: Page) => page.getByRole("dialog").last();
const inDialog = (page: Page, name: string | RegExp) => dialog(page).getByRole("button", { name, exact: true });
const field = (page: Page, name: string | RegExp) => dialog(page).getByRole("textbox", { name });
const menu = (page: Page, name: string) => page.getByRole("link", { name, exact: true });
const rows = (page: Page) => page.locator("main [role=rowgroup] [role=row], main tbody tr").filter({ visible: true });
const cell = (row: Locator, index: number) => row.locator("[role=gridcell], td").nth(index);
const portalTab = async (page: Page, id: string) => {
  await page.locator(`[role=tab][data-id=${id}]`).click();
  await pause(page, 1500);
};
/** 包住这段文字、又比它大一圈的那一块。 */
const block = (page: Page, text: string | RegExp, up = 1) =>
  page.getByText(text, { exact: typeof text === "string" }).first().locator(`xpath=ancestor::*[${up}]`);

// ── 几张图共用的步骤 ──
const newUser = async (page: Page, say: Say) => {
  await button(page, say("新建门户用户", "New portal user")).click();
  await pause(page);
  await dialog(page).getByRole("textbox").first().fill(say("林一", "Alice Chen"));
};
const userMenu = async (page: Page, index: number) => {
  await rows(page).nth(index).getByRole("button").last().click();
  await pause(page, 600);
};
const addAccount = async (page: Page, say: Say) => {
  await button(page, say("添加 AI 账号", "Add AI account")).click();
  await pause(page);
};
const editTemplate = (index: number, zh: RegExp, en: RegExp) => async (page: Page, say: Say) => {
  await page.locator("main").getByRole("button", { name: say(/编辑/, /Edit/) }).nth(index).click();
  await pause(page, 900);
  await dialog(page).getByRole("tab", { name: say(zh, en) }).click();
  await pause(page, 900);
};
const copyRole = async (page: Page, say: Say) => {
  await rows(page).nth(1).getByRole("button", { name: say("复制一份再改", "Copy and adjust") }).click();
  await pause(page);
  await dialog(page).getByRole("textbox").first().fill(say("用户运营（能看正文）", "User Operations with content"));
};

const accountCard = (page: Page, say: Say) =>
  page
    .getByRole("checkbox", { name: say("选择 research@example.com", "Select research@example.com") })
    .locator("xpath=ancestor::section[1]");

export const SHOTS: Record<string, Shot> = {
  // ── 三个登录口 ──
  login: {
    path: "/login",
    mode: "signed-out",
    size: [1000, 760],
    wait: 7000,
    crop: (page) => [page.locator("form").first().locator("xpath=ancestor::section[1]")],
    pad: 26,
    marks: (page) => [
      [page.getByRole("textbox").nth(0), "tr"],
      [page.getByRole("textbox").nth(1), "tr"],
    ],
  },
  "login-portal": {
    path: "/portal",
    mode: "signed-out",
    options: { portal: true },
    size: [1080, 660],
    marks: (page, say) => [
      [page.getByRole("textbox").nth(0), "tr"],
      [page.getByRole("textbox").nth(1), "tr"],
      [page.getByRole("link", { name: say("只有 Key，没有账号？", "Only have a key?") }), "tr"],
    ],
  },
  "login-key": {
    path: "/key",
    mode: "signed-out",
    options: { portal: true },
    size: [1080, 660],
    marks: (page, say) => [
      [page.getByRole("textbox").first(), "tr"],
      [button(page, say("查看用量", "Check usage")), "tr"],
    ],
  },

  // ── 用户门户 ──
  "portal-home": {
    path: "/portal",
    mode: "portal",
    size: [1080, 760],
    marks: (page, say) => [
      [page.getByRole("region", { name: say("剩余额度", "Remaining quota") }).getByText("$13.80").first().locator("xpath=.."), "r"],
      [page.getByRole("group", { name: say("切换额度周期", "Switch quota period") }), "bl"],
      [page.getByRole("region", { name: say("服务一切正常", "Everything is running normally") }), "tr"],
      [page.locator("[role=tab][data-id=keys]"), "b"],
      [page.getByTestId("portal-figures"), "tr"],
    ],
  },
  "portal-keys": {
    path: "/portal",
    mode: "portal",
    size: [1080, 1090],
    prepare: (page) => portalTab(page, "keys"),
    marks: (page, say) => [
      [button(page, say("新建 Key", "New Key")), "bl"],
      [page.getByText("sk-9fK2••••••a81f"), "tr"],
      [page.getByRole("listitem").filter({ hasText: "MacBook" }).getByRole("button", { name: say("更多操作", "More actions") }), "br"],
      [page.getByRole("button", { name: say(/^复制接入地址/, /^Copy Address/) }), "tl"],
    ],
  },
  "portal-key-menu": {
    path: "/portal",
    mode: "portal",
    size: [1080, 860],
    prepare: async (page, say) => {
      await portalTab(page, "keys");
      await page.getByRole("listitem").filter({ hasText: "MacBook" }).getByRole("button", { name: say("更多操作", "More actions") }).click();
      await pause(page, 700);
    },
    crop: (page) => [page.getByRole("listitem").filter({ hasText: "MacBook" }).first(), page.getByRole("menu")],
    pad: 20,
    marks: (page, say) => [
      [page.getByRole("menuitem", { name: say("重置本 Key 配额", "Reset this Key quota") }), "l"],
      [page.getByRole("menuitem", { name: say("轮换密钥", "Rotate key") }), "l"],
      [page.getByRole("menuitem", { name: say("删除", "Delete") }), "l"],
    ],
  },
  "portal-requests": {
    path: "/portal",
    mode: "portal",
    size: [1080, 900],
    prepare: async (page) => {
      await portalTab(page, "logs");
      await page.locator("[data-testid=portal-ledger] tbody tr button").nth(1).click();
      await pause(page, 1500);
    },
    marks: (page, say) => [
      [page.getByRole("group", { name: say("时间范围", "Time range") }), "bl"],
      [page.locator("[data-testid=portal-ledger] tbody tr").filter({ hasText: "10:56:18" }).first(), "tr"],
      [page.getByText("9100409").first(), "tr"],
      [page.getByRole("region", { name: say("重试过程", "Retry attempts") }), "tr"],
    ],
  },
  "portal-models": {
    path: "/portal",
    mode: "portal",
    size: [1080, 640],
    prepare: (page) => portalTab(page, "models"),
    marks: (page) => [
      [page.locator("[role=tab][data-id=models]"), "br"],
      [page.getByText("gpt-5.6-sol").first(), "tl"],
    ],
  },
  "portal-guide": {
    path: "/portal",
    mode: "portal",
    size: [1200, 760],
    prepare: async (page) => {
      await portalTab(page, "guide");
      await page.getByTestId("tutorial-article").waitFor();
      await pause(page, 600);
    },
    marks: (page, say) => [
      [page.getByRole("group", { name: say("选一种接法", "Choose a way to connect") }), "tr"],
      [page.getByRole("button", { name: say("复制地址", "Copy Address") }).locator("xpath=.."), "tl"],
      [page.getByRole("navigation", { name: say("步骤", "Steps") }).getByRole("list"), "tl"],
    ],
  },
  "portal-key-rate": {
    path: "/portal",
    mode: "portal",
    size: [1080, 860],
    prepare: async (page, say) => {
      await portalTab(page, "keys");
      await page.getByRole("listitem").filter({ hasText: "MacBook" }).getByRole("button", { name: say(/^编辑/, /^Edit/) }).click();
      await pause(page);
      await dialog(page).getByRole("tab", { name: say(/^计费倍率/, /^Billing rate/) }).click();
      await dialog(page).getByRole("radio", { name: say(/^单独定/, /^A rate of its own/) }).click();
      await field(page, say("所有模型的倍率", "Rate for all models")).fill("0.8");
      await pause(page, 600);
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("radio", { name: say(/^跟账号一样/, /^Same as the account/) }), "tl"],
      [dialog(page).getByRole("radio", { name: say(/^单独定/, /^A rate of its own/) }), "tr"],
      [field(page, say("所有模型的倍率", "Rate for all models")), "b"],
      [dialog(page).getByText(say("这把 Key 记", "This key records")).first(), "b"],
    ],
  },
  "portal-key-templates": {
    path: "/portal",
    mode: "portal",
    size: [1080, 1100],
    prepare: async (page, say) => {
      await portalTab(page, "keys");
      await page.getByRole("heading", { name: say("Key 模板", "Key templates") }).scrollIntoViewIfNeeded();
    },
    crop: (page, say) => [
      page.getByRole("listitem").filter({ hasText: say("给同事试用", "Teammate trial") }).first(),
      button(page, say("新建模板", "New template")),
      page.locator("[data-testid=portal-key-templates] li").last(),
    ],
    pad: 24,
    marks: (page, say) => [
      [button(page, say("新建模板", "New template")), "bl"],
      [page.locator("[data-testid=portal-key-templates] li").first(), "tl"],
      [page.getByText(say("跟随模板「实习生」", "On template Interns")).first(), "r"],
    ],
  },
  // 装进 components/Phone.vue 的 iPhone 里：屏幕 402×874，减去 62 高的状态栏。
  "portal-phone": { path: "/portal", mode: "portal", size: [402, 812] },

  // ── 门户用户 ──
  "portal-users": {
    path: "/access/end-users",
    size: [1140, 600],
    marks: (page, say) => [
      [menu(page, say("门户用户", "Portal Users")), "tl"],
      [button(page, say("新建门户用户", "New portal user")), "bl"],
      [cell(rows(page).nth(0), 3), "bl"],
      [cell(rows(page).nth(0), 4), "bl"],
      [cell(rows(page).nth(0), 8), "bl"],
    ],
  },
  "portal-user-new": {
    path: "/access/end-users",
    size: TALL,
    prepare: newUser,
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("textbox").nth(0), "tr"],
      [dialog(page).getByRole("textbox").nth(1), "tr"],
      [dialog(page).getByRole("combobox"), "tr"],
      [inDialog(page, say("新建门户用户", "New portal user")), "tr"],
    ],
  },
  "portal-user-created": {
    path: "/access/end-users",
    size: TALL,
    prepare: async (page, say) => {
      await newUser(page, say);
      await inDialog(page, say("新建门户用户", "New portal user")).click();
      await pause(page, 1500);
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).locator("code").nth(0), "tr"],
      [dialog(page).locator("code").nth(2), "tr"],
      [dialog(page).locator("code").nth(3), "tr"],
      [inDialog(page, say(/^复制邀请信息$/, /^Copy (the )?invit/i)), "tl"],
    ],
  },
  "portal-user-menu": {
    path: "/access/end-users",
    size: [1140, 600],
    prepare: (page) => userMenu(page, 0),
    crop: (page) => [page.getByRole("menu"), cell(rows(page).nth(0), 4)],
    pad: 14,
    marks: (page, say) => [
      [page.getByRole("menuitem", { name: say("停用这个用户", "Disable user") }), "l"],
      [page.getByRole("menuitem", { name: say("重置账号配额", "Reset account quota") }), "l"],
      [page.getByRole("menuitem", { name: say("上游冻结记录", "Upstream freezes") }), "l"],
      [page.getByRole("menuitem", { name: say("门户设置", "Portal settings") }), "l"],
      [page.getByRole("menuitem", { name: say("重置密码", "Reset password") }), "l"],
    ],
  },
  "quota-grant": {
    path: "/access/end-users",
    size: [1100, 760],
    prepare: async (page, say) => {
      await rows(page).nth(0).getByRole("button", { name: say("加额度", "Add quota") }).first().click();
      await pause(page, 900);
      await dialog(page).getByRole("button", { name: "$50", exact: true }).click();
      await pause(page, 500);
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("radiogroup").first(), "tr"],
      [dialog(page).getByRole("textbox").first(), "tr"],
      [dialog(page).getByText(say("加完还能用", "Left after this")).first().locator("xpath=.."), "tr"],
    ],
  },
  "portal-user-keys": {
    path: "/access/end-users",
    size: [1100, 560],
    prepare: async (page, say) => {
      await rows(page).nth(0).getByRole("button", { name: say("管理 API Key", "Manage API Keys") }).click();
      await pause(page);
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("button", { name: say("设置「MacBook」的计费倍率", "Set the billing rate of MacBook") }), "r"],
      [dialog(page).getByRole("button", { name: say("设置「Server」的计费倍率", "Set the billing rate of Server") }), "r"],
    ],
  },
  "portal-user-features": {
    path: "/access/end-users",
    size: TALL,
    prepare: async (page, say) => {
      await userMenu(page, 4);
      await page.getByRole("menuitem", { name: say("门户设置", "Portal settings") }).click();
      await pause(page, 1500);
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByText(say(/^没单独设置的/, /^What is not set here/)).first(), "tr"],
      [dialog(page).getByRole("button", { name: say(/单独设置|恢复跟随/, /Set here|Follow again/) }).first(), "r"],
      [dialog(page).getByText(say(/^由额度模板/, /^Set in the quota template/)).first(), "r"],
      [dialog(page).getByRole("img").last(), "tr"],
    ],
  },

  // ── 额度模板 ──
  templates: {
    path: "/access/api-key-permissions",
    size: [1100, 560],
    marks: (page, say) => [
      [button(page, say("新建模板", "New template")), "bl"],
      [page.getByText(say("5 个账号", "5 accounts")).first(), "tr"],
      [page.locator("main").getByRole("button", { name: say(/编辑/, /Edit/) }).first(), "br"],
    ],
  },
  "template-quota": {
    path: "/access/api-key-permissions",
    size: [1100, 640],
    prepare: editTemplate(0, /^额度/, /^Quota/),
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("group", { name: say("模板额度", "Template quota") }).getByRole("textbox").nth(0), "b"],
      [dialog(page).getByRole("group", { name: say("模板额度", "Template quota") }).getByRole("textbox").nth(2), "b"],
      [dialog(page).getByRole("group", { name: say("模板额度", "Template quota") }).getByRole("textbox").nth(3), "b"],
      [dialog(page).getByRole("complementary").getByText(say(/^保存后同步/, /synced|sync/i)), "t"],
    ],
  },
  "template-features": {
    path: "/access/api-key-permissions",
    size: [1100, 640],
    prepare: editTemplate(2, /^门户功能/, /^Portal features/),
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("radio").nth(1).locator("xpath=ancestor-or-self::*[self::label or @role='radio'][1]"), "tr"],
      [dialog(page).getByRole("switch", { name: say("今天用了多少", "What they used today") }), "l"],
      [dialog(page).getByRole("img", { name: say(/^用户看到的门户/, /portal/i) }).last(), "tr"],
    ],
  },

  "template-rate": {
    path: "/access/api-key-permissions",
    size: [1100, 640],
    prepare: editTemplate(1, /^计费倍率/, /^Billing rate/),
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("textbox", { name: say("所有模型的倍率", "Rate for all models") }), "b"],
      [dialog(page).getByText(say(/^真实花费/, /^Real cost/)).first().locator("xpath=.."), "b"],
      [dialog(page).getByRole("textbox", { name: say("第 1 条的倍率", "Value of rate 1") }), "b"],
    ],
  },

  "template-rate-time": {
    path: "/access/api-key-permissions",
    size: [1100, 900],
    prepare: async (page, say) => {
      await editTemplate(0, /^计费倍率/, /^Billing rate/)(page, say);
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("textbox", { name: say("第 1 段的倍率", "Rate of time 1") }).first(), "r"],
      [dialog(page).getByRole("button", { name: say("再加一段", "Add another time") }).first(), "r"],
      [dialog(page).getByRole("figure", { name: say(/^一周里每个钟点的倍率/, /^The rate at every hour/) }).first(), "tr"],
    ],
  },

  // ── 使用教程 ──
  tutorials: {
    path: "/access/tutorials",
    size: [1360, 820],
    wait: 3500,
    marks: (page, say) => [
      [page.getByRole("switch").first(), "l"],
      [page.locator("main li").nth(1), "tl"],
      [page.getByTestId("tutorial-preview"), "tr"],
      [button(page, say("复制一份来改", "Copy to edit")), "bl"],
      [button(page, say("更多操作", "More actions")), "br"],
    ],
  },
  "tutorial-edit": {
    path: "/access/tutorials?new=builtin:magpie",
    size: [1360, 820],
    wait: 3500,
    marks: (page, say) => [
      [page.getByRole("textbox").first(), "tl"],
      [page.getByRole("toolbar"), "tl"],
      [button(page, say("读者的信息", "Reader's details")), "br"],
      [page.getByRole("textbox", { name: say("正文", "Text") }), "tr"],
    ],
  },

  // ── 公告 ──
  announcements: {
    path: "/access/announcements",
    size: [1320, 520],
    marks: (page, say) => [
      [button(page, say("写公告", "Write announcement")), "bl"],
      [cell(rows(page).nth(1), 1), "bl"],
      [cell(rows(page).nth(2), 2), "bl"],
      [cell(rows(page).nth(2), 3), "bl"],
      [rows(page).nth(0).getByRole("button").first().locator("xpath=.."), "tr"],
    ],
  },
  "announcement-new": {
    path: "/access/announcements",
    size: TALL,
    prepare: async (page, say) => {
      await button(page, say("写公告", "Write announcement")).click();
      await pause(page);
      await dialog(page).getByRole("textbox").nth(0).fill(say("今晚维护", "Maintenance tonight"));
      await dialog(page).getByRole("textbox").nth(1).fill(say("23:00 起维护 10 分钟，期间请求会失败。", "10 minutes from 23:00. Requests will fail meanwhile."));
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("textbox").nth(1), "tr"],
      [dialog(page).getByText(say("重要公告", "Important"), { exact: true }).locator("xpath=ancestor-or-self::label[1]"), "tr"],
      [dialog(page).getByTestId("announcement-preview"), "tr"],
      [dialog(page).getByRole("radio", { name: say(/^所有人/, /^Everyone/) }).locator("xpath=ancestor-or-self::*[self::label or @role='radio'][1]"), "tr"],
      [dialog(page).getByText(say("定时发布", "At a set time")).first(), "tr"],
      [dialog(page).getByText(say("到时自动撤下", "At a set time")).last(), "tr"],
    ],
  },

  // ── 租户 ──
  tenants: {
    path: "/governance/tenants",
    size: [1140, 480],
    marks: (page, say) => [
      [button(page, say("新建租户", "New tenant")), "bl"],
      [cell(rows(page).nth(0), 1), "bl"],
      [cell(rows(page).nth(0), 4), "bl"],
    ],
  },
  "tenant-created": {
    path: "/governance/tenants",
    size: TALL,
    prepare: async (page, say) => {
      await button(page, say("新建租户", "New tenant")).click();
      await pause(page);
      const box = (name: RegExp) => dialog(page).getByRole("textbox", { name });
      await box(say(/^名称/, /^Name/)).fill(say("蓝鲸贸易", "Globex"));
      await box(say(/^管理员用户名/, /^Admin(istrator)? username/)).fill("yusuf");
      await box(say(/^管理员显示名称/, /^Admin(istrator)? display name/)).fill(say("余声", "Yusuf Demir"));
      await dialog(page).locator("input[type=password], input[autocomplete=new-password]").first().fill("Sample-Password-1");
      // 到期时间必填：直接提交，它会自己打开日历，挑 31 日，再提交一次。
      await inDialog(page, say("新建租户", "New tenant")).click();
      await pause(page, 600);
      await dialog(page).getByText("31", { exact: true }).last().click();
      await page.keyboard.press("Escape");
      await pause(page, 600);
      await page.getByRole("dialog").first().getByRole("button", { name: say("新建租户", "New tenant"), exact: true }).click();
      await pause(page, 1500);
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).locator("code").nth(0), "tr"],
      [dialog(page).locator("code").nth(1), "tr"],
      [dialog(page).locator("code").nth(2), "tr"],
      [inDialog(page, say(/^复制全部$/, /^Copy all$/)), "tl"],
    ],
  },
  "tenant-admins": {
    path: "/governance/tenants",
    size: TALL,
    prepare: async (page, say) => {
      await rows(page).nth(1).getByRole("button", { name: say("管理员账号", "Administrators") }).click();
      await pause(page);
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByText("https://relay.example.com/manage/login").first(), "r"],
      [inDialog(page, say(/改名/, /Rename/)), "bl"],
      [inDialog(page, say(/设置密码/, /Set password/)), "br"],
    ],
  },

  // ── 门户设置 ──
  "portal-settings": {
    path: "/access/portal-settings",
    size: [1100, 1090],
    marks: (page, say) => [
      [page.getByRole("tablist").first(), "r"],
      [page.getByRole("switch", { name: say("服务状态", "Service status") }), "bl"],
      [page.getByRole("complementary").getByRole("img").first(), "tr"],
    ],
  },
  "portal-look": {
    path: "/access/portal-settings?tab=look",
    size: [1100, 1090],
    prepare: async (page, say) => {
      await page.getByRole("radio", { name: say("表格", "Table"), exact: true }).click();
      await pause(page);
    },
    marks: (page, say) => [
      ...[
        say("「我的 Key」怎么摆", "My keys"),
        say("疏密", "Spacing"),
        say("文字大小", "Text size"),
        say("页面宽度", "Page width"),
      ].map((name): [Locator, "tr"] => [page.getByRole("group", { name }), "tr"]),
      [page.getByRole("complementary").getByRole("img").first(), "tr"],
    ],
  },

  // ── 自助注册 ──
  "signup-settings": {
    path: "/access/registration",
    size: [1240, 1130],
    marks: (page, say) => [
      [button(page, say("复制注册链接", "Copy sign-up link")), "r"],
      [page.getByRole("switch", { name: say("开放注册", "Open sign-up") }), "r"],
      [page.getByLabel(say("自带额度", "Starting credit")), "r"],
      [page.getByTestId("signup-preview").locator("form"), "tr"],
    ],
  },
  "signup-mail": {
    path: "/access/registration?tab=mail",
    size: [1240, 1230],
    prepare: (page, say) => page.getByLabel(say("发一封测试邮件", "Send a test email")).fill("me@example.com"),
    marks: (page, say) => [
      [page.getByRole("combobox", { name: say("邮件服务", "Mail service") }), "tr"],
      [page.getByLabel(say("密码", "Password"), { exact: true }), "tr"],
      [page.getByLabel(say("发件地址", "From address")), "tr"],
      [button(page, say("发测试邮件", "Send test email")), "tr"],
      [page.getByTestId("mail-preview"), "tr"],
    ],
  },
  "signup-rules": {
    path: "/access/registration?tab=rules",
    size: [1240, 1250],
    marks: (page, say) => [
      [page.getByRole("switch", { name: say("邀请码", "Invite codes"), exact: true }), "r"],
      [page.getByRole("radio", { checked: true }), "tl"],
      [page.getByLabel(say(/给邀请人.*送多少额度/, /To the inviter.*credit/i)), "tr"],
      [page.getByTestId("invite-preview"), "tl"],
    ],
  },
  "signup-invite-new": {
    path: "/access/registration?tab=invites",
    size: TALL,
    prepare: async (page, say) => {
      await button(page, say("新建邀请码", "New invite code")).first().click();
      await pause(page);
      await dialog(page).getByLabel(say("备注", "Note")).fill(say("给林一", "For Alice"));
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("radio", { name: say("自己起一个", "Your own") }), "tr"],
      [dialog(page).getByLabel(say("每个码能用几次", "Uses per code")), "r"],
      [dialog(page).getByLabel(say("送什么", "What it gives")), "l"],
      [dialog(page).getByRole("radiogroup", { name: say("到期时间", "Expires") }), "tr"],
    ],
  },
  "signup-invites": {
    path: "/access/registration?tab=invites",
    size: [1320, 620],
    marks: (page, say) => [
      [page.getByRole("radiogroup", { name: say("谁的邀请码", "Whose codes") }), "tl"],
      [rows(page).nth(0).getByRole("link"), "tr"],
      [button(page, say("复制邀请链接", "Copy invite link")).first(), "tl"],
    ],
  },
  "signup-portal": {
    path: "/portal?tenant=acme",
    mode: "signed-out",
    options: { portal: true, signup: true },
    size: PORTAL,
    prepare: async (page) => {
      await page.getByTestId("portal-entry-switch").click();
      await pause(page);
    },
    marks: (page, say) => [
      [page.getByRole("textbox", { name: say("邮箱", "Email") }), "tr"],
      [page.getByTestId("portal-entry-submit"), "tr"],
      [page.getByTestId("portal-entry-switch"), "r"],
    ],
  },
  "signup-portal-details": {
    path: "/portal?tenant=acme&invite=FRIENDS",
    mode: "signed-out",
    options: { portal: true, signup: true },
    size: PORTAL,
    prepare: async (page, say) => {
      await page.getByRole("textbox", { name: say("邮箱", "Email") }).fill("nora.w@example.com");
      await page.getByTestId("portal-entry-submit").click();
      await pause(page);
      await page.getByRole("textbox", { name: say("邮箱验证码，6 位数字", "6-digit email code") }).fill("482916");
      await pause(page, 1800);
      await page.locator("[autocomplete=new-password]").fill("Example-Passw0rd");
      await pause(page);
    },
    marks: (page, say) => [
      [page.locator("[autocomplete=new-password]"), "tr"],
      [page.getByRole("textbox", { name: say("邀请码", "Invite code") }), "tr"],
      [page.getByTestId("portal-entry-submit"), "tr"],
    ],
  },
  "signup-portal-invites": {
    path: "/portal",
    mode: "portal",
    options: { invites: true },
    size: [1280, 900],
    prepare: (page) => portalTab(page, "invites"),
    marks: (page) => [
      [page.getByTestId("invite-ticket"), "tl"],
      [page.locator(".dk-inv-terms"), "l"],
      [page.getByTestId("invited-list"), "tl"],
    ],
  },

  // ── 后台成员与角色 ──
  members: {
    path: "/governance/users",
    size: [1100, 560],
    marks: (page, say) => [
      [menu(page, say("后台成员", "Admin Members")), "tl"],
      [button(page, say("添加成员", "Add member")), "bl"],
      [cell(rows(page).nth(1), 2), "bl"],
      [rows(page).nth(1).getByRole("button", { name: say("重置密码", "Reset password") }), "br"],
      [cell(rows(page).nth(1), 1), "bl"],
    ],
  },
  "member-new": {
    path: "/governance/users",
    size: TALL,
    prepare: async (page, say) => {
      await button(page, say("添加成员", "Add member")).click();
      await pause(page);
      await dialog(page).getByRole("textbox").nth(0).fill("owen");
      await dialog(page).getByRole("textbox").nth(1).fill(say("欧文", "Owen Brooks"));
      await dialog(page).getByRole("radio", { name: say(/^用户运营/, /^User Operations/) }).click();
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("textbox").nth(0), "tr"],
      [dialog(page).getByRole("radiogroup").nth(0), "tr"],
      [dialog(page).getByRole("radio", { name: say(/^用户运营/, /^User Operations/) }), "tr"],
      [inDialog(page, say("添加成员", "Add member")), "tr"],
    ],
  },
  roles: {
    path: "/governance/roles",
    size: [1100, 480],
    marks: (page, say) => [
      [cell(rows(page).nth(1), 0), "bl"],
      [cell(rows(page).nth(1), 2), "br"],
      [rows(page).nth(1).getByRole("button", { name: say("复制一份再改", "Copy and adjust") }), "br"],
    ],
  },
  "role-copy": {
    path: "/governance/roles",
    size: TALL,
    prepare: copyRole,
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("combobox"), "tr"],
      [dialog(page).getByRole("textbox").first(), "tr"],
      [inDialog(page, say("下一步：调整权限", "Next: adjust permissions")), "tr"],
    ],
  },
  "role-permissions": {
    path: "/governance/roles",
    size: [1100, 1100],
    prepare: async (page, say) => {
      await copyRole(page, say);
      await inDialog(page, say("下一步：调整权限", "Next: adjust permissions")).click();
      await pause(page, 1500);
      await dialog(page).getByRole("checkbox", { name: say("请求日志", "request logs"), exact: true }).scrollIntoViewIfNeeded();
      await dialog(page).getByRole("checkbox", { name: say("查看请求正文", "Read request bodies") }).evaluate((el) => el.scrollIntoView({ block: "center" }));
      await pause(page, 500);
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("treeitem", { name: say(/^查看请求日志/, /^View request logs/) }), "tr"],
      [dialog(page).getByRole("treeitem", { name: say(/^查看请求正文/, /^Read request bodies/) }), "tr"],
      [dialog(page).getByRole("button").last(), "tr"],
    ],
  },

  // ── 接入上游 ──
  accounts: {
    path: "/access/ai-accounts",
    size: [1100, 620],
    marks: (page, say) => [
      [menu(page, say("AI 账号", "AI Accounts")), "tl"],
      [button(page, say("添加 AI 账号", "Add AI account")), "bl"],
    ],
  },
  "account-add": {
    path: "/access/ai-accounts",
    size: TALL,
    prepare: addAccount,
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("tablist"), "br"],
      [inDialog(page, say("前往 Codex 登录", "Sign in with Codex")), "r"],
      [dialog(page).getByRole("figure"), "tr"],
      [dialog(page).getByRole("listitem").nth(2), "tr"],
    ],
  },
  "account-import": {
    path: "/access/ai-accounts",
    size: TALL,
    prepare: async (page, say) => {
      await addAccount(page, say);
      await dialog(page).getByRole("radio", { name: say("Refresh Token 导入", "Refresh token import") }).click();
      await pause(page, 900);
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("radio", { name: say("Refresh Token 导入", "Refresh token import") }), "t"],
      [dialog(page).getByRole("textbox"), "tr"],
      [inDialog(page, say("导入", "Import")), "r"],
      [dialog(page).getByRole("tab", { name: say("认证文件", "Auth files") }), "tr"],
    ],
  },
  "account-card": {
    path: "/access/ai-accounts",
    size: [1100, 1260],
    crop: (page, say) => [accountCard(page, say)],
    pad: 8,
    marks: (page, say) => [
      [accountCard(page, say).getByText("MAX 20X"), "l"],
      [accountCard(page, say).getByText(say(/剩余 18 天/, /18d left/)), "t"],
      [accountCard(page, say).getByText(say(/^成功率/, /^Success Rate/)).first(), "r"],
      [accountCard(page, say).getByText(say(/5小时/, /5h/)).first(), "l"],
      [accountCard(page, say).getByRole("button", { name: say("更多操作", "More actions") }), "r"],
    ],
  },
  providers: {
    path: "/access/ai-providers",
    size: [1100, 560],
    prepare: async (page) => {
      await page.getByRole("tab", { name: /OpenAI/ }).last().click();
      await pause(page, 900);
    },
    marks: (page, say) => [
      [menu(page, say("AI 供应商", "AI Providers")), "tl"],
      [page.locator("main").getByRole("tablist").first(), "bl"],
      [button(page, say("新建", "New")), "bl"],
    ],
  },
  "provider-new": {
    path: "/access/ai-providers",
    size: TALL,
    prepare: async (page, say) => {
      await page.getByRole("tab", { name: /OpenAI/ }).last().click();
      await pause(page, 700);
      await button(page, say("新建", "New")).click();
      await pause(page);
      await dialog(page).getByRole("textbox").nth(0).fill("OpenRouter");
      await dialog(page).getByRole("textbox").nth(1).fill("https://openrouter.ai/api/v1");
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("textbox").nth(0), "l"],
      [dialog(page).getByRole("textbox").nth(1), "r"],
      [field(page, say("粘贴 API 密钥", "Paste API key")), "l"],
      [inDialog(page, say("新建", "Create")), "tr"],
    ],
  },
  "model-plaza": {
    path: "/models/plaza",
    size: [1100, 620],
    marks: (page, say) => [
      [menu(page, say("模型广场", "Model Plaza")), "tl"],
      [page.getByRole("heading", { name: "claude-opus-5-6" }), "tr"],
    ],
  },
  proxies: {
    path: "/models/proxies",
    size: [1100, 460],
    marks: (page, say) => [
      [button(page, say("新建代理", "New proxy")), "bl"],
      [cell(rows(page).nth(1), 3), "br"],
    ],
  },

  // ── 渠道分组 ──
  groups: {
    path: "/models/channel-groups",
    size: [1280, 780],
    marks: (page, say) => [
      [button(page, say("新建分组", "New group")), "b"],
      [button(page, say("模拟请求", "Simulate a request")), "b"],
      [cell(rows(page).nth(1), 6), "bl"],
      [cell(rows(page).nth(1), 7), "br"],
      [page.getByRole("region", { name: say("池容量", "Pool capacity") }), "br"],
    ],
  },
  "group-edit": {
    path: "/models/channel-groups",
    size: [1100, 1700],
    prepare: async (page) => {
      await rows(page).nth(1).getByRole("button").first().click();
      await pause(page, 1500);
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [field(page, say("访问路径", "Path")), "tr"],
      [dialog(page).getByRole("combobox", { name: say("分配方式", "Distribution") }), "tr"],
      [dialog(page).getByRole("checkbox", { name: say("启用会话粘性", "Enable session stickiness") }), "tl"],
    ],
  },
  simulation: {
    path: "/models/channel-groups",
    size: TALL,
    prepare: async (page, say) => {
      await button(page, say("模拟请求", "Simulate a request")).click();
      await pause(page);
      const pick = async (index: number, name: RegExp) => {
        await dialog(page).getByRole("combobox").nth(index).click();
        await pause(page, 500);
        await page.getByRole("option", { name }).first().click();
        await pause(page, 400);
      };
      await pick(0, say(/^林一/, /^Alice/));
      await pick(1, /gpt-5\.6-sol/);
      await inDialog(page, say("开始模拟", "Simulate")).click();
      await pause(page, 1500);
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("combobox").nth(0), "l"],
      [dialog(page).getByRole("combobox").nth(1), "r"],
      [dialog(page).getByRole("paragraph").filter({ hasText: say(/^由 .* 处理$/, /^Served by/) }).locator("xpath=../.."), "tr"],
      [dialog(page).getByRole("list").first(), "tr"],
      [dialog(page).getByRole("row").filter({ hasText: "ci@example.com" }), "tr"],
    ],
  },

  // ── 监控、日志、告警 ──
  monitor: {
    path: "/runtime/monitor",
    size: [1100, 840],
    marks: (page, say) => [
      [page.getByRole("heading", { name: say("健康评分", "Health score") }).locator("xpath=.."), "tr"],
      [page.getByRole("heading", { name: say(/^实时流量/, /^Live traffic/) }).locator("xpath=.."), "tr"],
      [page.getByRole("heading", { name: say(/^在途请求/, /^Requests in flight/) }), "tr"],
    ],
  },
  logs: {
    path: "/runtime/request-logs",
    size: [1240, 620],
    marks: (page, say) => [
      [page.getByRole("tablist", { name: say("时间范围", "Time range") }), "bl"],
      [page.getByRole("tablist", { name: say("按状态过滤", "Filter by status") }), "bl"],
      [page.getByRole("search").getByRole("button").first(), "tr"],
      [rows(page).nth(1).getByRole("button").first(), "bl"],
    ],
  },
  "logs-filter": {
    path: "/runtime/request-logs",
    size: [1100, 640],
    prepare: async (page) => {
      await page.getByRole("search").getByRole("button").first().click();
      await pause(page);
    },
    marks: (page, say) => [
      [dialog(page).getByRole("searchbox"), "t"],
      [dialog(page).getByRole("tablist"), "l"],
      [dialog(page).getByRole("group", { name: say("右侧数字", "Rank by") }), "r"],
    ],
  },
  "log-failed": {
    path: "/runtime/request-logs",
    size: [1280, 1300],
    prepare: async (page) => {
      const row = rows(page).filter({ hasText: /失败|Failed/ }).first();
      await row.getByRole("button").first().click();
      await pause(page, 1500);
    },
    crop: (page, say) => [
      rows(page).filter({ hasText: /失败|Failed/ }).first(),
      button(page, say("查看错误详情", "View error details")).locator("xpath=ancestor::*[@role='gridcell' or self::td][1]"),
    ],
    pad: 6,
    marks: (page, say) => [
      [button(page, say("查看错误详情", "View error details")), "r"],
      [page.locator("dt, [role=term]").filter({ hasText: say(/^请求 ID$/, /^Request ID$/) }).first().locator("xpath=.."), "l"],
      [page.locator("dt, [role=term]").filter({ hasText: say(/^渠道$/, /^Channel$/) }).first().locator("xpath=.."), "r"],
    ],
  },
  "usage-board": {
    path: "/runtime/usage-board",
    size: [1180, 820],
    marks: (page, say) => [
      [page.getByRole("radiogroup", { name: say("图表看哪个指标", "Metric shown in the chart") }), "tr"],
      [page.getByRole("table").first(), "bl"],
      [page.getByRole("radiogroup", { name: say("按什么统计", "Group by") }), "l"],
    ],
  },
  alerts: {
    path: "/system/alerts",
    size: [1100, 640],
    marks: (page, say) => [
      [page.getByRole("switch").first(), "bl"],
      [button(page, say("新建通道", "New channel")), "bl"],
      [page.getByRole("tab", { name: say("规则", "Rules") }), "br"],
    ],
  },
  masking: {
    path: "/runtime/privacy-masking",
    size: [1100, 700],
    marks: (page, say) => [
      [page.getByRole("tab", { name: say("设置", "Settings") }), "br"],
      [page.getByRole("figure").first(), "tr"],
    ],
  },

  // ── 系统 ──
  system: {
    path: "/runtime/system",
    size: [1100, 860],
    marks: (page, say) => [
      [page.getByText(say("版本", "Version"), { exact: true }).first().locator("xpath=ancestor::section[1]"), "tr"],
      [page.getByText(say("UI 版本", "UI Version"), { exact: true }).first().locator("xpath=ancestor::section[1]"), "tr"],
      [button(page, say("检查 Docker 更新", "Check Docker Update")), "l"],
    ],
  },
  update: {
    path: "/runtime/system",
    options: { update: true },
    size: TALL,
    prepare: async (page, say) => {
      await button(page, say("检查 Docker 更新", "Check Docker Update")).click();
      await pause(page, 1800);
    },
    crop: (page) => [dialog(page)],
    marks: (page, say) => [
      [dialog(page).getByRole("definition").first(), "tl"],
      [inDialog(page, say("立即更新", "Update now")), "tr"],
    ],
  },
  config: {
    path: "/system/config",
    size: [1100, 720],
    marks: (page, say) => [
      [page.getByRole("textbox", { name: say("搜索设置", "Search settings") }).or(page.getByRole("searchbox")), "tl"],
      [page.getByRole("tab", { name: say("源码编辑", "Source Editor") }), "tr"],
      [page.getByRole("textbox", { name: say("监听端口", "Port") }), "tl"],
    ],
  },
};
