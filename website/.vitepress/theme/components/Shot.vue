<script setup lang="ts">
import { computed, nextTick, onBeforeUnmount, onMounted, ref } from "vue";
import { useData, withBase } from "vitepress";
import manifest from "../../../data/shots.json";
import Icon from "./Icon.vue";

/**
 * 一张界面图：图上圈出位置、标上编号，图下按编号解释。
 * 位置由 `npm run shots` 从页面里量出来，写在 data/shots.json；说明写在组件里面，用 1. 2. 3. 的列表。
 */
const props = defineProps<{ name: string; alt: string; caption?: string }>();
const { lang } = useData();

type Entry = { width: number; height: number; marks: (string | number)[][] };
const locale = computed(() => (lang.value.startsWith("en") ? "en" : "zh"));
const shot = computed(() => {
  const found = (manifest as Record<string, Record<string, Entry>>)[locale.value][props.name];
  if (!found) throw new Error(`没有「${props.name}」这张图，先运行 npm run shots`);
  return found;
});
const src = computed(() => withBase(`/shots/${locale.value}/${props.name}.webp`));

const percent = (value: string | number) => `${Number(value) * 100}%`;
/**
 * 编号贴在框外面，不压住要看的字：角上只搭一点边（默认左上角），l r t b 完全放到那一侧。
 * 框比元素大出 2 像素，字不顶着框线；两个框挨着（菜单里相邻的两行）就改成往里收，免得叠在一起。
 * 偏移按编号的大小算，手机上编号变小时一起变。
 */
const NEAR = 8;
const marks = computed(() => {
  const { width, height } = shot.value;
  const boxes = shot.value.marks.map(([x, y, w, h]) => [+x * width, +y * height, (+x + +w) * width, (+y + +h) * height]);
  const crowded = (index: number) => {
    const [left, top, right, bottom] = boxes[index];
    return boxes.some(
      ([l, t, r, b], other) => other !== index && l < right + NEAR && r > left - NEAR && t < bottom + NEAR && b > top - NEAR,
    );
  };
  return shot.value.marks.map(([x, y, w, h, at = "tl"], index) => {
    const side = String(at);
    const gap = crowded(index) ? -2 : 2;
    const reach = side.length > 1 ? 0.2 : 0.72;
    const place = (from: string, to: string) =>
      side.includes(from)
        ? `calc(0% - var(--pin) * ${reach})`
        : side.includes(to)
          ? `calc(100% + var(--pin) * ${reach})`
          : "50%";
    return {
      frame: {
        left: `calc(${percent(x)} - ${gap}px)`,
        top: `calc(${percent(y)} - ${gap}px)`,
        width: `calc(${percent(w)} + ${gap * 2}px)`,
        height: `calc(${percent(h)} + ${gap * 2}px)`,
      },
      pin: { left: place("l", "r"), top: place("t", "b") },
    };
  });
});

const active = ref(-1);
const legend = ref<HTMLElement>();
const dialog = ref<HTMLDialogElement>();
const open = ref(false);

/** 鼠标停在哪条说明上，图上对应的框就亮出来，其余压暗。 */
const items = () => [...(legend.value?.querySelectorAll<HTMLElement>("ol > li") ?? [])];
const over = (event: Event) => {
  const item = (event.target as HTMLElement).closest("li");
  active.value = item ? items().indexOf(item) : -1;
};
const leave = () => (active.value = -1);

const show = async () => {
  open.value = true;
  await nextTick();
  dialog.value?.showModal();
};
const hide = () => dialog.value?.close();
const outside = (event: MouseEvent) => {
  if (event.target === dialog.value) hide();
};

onMounted(() => {
  legend.value?.addEventListener("pointerover", over);
  legend.value?.addEventListener("pointerleave", leave);
});
onBeforeUnmount(() => {
  legend.value?.removeEventListener("pointerover", over);
  legend.value?.removeEventListener("pointerleave", leave);
});
</script>

<template>
  <figure class="shot" :class="{ narrow: shot.width <= 600 }" :style="{ '--shot-width': `${shot.width}px` }">
    <button type="button" class="picture" :aria-label="locale === 'zh' ? `放大看：${alt}` : `Enlarge: ${alt}`" @click="show">
      <img :src="src" :alt="alt" :width="shot.width" :height="shot.height" loading="lazy" decoding="async" />
      <span
        v-for="(mark, index) in marks"
        :key="index"
        class="mark"
        :class="{ active: active === index, dimmed: active >= 0 && active !== index }"
        :style="mark.frame"
        aria-hidden="true"
      >
        <span class="pin" :style="mark.pin">{{ index + 1 }}</span>
      </span>
      <span class="hint" aria-hidden="true"><Icon name="zoom" /></span>
    </button>
    <figcaption v-if="caption || $slots.default" ref="legend" class="legend">
      <p v-if="caption" class="caption">{{ caption }}</p>
      <slot />
    </figcaption>

    <Teleport to="body">
      <dialog v-if="open" ref="dialog" class="shot-dialog" :aria-label="alt" @click="outside" @close="open = false">
        <div class="sheet">
          <button type="button" class="shut" :aria-label="locale === 'zh' ? '关闭' : 'Close'" @click="hide"><Icon name="close" /></button>
          <div class="scroller">
            <div class="picture large" :style="{ width: `max(${Math.min(shot.width, 760)}px, min(${shot.width * 1.25}px, 100%))` }">
              <img :src="src" :alt="alt" :width="shot.width" :height="shot.height" />
              <span v-for="(mark, index) in marks" :key="index" class="mark" :style="mark.frame" aria-hidden="true">
                <span class="pin" :style="mark.pin">{{ index + 1 }}</span>
              </span>
            </div>
          </div>
          <div class="vp-doc"><div class="legend"><slot /></div></div>
        </div>
      </dialog>
    </Teleport>
  </figure>
</template>
