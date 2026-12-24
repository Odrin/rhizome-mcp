<script setup lang="ts">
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
  "open",
  "ready",
  "running",
  "blocked",
  "review",
  "done",
  "cancelled",
  "edge",
];
const spaces = ["s1", "s2", "s3", "s4", "s5", "s6", "s8"];
</script>
<template>
  <div class="rhizome-board">
    <div class="board-panel board-panel-body">
      <h2>Semantic colors</h2>
      <div class="swatches">
        <div v-for="color in colors" :key="color">
          <div class="swatch" :style="{ background: `var(--${color})` }"></div>
          {{ color }}
        </div>
      </div>
      <h2>Text sizes</h2>
      <p class="title">Title</p>
      <p class="heading">Heading</p>
      <p class="body">Body</p>
      <p class="small">Small</p>
      <p class="code">Code</p>
      <h2>Spacing</h2>
      <div class="spacing">
        <div v-for="space in spaces" :key="space">
          <span :style="{ height: `var(--${space})` }"></span>{{ space }}
        </div>
      </div>
      <h2>Radii</h2>
      <div class="radii"><span>Control</span><span>Card</span></div>
    </div>
  </div>
</template>
<style scoped>
.swatches {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(95px, 1fr));
  gap: 12px;
}
.swatch {
  height: 62px;
  border: 1px solid var(--line);
  border-radius: var(--control);
}
.title {
  font: var(--title);
}
.heading {
  font: var(--heading);
}
.body {
  font: var(--body);
}
.small {
  font: var(--small);
}
.code {
  font: var(--code);
}
.spacing,
.radii {
  display: flex;
  align-items: end;
  gap: 16px;
  flex-wrap: wrap;
}
.spacing span {
  display: block;
  width: 20px;
  background: var(--accent);
}
.radii span {
  padding: 12px;
  background: var(--subtle);
  border: 1px solid var(--line);
  border-radius: var(--control);
}
.radii span + span {
  border-radius: var(--card);
}
</style>
