<script lang="ts">
export interface SearchHitItem {
  entity_type: string;
  entity_id: string;
  title: string;
  snippet: string;
  score: number;
  issue_id?: string | null;
  issue_display_id?: string | null;
}

export interface SnippetSegment {
  text: string;
  marked: boolean;
}

export function parseSnippetSegments(value: string): SnippetSegment[] {
  const text = String(value ?? "");
  if (!text) {
    return [];
  }
  if (!text.includes("[") || !text.includes("]")) {
    return [{ text, marked: false }];
  }
  const segments: SnippetSegment[] = [];
  let cursor = 0;
  let inMarker = false;
  let markerStart = -1;
  for (let index = 0; index < text.length; index += 1) {
    const ch = text[index];
    if (ch === "[") {
      if (inMarker) {
        return [{ text, marked: false }];
      }
      if (cursor < index) {
        segments.push({ text: text.slice(cursor, index), marked: false });
      }
      inMarker = true;
      markerStart = index;
      cursor = index + 1;
      continue;
    }
    if (ch === "]") {
      if (!inMarker) {
        return [{ text, marked: false }];
      }
      const markerText = text.slice(markerStart + 1, index);
      if (markerText.length === 0) {
        return [{ text, marked: false }];
      }
      segments.push({ text: markerText, marked: true });
      inMarker = false;
      markerStart = -1;
      cursor = index + 1;
    }
  }
  if (inMarker) {
    return [{ text, marked: false }];
  }
  if (cursor < text.length) {
    segments.push({ text: text.slice(cursor), marked: false });
  }
  return segments;
}

export function formatEntityType(entityType: string): string {
  const normalized = entityType.trim();
  if (!normalized) {
    return "item";
  }
  return normalized.replaceAll("_", " ");
}
</script>

<script setup lang="ts">
import { computed } from "vue";
import IssueLink from "./IssueLink.vue";

const props = defineProps<{
  hit: SearchHitItem;
}>();

const emit = defineEmits<{
  (event: "navigate-issue", target: string): void;
}>();

const segments = computed(() => parseSnippetSegments(props.hit.snippet));
const entityLabel = computed(() => formatEntityType(props.hit.entity_type));
const ownerTarget = computed(() => {
  const display = typeof props.hit.issue_display_id === "string" ? props.hit.issue_display_id.trim() : "";
  if (display) return display;
  const id = typeof props.hit.issue_id === "string" ? props.hit.issue_id.trim() : "";
  return id || "";
});

function handleOwnerClick(event: MouseEvent) {
  if (!ownerTarget.value) {
    return;
  }
  const anchor = (event.target as Element | null)?.closest?.("a");
  if (anchor) {
    emit("navigate-issue", ownerTarget.value);
  }
}
</script>

<template>
  <li class="search-hit" data-board-search-result>
    <div class="search-hit-header">
      <strong class="search-hit-title">{{ hit.title || hit.entity_id }}</strong>
      <span class="search-hit-meta">
        <span class="search-hit-type">{{ entityLabel }}</span>
        <span aria-hidden="true"> · </span>
        <code class="search-hit-id">{{ hit.entity_id }}</code>
      </span>
    </div>
    <div class="search-hit-owner" @click="handleOwnerClick">
      <IssueLink
        :display-id="hit.issue_display_id"
        :id="hit.issue_id"
        text="No owning issue"
      />
    </div>
    <p v-if="segments.length" class="search-hit-snippet">
      <template v-for="(seg, idx) in segments" :key="idx">
        <mark v-if="seg.marked">{{ seg.text }}</mark>
        <template v-else>{{ seg.text }}</template>
      </template>
    </p>
  </li>
</template>

<style scoped>
.search-hit {
  padding: var(--s3) var(--s4);
  border-top: 1px solid var(--line);
  list-style: none;
  overflow-wrap: anywhere;
}
.search-hit:first-child {
  border-top: 0;
}
.search-hit-header {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s1) var(--s3);
}
.search-hit-title {
  font-weight: 600;
  color: var(--ink);
}
.search-hit-meta {
  font: var(--small);
  color: var(--muted);
}
.search-hit-type {
  text-transform: capitalize;
}
.search-hit-id {
  font: var(--code);
  color: var(--muted);
  word-break: break-all;
}
.search-hit-owner {
  margin-top: var(--s1);
  font: var(--small);
  color: var(--muted);
}
.search-hit-snippet {
  margin: var(--s2) 0 0;
  font: var(--body);
  color: var(--ink);
  overflow-wrap: anywhere;
}
.search-hit-snippet mark {
  background: color-mix(in srgb, var(--focus) 22%, transparent);
  color: var(--ink);
  padding: 0 2px;
  border-radius: 3px;
}
</style>
