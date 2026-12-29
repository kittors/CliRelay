<script setup lang="ts">
import { ICONS, type IconName } from "../icons";

/** 只起装饰作用的图标对读屏隐藏；单独表示意思时（比如表格里的勾）给 label。 */
const props = defineProps<{ name: IconName; label?: string }>();
</script>

<template>
  <svg
    class="icon"
    :class="`icon-${name}`"
    viewBox="0 0 24 24"
    :role="props.label ? 'img' : undefined"
    :aria-label="props.label"
    :aria-hidden="props.label ? undefined : 'true'"
    v-html="ICONS[name]"
  />
</template>
