<script setup lang="ts">
import { computed } from "vue";
import { useData, withBase } from "vitepress";
import Phone from "./Phone.vue";

/** 首屏的画面：管理员看到的后台，叠一台用户手里的手机。两张都是文档里用的真实界面图。 */
const { lang } = useData();
const english = computed(() => lang.value.startsWith("en"));
const shot = (name: string) => withBase(`/shots/${english.value ? "en" : "zh"}/${name}.webp`);
</script>

<template>
  <div class="home-scene">
    <div class="window">
      <div class="chrome" aria-hidden="true"><i /><i /><i /></div>
      <img
        :src="shot('monitor')"
        width="1100"
        height="840"
        :alt="english ? 'The admin panel: health score and live traffic' : '后台的监控中心：健康评分和实时流量'"
      />
    </div>
    <Phone :alt="english ? 'The portal on an iPhone: how much is left' : 'iPhone 上的用户门户：还能用多少'" />
  </div>
</template>
