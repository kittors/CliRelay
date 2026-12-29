<script setup lang="ts">
import { computed } from "vue";
import { useData, withBase } from "vitepress";
import type { IconName } from "../icons";
import Icon from "./Icon.vue";

/**
 * 首页的四个入口：先认出自己是哪种人，再进去。
 * 画面能用真实界面的就用真实界面（shot 是图名，width 是缩到多宽，x / y 是左上角从哪里开始露，单位都是像素），没有界面的画一小段终端。
 */
type Door = {
  icon: IconName;
  title: string;
  text: string;
  action: string;
  link: string;
  shot?: { name: string; width: number; x: number; y: number };
  lines?: string[];
};
const zh: Door[] = [
  {
    icon: "person",
    title: "我只是用",
    text: "别人给了你一个地址和账号，或者一把 Key。看还剩多少额度，把 Claude Code、Codex 接上。",
    action: "怎么用",
    link: "/use/portal",
    shot: { name: "portal-home", width: 780, x: 8, y: 48 },
  },
  {
    icon: "panel",
    title: "我管后台",
    text: "给人建账号、定额度，接上游账号，看谁在用、哪里出错。",
    action: "怎么管",
    link: "/admin/portal-users",
    shot: { name: "portal-users", width: 860, x: 172, y: 34 },
  },
  {
    icon: "server",
    title: "我要部署",
    text: "在自己的服务器上装起来，配上域名，学会备份和升级。",
    action: "怎么装",
    link: "/deploy/docker",
    lines: ["docker compose up -d", "docker compose ps"],
  },
  {
    icon: "lifebuoy",
    title: "出了问题",
    text: "登不进去、报 401 或 429、页面不对，按看到的现象找原因。",
    action: "怎么查",
    link: "/help/faq",
    shot: { name: "log-failed", width: 800, x: 8, y: 8 },
  },
];
const en: Door[] = [
  {
    icon: "person",
    title: "I just use it",
    text: "Somebody gave you an address with an account, or a key. See what is left and connect Claude Code or Codex.",
    action: "How to use it",
    link: "/en/use/portal",
    shot: { name: "portal-home", width: 780, x: 8, y: 48 },
  },
  {
    icon: "panel",
    title: "I run the panel",
    text: "Create accounts, set quotas, connect upstream accounts, and see who uses what and where it fails.",
    action: "How to run it",
    link: "/en/admin/portal-users",
    shot: { name: "portal-users", width: 860, x: 172, y: 34 },
  },
  {
    icon: "server",
    title: "I deploy it",
    text: "Install it on your own server, put it behind a domain, and learn to back it up and upgrade it.",
    action: "How to install it",
    link: "/en/deploy/docker",
    lines: ["docker compose up -d", "docker compose ps"],
  },
  {
    icon: "lifebuoy",
    title: "Something is wrong",
    text: "Cannot sign in, a 401 or 429, a page that looks off: start from what you see.",
    action: "How to find out",
    link: "/en/help/faq",
    shot: { name: "log-failed", width: 800, x: 8, y: 8 },
  },
];
const { lang } = useData();
const english = computed(() => lang.value.startsWith("en"));
const doors = computed(() => (english.value ? en : zh));
const image = (name: string) => withBase(`/shots/${english.value ? "en" : "zh"}/${name}.webp`);
</script>

<template>
  <nav class="doors" :aria-label="english ? 'Which one are you?' : '你是哪一种？'">
    <a v-for="door in doors" :key="door.link" :href="withBase(door.link)">
      <span class="scene" aria-hidden="true">
        <span v-if="door.shot" class="pane">
          <img
            :src="image(door.shot.name)"
            alt=""
            loading="lazy"
            :style="{ width: `${door.shot.width}px`, translate: `${-door.shot.x}px ${-door.shot.y}px` }"
          />
        </span>
        <span v-else class="screen">
          <span v-for="line in door.lines" :key="line">{{ line }}</span>
          <span class="ready"><Icon name="check" />{{ english ? "Running on port 8317" : "已经在 8317 端口跑起来了" }}</span>
        </span>
      </span>
      <span class="title"><Icon :name="door.icon" />{{ door.title }}</span>
      <span class="text">{{ door.text }}</span>
      <span class="go">{{ door.action }}<Icon name="arrow" /></span>
    </a>
  </nav>
</template>
