<script setup lang="ts">
import { computed } from "vue";
import { useData } from "vitepress";

/** 把接入地址拆开讲：哪一段是主机、哪一段是分组路径、哪一段是 /v1。 */
const { lang } = useData();
const parts = computed(() =>
  lang.value.startsWith("en")
    ? [
        { code: "https://relay.example.com", title: "Your address", text: "Your administrator gives you this" },
        { code: "/coding", title: "Group path", text: "Only if you were given one" },
        { code: "/v1", title: "Version", text: "Codex and OpenAI clients need it; Claude Code and Gemini CLI do not" },
      ]
    : [
        { code: "https://relay.example.com", title: "你的地址", text: "找管理员要" },
        { code: "/coding", title: "分组路径", text: "管理员给了才加" },
        { code: "/v1", title: "版本", text: "Codex 和 OpenAI 类工具要加，Claude Code 和 Gemini CLI 不加" },
      ],
);
</script>

<template>
  <figure class="address">
    <div v-for="(part, index) in parts" :key="part.code" class="part" :class="`part-${index + 1}`">
      <code>{{ part.code }}</code>
      <strong>{{ part.title }}</strong>
      <span>{{ part.text }}</span>
    </div>
  </figure>
</template>
