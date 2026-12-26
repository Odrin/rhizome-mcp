<script setup lang="ts">
import { computed } from "vue";
import GraphCanvas from "../../src/components/GraphCanvas.vue";
import SectionPanel from "../../src/components/SectionPanel.vue";
import { graphFixture } from "../fixtures/graph";

const props = defineProps<{ variant: string }>();
const graph = computed(() => graphFixture(props.variant));
const mode = computed(() => (props.variant === "preview" ? "preview" : "full"));
</script>

<template>
  <SectionPanel :title="`Graph · ${variant}`" :count="graph.nodes.length">
    <GraphCanvas
      :graph="graph"
      :mode="mode"
      :show-legend="mode === 'full'"
      :show-mermaid="mode === 'full'"
    />
  </SectionPanel>
</template>
