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

const props = defineProps<{
  hit: SearchHitItem;
}>();

const emit = defineEmits<{
  (event: "navigate-issue", target: string): void;
}>();

const segments = computed(() => parseSnippetSegments(props.hit.snippet));
const entityLabel = computed(() => formatEntityType(props.hit.entity_type));
const ownerTarget = computed(() => {
  const display =
    typeof props.hit.issue_display_id === "string"
      ? props.hit.issue_display_id.trim()
      : "";
  if (display) return display;
  const id =
    typeof props.hit.issue_id === "string" ? props.hit.issue_id.trim() : "";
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
    <svg class="icon hit-icon" viewBox="0 0 24 24" aria-hidden="true">
      <template v-if="hit.entity_type === 'issue'">
        <circle cx="12" cy="12" r="9" />
        <path d="M12 5v14" />
      </template>
      <template v-else-if="hit.entity_type === 'decision'">
        <path d="m12 2 10 10-10 10L2 12z" />
        <path d="m8 12 3 3 5-6" />
      </template>
      <template v-else-if="hit.entity_type === 'review'">
        <path d="M2 12s3-7 10-7 10 7 10 7-3 7-10 7S2 12 2 12Z" />
        <circle cx="12" cy="12" r="3" />
      </template>
      <template v-else-if="hit.entity_type === 'comment'">
        <path d="M4 3h16v14H9l-5 4z" />
      </template>
      <template v-else>
        <path d="M5 2h10l4 4v16H5z" />
        <path d="M9 11h6m-6 4h6" />
      </template>
    </svg>
    <div class="hit-content">
      <div class="search-hit-meta">
        <span class="search-hit-type">{{ entityLabel }}</span
        ><template v-if="ownerTarget">
          · {{ hit.issue_display_id || "Issue" }}</template
        >
      </div>
      <strong class="search-hit-title">{{ hit.title || entityLabel }}</strong>
      <p v-if="segments.length" class="search-hit-snippet">
        <template v-for="(seg, idx) in segments" :key="idx"
          ><mark v-if="seg.marked">{{ seg.text }}</mark
          ><template v-else>{{ seg.text }}</template></template
        >
      </p>
      <details class="hit-details">
        <summary aria-label="Record details">Details</summary>
        <code class="hit-record-id">{{ hit.entity_id }}</code>
        <span v-if="!ownerTarget"> · No owning issue</span>
      </details>
    </div>
    <div v-if="ownerTarget" class="search-hit-owner" @click="handleOwnerClick">
      <a
        :href="`/issues/${encodeURIComponent(ownerTarget)}`"
        :aria-label="`View ${ownerTarget}`"
        >→</a
      >
    </div>
  </li>
</template>

<style scoped>
.search-hit {
  padding: var(--s3) var(--s4);
  border-top: 1px solid var(--line);
  list-style: none;
  overflow-wrap: anywhere;
  display: grid;
  grid-template-columns: auto minmax(0, 1fr) auto;
  gap: var(--s3);
  align-items: start;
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
.hit-icon {
  color: var(--accent);
}
.search-hit-title {
  display: block;
  font-size: 15px;
  margin-top: var(--s1);
}
.hit-details {
  margin-top: var(--s2);
  font: var(--small);
  color: var(--muted);
}
.hit-details summary {
  display: inline-block;
  cursor: pointer;
  color: var(--muted);
  font: var(--small);
}
.hit-details summary:hover {
  color: var(--accent);
}
.hit-record-id {
  display: block;
  margin-top: var(--s1);
  font: var(--code);
  color: var(--muted);
  word-break: break-all;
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
  background: color-mix(in srgb, var(--accent) 12%, transparent);
  color: var(--accent);
  padding: 0 2px;
  border-radius: 3px;
}
</style>
