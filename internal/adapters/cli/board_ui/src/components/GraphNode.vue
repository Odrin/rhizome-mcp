<script setup lang="ts">
import { computed } from "vue";
import type { PositionedNode } from "../graph/layout";

const props = defineProps<{
  node: PositionedNode;
  selected: boolean;
}>();

const emit = defineEmits<{
  (event: "focus-node", node: PositionedNode): void;
}>();

const label = computed(() => props.node.displayId || props.node.id);
const href = computed(() => `/issues/${encodeURIComponent(label.value)}`);
const truncatedTitle = computed(() => {
  const chars = Array.from(props.node.title.trim());
  if (chars.length <= 24) return chars.join("");
  return `${chars.slice(0, 23).join("")}…`;
});

const statusClass = computed(() => {
  switch (props.node.effectiveStatus) {
    case "done":
      return "done";
    case "cancelled":
      return "cancelled";
    case "blocked":
      return "blocked";
    case "in_progress":
      return "running";
    case "review":
      return "review";
    case "ready":
      return "ready";
    default:
      return "open";
  }
});
</script>

<template>
  <g class="graph-node-group" :class="[statusClass, { selected }]" :data-node-id="node.id">
    <a
      class="graph-node-row"
      :href="href"
      :aria-label="`${label}: ${node.title}`"
      @focus="emit('focus-node', node)"
      @mouseenter="emit('focus-node', node)"
      @click="emit('focus-node', node)"
    >
      <title>{{ label }} — {{ node.title }}</title>
      <rect
        :x="node.x"
        :y="node.y"
        :width="node.width"
        :height="node.height"
        rx="8"
        class="node-box"
        :stroke-width="selected ? 2.5 : 1.25"
      />
      <text
        :x="node.x + 12"
        :y="node.y + 24"
        class="node-id"
        font-size="12"
        font-weight="600"
      >
        {{ label }}
      </text>
      <text
        :x="node.x + 12"
        :y="node.y + 42"
        class="node-title"
        font-size="12"
      >
        {{ truncatedTitle }}
      </text>
      <text
        :x="node.x + 12"
        :y="node.y + 57"
        class="node-status"
        font-size="10"
      >
        {{ node.effectiveStatus.replaceAll("_", " ") }}
      </text>
    </a>
  </g>
</template>

<style scoped>
.graph-node-row {
  cursor: pointer;
  outline: none;
}
.node-box {
  fill: var(--panel);
  stroke: var(--line);
}
.graph-node-group.ready .node-box {
  stroke: var(--ready);
}
.graph-node-group.running .node-box {
  stroke: var(--running);
}
.graph-node-group.blocked .node-box {
  stroke: var(--blocked);
}
.graph-node-group.review .node-box {
  stroke: var(--review);
}
.graph-node-group.done .node-box {
  stroke: var(--done);
}
.graph-node-group.selected .node-box,
.graph-node-row:focus-visible .node-box {
  stroke: var(--focus);
  stroke-width: 2.5;
}
.node-id {
  fill: var(--accent);
  font-family: var(--mono);
}
.node-title {
  fill: var(--ink);
  font-family: var(--sans);
}
.node-status {
  fill: var(--muted);
  font-family: var(--sans);
  text-transform: capitalize;
}
</style>
