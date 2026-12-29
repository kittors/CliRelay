<script setup lang="ts">
import { computed } from "vue";
import { useData, withBase } from "vitepress";
import { DIAGRAMS } from "../diagrams";
import Icon from "./Icon.vue";

/** 示意图：一格一格从左到右，窄屏改成从上到下。内容在 diagrams.ts，中英文放在一起，改一处记得改两处。 */
const props = defineProps<{ name: string }>();
const { lang } = useData();
const diagram = computed(() => {
  const found = DIAGRAMS[props.name];
  if (!found) throw new Error(`没有「${props.name}」这张示意图`);
  return found[lang.value.startsWith("en") ? "en" : "zh"];
});
</script>

<template>
  <figure class="flow" role="group" :aria-label="diagram.label">
    <div v-for="(lane, row) in diagram.lanes" :key="row" class="lane">
      <template v-for="(stage, column) in lane" :key="column">
        <div v-if="column > 0" class="link" aria-hidden="true">
          <span v-if="diagram.links?.[column - 1]">{{ diagram.links[column - 1] }}</span>
          <Icon name="arrow" />
        </div>
        <div class="stage">
          <div v-for="node in stage" :key="node.title" class="node" :class="node.tone">
            <img v-if="node.icon === 'logo'" class="logo" :src="withBase('/logo.svg')" alt="" width="28" height="28" />
            <Icon v-else-if="node.icon" :name="node.icon" />
            <div class="words">
              <strong>{{ node.title }}</strong>
              <span v-if="node.text">{{ node.text }}</span>
              <code v-if="node.code">{{ node.code }}</code>
            </div>
          </div>
        </div>
      </template>
    </div>
    <figcaption v-if="diagram.caption">{{ diagram.caption }}</figcaption>
  </figure>
</template>
