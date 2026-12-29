import type { IconName } from "./icons";

/** tone：main 是这张图的主角，quiet 是可有可无或停着的，warn 是这次走不通的。 */
type Node = { icon?: IconName | "logo"; title: string; text?: string; code?: string; tone?: "main" | "quiet" | "warn" };
/** lanes 是一行一行，行里是一格一格，格里可以叠几个；links 是格与格之间箭头上的字。 */
type Diagram = { label: string; lanes: Node[][][]; links?: string[]; caption?: string };

export const DIAGRAMS: Record<string, { zh: Diagram; en: Diagram }> = {
  how: {
    zh: {
      label: "请求从工具出发，经过 CliRelay，到达上游",
      lanes: [
        [
          [
            { icon: "terminal", title: "你的工具", text: "Claude Code、Codex、Gemini CLI、自己写的程序" },
          ],
          [{ icon: "logo", title: "CliRelay", text: "认出是谁的 Key，看额度够不够，挑一个账号", tone: "main" }],
          [
            { icon: "person", title: "订阅账号", text: "Claude、ChatGPT、Google、Grok" },
            { icon: "key", title: "API Key", text: "OpenRouter、Bedrock、各家官方接口" },
          ],
        ],
      ],
      links: ["一个地址，一把 Key", "哪个能用走哪个"],
    },
    en: {
      label: "A request goes from your tool through CliRelay to an upstream",
      lanes: [
        [
          [{ icon: "terminal", title: "Your tools", text: "Claude Code, Codex, Gemini CLI, your own programs" }],
          [{ icon: "logo", title: "CliRelay", text: "Knows whose key it is, checks the quota, picks an account", tone: "main" }],
          [
            { icon: "person", title: "Subscriptions", text: "Claude, ChatGPT, Google, Grok" },
            { icon: "key", title: "API keys", text: "OpenRouter, Bedrock, official APIs" },
          ],
        ],
      ],
      links: ["One address, one key", "Whichever is available"],
    },
  },

  people: {
    zh: {
      label: "三种人各走各的门，由不同的东西决定能做什么",
      lanes: [
        [
          [{ icon: "panel", title: "管网关的人", text: "你把他建成「后台成员」" }],
          [{ icon: "lock", title: "后台登录", code: "/manage" }],
          [{ icon: "template", title: "后台角色", text: "决定他能看哪些页面、能改什么" }],
        ],
        [
          [{ icon: "person", title: "用网关的人", text: "你把他建成「门户用户」" }],
          [{ icon: "lock", title: "门户登录", code: "/manage/portal" }],
          [{ icon: "template", title: "额度模板", text: "决定他能用多少、用哪些模型" }],
        ],
        [
          [{ icon: "key", title: "只有一把 Key 的人", text: "不用给他建后台账号" }],
          [{ icon: "globe", title: "贴上 Key 就能看", code: "/manage/key" }],
          [{ icon: "chart", title: "这把 Key 的用量", text: "只看得到这一把" }],
        ],
      ],
      links: ["从这里进", "进去以后"],
    },
    en: {
      label: "Three kinds of people use three doors, and different things decide what they can do",
      lanes: [
        [
          [{ icon: "panel", title: "Runs the gateway", text: "Add them as an admin member" }],
          [{ icon: "lock", title: "Admin sign-in", code: "/manage" }],
          [{ icon: "template", title: "Admin role", text: "Decides which pages they see and what they change" }],
        ],
        [
          [{ icon: "person", title: "Uses the gateway", text: "Add them as a portal user" }],
          [{ icon: "lock", title: "Portal sign-in", code: "/manage/portal" }],
          [{ icon: "template", title: "Quota template", text: "Decides how much they get and which models" }],
        ],
        [
          [{ icon: "key", title: "Only has a key", text: "No sign-in needed" }],
          [{ icon: "globe", title: "Paste the key", code: "/manage/key" }],
          [{ icon: "chart", title: "Usage of that key", text: "That one key and nothing else" }],
        ],
      ],
      links: ["comes in here", "and then"],
    },
  },

  quota: {
    zh: {
      label: "额度模板定上限，账号下所有 Key 共用，单把 Key 可以更小",
      lanes: [
        [
          [{ icon: "template", title: "额度模板「研发」", text: "每天 60 美元" }],
          [{ icon: "person", title: "林一的账号", text: "每天一共 60 美元，三把 Key 一起花", tone: "main" }],
          [
            { icon: "key", title: "笔记本", text: "没单独设，最多花到 60" },
            { icon: "key", title: "服务器脚本", text: "单独设了每天 20，到 20 就停" },
            { icon: "key", title: "给同事试用", text: "单独设了每天 5" },
          ],
        ],
      ],
      links: ["定上限", "大家共用"],
      caption: "改模板，用它的所有人一起变。单把 Key 只能设得更小，不能比账号大。",
    },
    en: {
      label: "The template sets the limit, all keys of the account share it, and one key can have less",
      lanes: [
        [
          [{ icon: "template", title: "Template “Engineering”", text: "$60 a day" }],
          [{ icon: "person", title: "Alice's account", text: "$60 a day in total, spent by three keys", tone: "main" }],
          [
            { icon: "key", title: "Laptop", text: "No limit of its own, up to $60" },
            { icon: "key", title: "Server scripts", text: "Its own limit: stops at $20 a day" },
            { icon: "key", title: "Teammate trial", text: "Its own limit: $5 a day" },
          ],
        ],
      ],
      links: ["sets the limit", "shared by all"],
      caption: "Change the template and everyone on it changes. A key can only have less than its account, never more.",
    },
  },

  route: {
    zh: {
      label: "请求先进渠道分组，跳过正在休息的账号，交给空闲的那个",
      lanes: [
        [
          [{ icon: "key", title: "林一的 Key", text: "要用 gpt-5.6-sol" }],
          [{ icon: "branch", title: "渠道分组 coding", text: "里面有三个账号，挑负载最低的", tone: "main" }],
          [
            { icon: "clock", title: "ci 账号", text: "刚被限流，正在休息，跳过", tone: "warn" },
            { icon: "cloud", title: "team-a 账号", text: "现在最空，走这个" },
            { icon: "cloud", title: "team-b 账号", text: "上一个出错了再换它", tone: "quiet" },
          ],
        ],
      ],
      links: ["Key 属于哪个分组", "谁空就给谁"],
    },
    en: {
      label: "A request enters a channel group, skips the account that is resting and goes to the idle one",
      lanes: [
        [
          [{ icon: "key", title: "Alice's key", text: "asks for gpt-5.6-sol" }],
          [{ icon: "branch", title: "Channel group coding", text: "Three accounts; the least loaded wins", tone: "main" }],
          [
            { icon: "clock", title: "ci account", text: "Just rate limited, resting, skipped", tone: "warn" },
            { icon: "cloud", title: "team-a account", text: "The least busy, so it goes here" },
            { icon: "cloud", title: "team-b account", text: "Next if the first one fails", tone: "quiet" },
          ],
        ],
      ],
      links: ["which group the key uses", "whoever is free"],
    },
  },

  compose: {
    zh: {
      label: "浏览器和工具只连 8317，CliRelay 在后面用数据库和 Redis",
      lanes: [
        [
          [
            { icon: "terminal", title: "工具", text: "Claude Code、Codex" },
            { icon: "globe", title: "浏览器", text: "后台、门户" },
          ],
          [{ icon: "logo", title: "CliRelay", text: "容器名 cli-proxy-api", tone: "main" }],
          [
            { icon: "database", title: "PostgreSQL", text: "所有数据，必须备份" },
            { icon: "bolt", title: "Redis", text: "缓存和限流，丢了会重建" },
            { icon: "refresh", title: "更新器", text: "点更新时由它换新版本" },
          ],
        ],
      ],
      links: ["端口 8317", "Docker 内部"],
    },
    en: {
      label: "Browsers and tools connect to 8317 only; CliRelay uses the database and Redis behind it",
      lanes: [
        [
          [
            { icon: "terminal", title: "Tools", text: "Claude Code, Codex" },
            { icon: "globe", title: "Browser", text: "Admin panel, portal" },
          ],
          [{ icon: "logo", title: "CliRelay", text: "Container cli-proxy-api", tone: "main" }],
          [
            { icon: "database", title: "PostgreSQL", text: "All data, back it up" },
            { icon: "bolt", title: "Redis", text: "Cache and rate limits, rebuilt if lost" },
            { icon: "refresh", title: "Updater", text: "Swaps in a new version when you click update" },
          ],
        ],
      ],
      links: ["port 8317", "inside Docker"],
    },
  },

  proxy: {
    zh: {
      label: "外面的人连 nginx 的 443，nginx 再转给只监听本机的 CliRelay",
      lanes: [
        [
          [{ icon: "globe", title: "外面的人", text: "打开你的域名" }],
          [{ icon: "lock", title: "nginx", text: "放证书，管 HTTPS" }],
          [{ icon: "logo", title: "CliRelay", text: "只听本机的 8317", tone: "main" }],
        ],
      ],
      links: ["HTTPS 443", "HTTP 8317"],
    },
    en: {
      label: "People connect to nginx on 443, and nginx forwards to CliRelay, which listens on this machine only",
      lanes: [
        [
          [{ icon: "globe", title: "Everyone outside", text: "Opens your domain" }],
          [{ icon: "lock", title: "nginx", text: "Holds the certificate, does HTTPS" }],
          [{ icon: "logo", title: "CliRelay", text: "Listens on 8317 on this machine only", tone: "main" }],
        ],
      ],
      links: ["HTTPS 443", "HTTP 8317"],
    },
  },

  versions: {
    zh: {
      label: "服务要你来升级，面板自己会更新",
      lanes: [
        [
          [{ icon: "server", title: "服务", text: "转发请求、存数据" }],
          [{ icon: "person", title: "你来升级", text: "在面板里点，或者在服务器上敲命令", tone: "main" }],
        ],
        [
          [{ icon: "panel", title: "管理面板", text: "你在浏览器里看到的页面" }],
          [{ icon: "refresh", title: "自己更新", text: "每 3 小时看一次有没有新的" }],
        ],
      ],
    },
    en: {
      label: "You upgrade the service; the panel updates itself",
      lanes: [
        [
          [{ icon: "server", title: "Service", text: "Forwards requests, stores data" }],
          [{ icon: "person", title: "You upgrade it", text: "In the panel, or with commands on the server", tone: "main" }],
        ],
        [
          [{ icon: "panel", title: "Admin panel", text: "The pages you see in the browser" }],
          [{ icon: "refresh", title: "Updates itself", text: "Looks for a new one every 3 hours" }],
        ],
      ],
    },
  },

  blame: {
    zh: {
      label: "看错误信息里的字样，分清是谁拦下来的",
      lanes: [
        [
          [{ icon: "key", title: "401", text: "Key 不对，或者停用了" }],
          [{ icon: "person", title: "先查自己的 Key", text: "少复制了几位？多了空格？" }],
        ],
        [
          [{ icon: "stop", title: "429 带 limit_exceeded", text: "你自己的额度用完了" }],
          [{ icon: "clock", title: "等恢复，或者找管理员加", text: "信息里写了用了多少、上限多少" }],
        ],
        [
          [{ icon: "cloud", title: "429 带 model_cooldown", text: "上游账号都在休息" }],
          [{ icon: "panel", title: "过一会儿再试", text: "老是这样，说明账号不够用" }],
        ],
        [
          [{ icon: "branch", title: "500 带 auth_not_found", text: "没有账号能接这个模型" }],
          [{ icon: "panel", title: "管理员去查渠道分组", text: "用「模拟请求」直接看原因" }],
        ],
      ],
    },
    en: {
      label: "The words in the error message tell you who refused",
      lanes: [
        [
          [{ icon: "key", title: "401", text: "The key is wrong or disabled" }],
          [{ icon: "person", title: "Check your key first", text: "A few characters missing? A stray space?" }],
        ],
        [
          [{ icon: "stop", title: "429 with limit_exceeded", text: "Your own quota is used up" }],
          [{ icon: "clock", title: "Wait, or ask for more", text: "The message says how much was used and the limit" }],
        ],
        [
          [{ icon: "cloud", title: "429 with model_cooldown", text: "Every upstream account is resting" }],
          [{ icon: "panel", title: "Try again shortly", text: "If it keeps happening, add accounts" }],
        ],
        [
          [{ icon: "branch", title: "500 with auth_not_found", text: "No account can serve this model" }],
          [{ icon: "panel", title: "An administrator checks the group", text: "“Simulate a request” shows the reason" }],
        ],
      ],
    },
  },
};
