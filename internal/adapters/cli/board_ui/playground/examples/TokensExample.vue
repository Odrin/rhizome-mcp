<script setup lang="ts">
import StatusLabel from "../../src/components/StatusLabel.vue";
defineProps<{ variant: string }>();
const colors = [
  "canvas",
  "panel",
  "subtle",
  "line",
  "ink",
  "muted",
  "accent",
  "focus",
];
const states = [
  "open",
  "ready",
  "in_progress",
  "blocked",
  "review",
  "done",
  "cancelled",
];
const spaces = [4, 8, 12, 16, 20, 24, 32];
</script>
<template>
  <div class="rhizome-board sheet">
    <h1>Design system</h1>
    <section class="board-panel">
      <h2>Surfaces &amp; text</h2>
      <div class="swatches">
        <div v-for="color in colors" :key="color">
          <div class="swatch" :style="{ background: `var(--${color})` }"></div>
          <code>--{{ color }}</code>
        </div>
      </div>
    </section>
    <section class="board-panel">
      <h2>Issue states</h2>
      <div class="states">
        <StatusLabel v-for="state in states" :key="state" :status="state" />
      </div>
    </section>
    <div class="board-columns">
      <section class="board-panel">
        <h2>Typography</h2>
        <div class="type-row title">Status board <code>28/36</code></div>
        <div class="type-row heading">Active attempts <code>16/22</code></div>
        <div class="type-row">
          Add payment provider abstraction <code>14/21</code>
        </div>
        <div class="type-row small">Updated 10:24 UTC <code>12/18</code></div>
        <div class="type-row"><code>ISSUE-2</code><code>12/18 mono</code></div>
      </section>
      <div class="stack">
        <section class="board-panel">
          <h2>Spacing · px</h2>
          <div class="spacing">
            <div v-for="space in spaces" :key="space">
              <span :style="{ height: `${space}px` }"></span
              ><code>{{ space }}</code>
            </div>
          </div>
        </section>
        <section class="board-panel">
          <h2>Components</h2>
          <div class="components">
            <a href="/#graph">Open graph →</a><span class="tag">Manual</span
            ><span class="connection">Live</span>
          </div>
        </section>
      </div>
    </div>
  </div>
</template>
<style scoped>
.sheet {
  display: grid;
  gap: var(--s4);
  min-height: 0;
}
.sheet h1 {
  font: var(--title);
  margin: 0 0 var(--s1);
}
.swatches {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(95px, 1fr));
  gap: var(--s5);
  padding: var(--s5);
  border-top: 1px solid var(--line);
}
.swatch {
  height: 62px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  margin-bottom: var(--s2);
}
code {
  font: var(--code);
  color: var(--muted);
}
.states,
.spacing,
.components {
  display: flex;
  justify-content: center;
  flex-wrap: wrap;
  gap: var(--s5);
  padding: var(--s5);
  border-top: 1px solid var(--line);
}
.stack {
  display: grid;
  gap: var(--s4);
}
.type-row {
  display: flex;
  justify-content: space-between;
  padding: var(--s3) var(--s5);
  border-top: 1px solid var(--line);
}
.title {
  font: var(--title);
}
.heading {
  font: var(--heading);
}
.small {
  font: var(--small);
  color: var(--muted);
}
.spacing {
  align-items: end;
  justify-content: space-between;
}
.spacing span {
  display: block;
  width: 20px;
  background: var(--accent);
  margin-bottom: var(--s2);
}
.components a {
  padding: var(--s2);
  border: 1px solid var(--line);
  border-radius: var(--control);
}
.tag {
  color: var(--blocked);
  background: color-mix(in srgb, var(--blocked) 10%, transparent);
  padding: var(--s1) var(--s2);
}
</style>
