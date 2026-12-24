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
  <g
    class="graph-node-group"
    :class="[statusClass, { selected }]"
    :data-node-id="node.id"
  >
    <a
      class="graph-node-row"
      :href="href"
      :aria-label="`${label}: ${node.title}, ${node.effectiveStatus}`"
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
        rx="9"
        class="node-box"
        :stroke-width="selected ? 2.5 : 1.25"
      />
      <g
        :transform="`translate(${node.x + 9}, ${node.y + 12})`"
        class="node-icon"
        ><template v-if="statusClass === 'review'"
          ><path d="M1 8s2-5 7-5 7 5 7 5-2 5-7 5S1 8 1 8Z" /><circle
            cx="8"
            cy="8"
            r="2" /></template
        ><template v-else
          ><circle
            cx="8"
            cy="8"
            r="6"
            :stroke-dasharray="
              statusClass === 'open' ? '2 3' : undefined
            " /><circle
            v-if="statusClass === 'ready'"
            cx="8"
            cy="8"
            r="2"
            fill="currentColor"
            stroke="none" /><path
            v-if="statusClass === 'blocked'"
            d="M4 12 12 4" /><path
            v-if="statusClass === 'done'"
            d="m5 8 2 2 4-4" /><path
            v-if="statusClass === 'running'"
            d="M8 3v10" /><path
            v-if="statusClass === 'cancelled'"
            d="m5 5 6 6m0-6-6 6" /></template
      ></g>
      <text
        :x="node.x + 29"
        :y="node.y + 24"
        class="node-id"
        font-size="12"
        font-weight="600"
      >
        {{ label }}
      </text>
      <text :x="node.x + 12" :y="node.y + 42" class="node-title" font-size="12">
        {{ truncatedTitle }}
      </text>
    </a>
  </g>
</template>

<style scoped>
.rhizome-board .graph-node-group .graph-node-row {
  color: inherit;
}
.graph-node-row {
  cursor: pointer;
  outline: none;
}
.node-box {
  fill: var(--panel);
  stroke: color-mix(in srgb, currentColor 42%, var(--line));
}
.graph-node-group.open {
  color: var(--open);
}
.graph-node-group.ready {
  color: var(--ready);
}
.graph-node-group.running {
  color: var(--running);
}
.graph-node-group.blocked {
  color: var(--blocked);
}
.graph-node-group.review {
  color: var(--review);
}
.graph-node-group.done {
  color: var(--done);
}
.graph-node-group.cancelled {
  color: var(--cancelled);
}
.node-icon {
  fill: none;
  stroke: currentColor;
  stroke-width: 1.8;
  stroke-linecap: round;
  stroke-linejoin: round;
}
.graph-node-group.selected .node-box,
.graph-node-row:focus-visible .node-box {
  stroke: var(--focus);
  stroke-width: 2.5;
}
.node-id {
  fill: currentColor;
  font-family: var(--mono);
}
.node-title {
  fill: var(--ink);
  font-family: var(--sans);
  font-weight: 600;
}
.node-status {
  fill: var(--muted);
  font-family: var(--sans);
  text-transform: capitalize;
}
</style>
