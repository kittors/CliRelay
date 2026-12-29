import { h } from "vue";
import type { Theme } from "vitepress";
import DefaultTheme from "vitepress/theme";
import Address from "./components/Address.vue";
import Flow from "./components/Flow.vue";
import HomeDoors from "./components/HomeDoors.vue";
import HomeHero from "./components/HomeHero.vue";
import Icon from "./components/Icon.vue";
import Phone from "./components/Phone.vue";
import Shot from "./components/Shot.vue";
import "./custom.css";

export default {
  extends: DefaultTheme,
  Layout: () => h(DefaultTheme.Layout, null, { "home-hero-image": () => h(HomeHero) }),
  enhanceApp({ app }) {
    app
      .component("Address", Address)
      .component("Flow", Flow)
      .component("HomeDoors", HomeDoors)
      .component("Icon", Icon)
      .component("Phone", Phone)
      .component("Shot", Shot);
  },
} satisfies Theme;
