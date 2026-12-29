<script setup lang="ts">
import { computed } from "vue";
import type { PositionedNode } from "../graph/layout";

const props = withDefaults(
  defineProps<{
    node: PositionedNode;
    mode?: "full" | "preview";
    selected: boolean;
    focused?: boolean;
    hovered?: boolean;
    connected?: boolean;
    dimmed?: boolean;
    dragging?: boolean;
  }>(),
  {
    mode: "full",
    focused: false,
    hovered: false,
    connected: false,
    dimmed: false,
    dragging: false,
  },
);

const emit = defineEmits<{
  (event: "focus-node", node: PositionedNode): void;
  (event: "hover-node", node: PositionedNode): void;
  (event: "hover-leave", node: PositionedNode): void;
  (event: "select-node", node: PositionedNode): void;
  (
    event: "pointerdown-node",
    payload: { node: PositionedNode; event: PointerEvent },
  ): void;
}>();

const label = computed(() => props.node.displayId || props.node.id);
const href = computed(() => `/issues/${encodeURIComponent(label.value)}`);
const truncatedTitle = computed(() => {
  const chars = Array.from(props.node.title.trim());
  if (chars.length <= 24) return chars.join("");
  return `${chars.slice(0, 23).join("")}…`;
});

const typeBadge = computed(() => {
  const raw = props.node.type?.trim().toLowerCase() ?? "";
  return raw || null;
});

const priorityBadge = computed(() => {
  const raw = props.node.priority?.trim().toLowerCase() ?? "";
  return raw || null;
});

function badgeWidth(text: string): number {
  return Math.max(28, Math.round(text.length * 5.8 + 10));
}

const typeBadgeWidth = computed(() =>
  typeBadge.value ? badgeWidth(typeBadge.value) : 0,
);
const priorityBadgeX = computed(() =>
  props.node.x + 12 + (typeBadge.value ? typeBadgeWidth.value + 5 : 0),
);
const priorityBadgeWidth = computed(() =>
  priorityBadge.value ? badgeWidth(priorityBadge.value) : 0,
);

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

const priorityClass = computed(() => {
  switch (priorityBadge.value) {
    case "critical":
      return "prio-critical";
    case "high":
      return "prio-high";
    case "medium":
      return "prio-medium";
    default:
      return "prio-low";
  }
});

const ariaLabel = computed(() => {
  const parts = [`${label.value}: ${props.node.title}`];
  if (typeBadge.value) parts.push(typeBadge.value);
  if (priorityBadge.value) parts.push(`${priorityBadge.value} priority`);
  parts.push(props.node.effectiveStatus);
  return parts.join(", ");
});

const hasBadges = computed(() => Boolean(typeBadge.value || priorityBadge.value));

function onClick(event: MouseEvent): void {
  if (props.mode === "preview") {
    emit("focus-node", props.node);
    return;
  }
  if (
    event.button === 0 &&
    !event.metaKey &&
    !event.ctrlKey &&
    !event.shiftKey &&
    !event.altKey
  ) {
    event.preventDefault();
    emit("select-node", props.node);
  }
}

function onDblClick(event: MouseEvent): void {
  if (props.mode !== "full") return;
  if (event.metaKey || event.ctrlKey || event.shiftKey || event.altKey) return;
  if (typeof window !== "undefined") {
    window.location.assign(href.value);
  }
}

function onPointerDown(event: PointerEvent): void {
  if (props.mode !== "full" || event.button !== 0) return;
  if (event.metaKey || event.ctrlKey || event.altKey) return;
  event.stopPropagation();
  emit("pointerdown-node", { node: props.node, event });
}
</script>

