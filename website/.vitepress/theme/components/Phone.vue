<script setup lang="ts">
import { computed } from "vue";
import { useData, withBase } from "vitepress";

/**
 * 手机里的用户门户，装在一台 iPhone 18 Pro 里（冰川蓝）。整台是矢量画的，坐标就是屏幕的点：
 * 机身 71.9×150 毫米折合 434×906 点，屏幕 402×874、圆角 62，按键位置取自 Xcode 的机型资料。
 * 界面图从状态栏下面开始铺，状态栏的底色取界面图最上面一行的颜色，所以看不出接缝。
 */
defineProps<{ alt: string }>();
const { lang } = useData();
const src = computed(() => withBase(`/shots/${lang.value.startsWith("en") ? "en" : "zh"}/portal-phone.webp`));

/** iOS 的连续圆角：比普通圆角更早开始弯，直边和弧之间没有折点。 */
const smooth = (x: number, y: number, w: number, h: number, r: number) => {
  const [a, b, c, d, e, f, g] = [1.528665, 1.08849296, 0.86840694, 0.63149379, 0.07491139, 0.37282383, 0.16905956].map((k) => k * r);
  const [right, bottom] = [x + w, y + h];
  return [
    `M${x + a} ${y}H${right - a}`,
    `C${right - b} ${y} ${right - c} ${y} ${right - d} ${y + e}C${right - f} ${y + g} ${right - g} ${y + f} ${right - e} ${y + d}C${right} ${y + c} ${right} ${y + b} ${right} ${y + a}`,
    `V${bottom - a}`,
    `C${right} ${bottom - b} ${right} ${bottom - c} ${right - e} ${bottom - d}C${right - g} ${bottom - f} ${right - f} ${bottom - g} ${right - d} ${bottom - e}C${right - c} ${bottom} ${right - b} ${bottom} ${right - a} ${bottom}`,
    `H${x + a}`,
    `C${x + b} ${bottom} ${x + c} ${bottom} ${x + d} ${bottom - e}C${x + f} ${bottom - g} ${x + g} ${bottom - f} ${x + e} ${bottom - d}C${x} ${bottom - c} ${x} ${bottom - b} ${x} ${bottom - a}`,
    `V${y + a}`,
    `C${x} ${y + b} ${x} ${y + c} ${x + e} ${y + d}C${x + g} ${y + f} ${x + f} ${y + g} ${x + d} ${y + e}C${x + c} ${y} ${x + b} ${y} ${x + a} ${y}Z`,
  ].join("");
};
const body = smooth(3, 0, 434, 906, 78);
const edge = smooth(4.5, 1.5, 431, 903, 76.5);
const bezel = smooth(8.5, 5.5, 423, 895, 72.5);
const screen = smooth(19, 16, 402, 874, 62);
</script>

<template>
  <svg class="iphone" viewBox="0 0 440 906" role="img" :aria-label="alt">
    <defs>
      <linearGradient id="iphone-frame" x1="0" y1="0" x2="1" y2="1">
        <stop offset="0" stop-color="#eef5fa" />
        <stop offset="0.22" stop-color="#b4c9d9" />
        <stop offset="0.5" stop-color="#d9e6ef" />
        <stop offset="0.78" stop-color="#9fb7ca" />
        <stop offset="1" stop-color="#dfeaf2" />
      </linearGradient>
      <linearGradient id="iphone-edge" x1="1" y1="0" x2="0" y2="1">
        <stop offset="0" stop-color="#c3d5e2" />
        <stop offset="0.5" stop-color="#8fa9bd" />
        <stop offset="1" stop-color="#cbdbe6" />
      </linearGradient>
      <linearGradient id="iphone-key" x1="0" y1="0" x2="0" y2="1">
        <stop offset="0" stop-color="#4f687c" />
        <stop offset="0.12" stop-color="#94aec1" />
        <stop offset="0.88" stop-color="#829db1" />
        <stop offset="1" stop-color="#4f687c" />
      </linearGradient>
      <radialGradient id="iphone-lens" cx="0.4" cy="0.35" r="0.7">
        <stop offset="0" stop-color="#2b3f66" />
        <stop offset="0.55" stop-color="#0d1526" />
        <stop offset="1" stop-color="#05080f" />
      </radialGradient>
      <clipPath id="iphone-screen"><path :d="screen" /></clipPath>
    </defs>

    <!-- 左边：操作按钮、音量加、音量减；右边：侧边按钮 -->
    <g fill="url(#iphone-key)">
      <rect x="0" y="160" width="6" height="34" rx="1.8" />
      <rect x="0" y="221" width="6" height="64" rx="1.8" />
      <rect x="0" y="300" width="6" height="64" rx="1.8" />
      <rect x="434" y="262" width="6" height="101" rx="1.8" />
    </g>

    <path :d="body" fill="url(#iphone-frame)" />
    <path :d="edge" fill="url(#iphone-edge)" />
    <path :d="bezel" fill="#04060a" />

    <g clip-path="url(#iphone-screen)">
      <rect class="sky" x="19" y="16" width="402" height="874" />
      <image :href="src" x="19" y="78" width="402" height="812" preserveAspectRatio="xMidYMin slice" />
    </g>

    <!-- 状态栏：示例数据的时间定在 11:20，界面里写的也是这个点 -->
    <g class="status">
      <text x="96" y="54.5" text-anchor="middle">11:20</text>
      <g transform="translate(304 41.5)">
        <rect x="0" y="8" width="3.4" height="4.6" rx="1.1" />
        <rect x="5.1" y="5.6" width="3.4" height="7" rx="1.1" />
        <rect x="10.2" y="2.9" width="3.4" height="9.7" rx="1.1" />
        <rect x="15.3" y="0" width="3.4" height="12.6" rx="1.1" />
        <g transform="translate(25.5 0)" fill="none" stroke="currentColor" stroke-width="2.5" stroke-linecap="round">
          <path d="M1.4 4.3a10.2 10.2 0 0 1 14.2 0M4.4 7.6a5.9 5.9 0 0 1 8.2 0" />
          <circle cx="8.5" cy="11" r="1.7" fill="currentColor" stroke="none" />
        </g>
        <rect x="49" y="0.1" width="24.6" height="12.4" rx="4" fill="none" stroke="currentColor" stroke-opacity="0.4" />
        <rect x="51" y="2.1" width="20.6" height="8.4" rx="2.3" />
        <path d="M75.2 4.3c1 .3 1.6 1.1 1.6 2s-.6 1.7-1.6 2Z" fill-opacity="0.45" />
      </g>
    </g>

    <!-- 灵动岛：比 17 Pro 窄约四分之一，镜头在右边 -->
    <rect x="172.5" y="30" width="95" height="37" rx="18.5" fill="#000" />
    <circle cx="249" cy="48.5" r="6.2" fill="url(#iphone-lens)" />
  </svg>
</template>