<template>
  <g
    class="graph-node-group"
    :class="[
      statusClass,
      {
        draggable: mode === 'full',
        dragging,
        selected,
        focused,
        hovered,
        connected,
        dimmed,
      },
    ]"
    :data-node-id="node.id"
    :data-node-type="typeBadge ?? undefined"
    :data-node-priority="priorityBadge ?? undefined"
    :data-hovered="hovered ? 'true' : undefined"
    :data-dragging="dragging ? 'true' : undefined"
    :data-focus-state="
      focused
        ? 'focused'
        : connected
          ? 'connected'
          : dimmed
            ? 'dimmed'
            : undefined
    "
  >
    <a
      class="graph-node-row"
      :href="href"
      :aria-label="ariaLabel"
      @focus="emit('focus-node', node)"
      @mouseenter="emit('hover-node', node)"
      @mouseleave="emit('hover-leave', node)"
      @pointerdown="onPointerDown"
      @dragstart.prevent
      @click="onClick"
      @dblclick="onDblClick"
      @keydown.space.prevent="emit('select-node', node)"
    >
      <title>{{ label }} — {{ node.title }}</title>
      <rect
        :x="node.x"
        :y="node.y"
        :width="node.width"
        :height="node.height"
        rx="9"
        class="node-box"
        :stroke-width="selected || focused ? 2.5 : 1.25"
      />
      <g
        :transform="`translate(${node.x + 9}, ${hasBadges ? node.y + 8 : node.y + 12})`"
        class="node-icon"
      >
        <template v-if="statusClass === 'review'">
          <path d="M1 8s2-5 7-5 7 5 7 5-2 5-7 5S1 8 1 8Z" />
          <circle cx="8" cy="8" r="2" />
        </template>
        <template v-else>
          <circle
            cx="8"
            cy="8"
            r="6"
            :stroke-dasharray="statusClass === 'open' ? '2 3' : undefined"
          />
          <circle
            v-if="statusClass === 'ready'"
            cx="8"
            cy="8"
            r="2"
            fill="currentColor"
            stroke="none"
          />
          <path v-if="statusClass === 'blocked'" d="M4 12 12 4" />
          <path v-if="statusClass === 'done'" d="m5 8 2 2 4-4" />
          <path v-if="statusClass === 'running'" d="M8 3v10" />
          <path v-if="statusClass === 'cancelled'" d="m5 5 6 6m0-6-6 6" />
        </template>
      </g>
      <text
        :x="node.x + 29"
        :y="hasBadges ? node.y + 20 : node.y + 24"
        class="node-id"
        font-size="12"
        font-weight="600"
      >
        {{ label }}
      </text>
      <text
        :x="node.x + 12"
        :y="hasBadges ? node.y + 37 : node.y + 42"
        class="node-title"
        font-size="12"
      >
        {{ truncatedTitle }}
      </text>
      <g v-if="hasBadges" class="node-badges" aria-hidden="true">
        <g v-if="typeBadge" class="node-badge node-badge-type">
          <rect
            :x="node.x + 12"
            :y="node.y + 45"
            :width="typeBadgeWidth"
            height="15"
            rx="4"
            class="badge-bg"
          />
          <text
            :x="node.x + 12 + typeBadgeWidth / 2"
            :y="node.y + 55.5"
            text-anchor="middle"
            font-size="10"
            class="badge-text"
          >
            {{ typeBadge }}
          </text>
        </g>
        <g
          v-if="priorityBadge"
          class="node-badge node-badge-priority"
          :class="priorityClass"
        >
          <rect
            :x="priorityBadgeX"
            :y="node.y + 45"
            :width="priorityBadgeWidth"
            height="15"
            rx="4"
            class="badge-bg"
          />
          <text
            :x="priorityBadgeX + priorityBadgeWidth / 2"
            :y="node.y + 55.5"
            text-anchor="middle"
            font-size="10"
            class="badge-text"
          >
            {{ priorityBadge }}
          </text>
        </g>
      </g>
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
.graph-node-group.draggable .graph-node-row {
  cursor: grab;
  touch-action: none;
  user-select: none;
  -webkit-user-select: none;
}
.graph-node-group.dragging .graph-node-row {
  cursor: grabbing;
}
.graph-node-group.dragging .node-box {
  stroke: var(--accent);
  stroke-width: 2.5;
  filter: drop-shadow(
    0 4px 10px color-mix(in srgb, var(--ink) 18%, transparent)
  );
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
.graph-node-group.dimmed {
  opacity: 0.28;
}
.graph-node-group.hovered:not(.focused):not(.selected) .node-box {
  stroke: var(--accent);
  stroke-width: 2;
}
.graph-node-group.connected .node-box {
  stroke: var(--accent);
  stroke-width: 2;
}
.graph-node-group.selected .node-box,
.graph-node-group.focused .node-box,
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
.badge-bg {
  fill: var(--subtle);
  stroke: var(--line);
  stroke-width: 1;
}
.badge-text {
  fill: var(--muted);
  font-family: var(--sans);
  font-weight: 500;
}
.node-badge-priority.prio-critical .badge-bg {
  stroke: color-mix(in srgb, var(--blocked) 45%, var(--line));
}
.node-badge-priority.prio-critical .badge-text {
  fill: var(--blocked);
}
.node-badge-priority.prio-high .badge-bg {
  stroke: color-mix(in srgb, var(--running) 45%, var(--line));
}
.node-badge-priority.prio-high .badge-text {
  fill: var(--running);
}
.node-badge-priority.prio-medium .badge-bg {
  stroke: color-mix(in srgb, var(--ready) 40%, var(--line));
}
.node-badge-priority.prio-medium .badge-text {
  fill: var(--ready);
}
</style>
