<script setup lang="ts">
import { computed, ref, useId, watch } from "vue";
import {
  currentBoardRelativePath,
  normalizeSafeBoardPath,
  useSavedViews,
} from "../composables/useSavedViews";
import CopyButton from "./CopyButton.vue";
import EmptyState from "./EmptyState.vue";

const props = defineProps<{
  projectId?: string;
}>();

const emit = defineEmits<{
  (event: "close"): void;
}>();

const nameInputId = useId();
const restoreInputId = useId();
const renameInputId = useId();

const saved = useSavedViews(() => props.projectId);
const draftName = ref("");
const restoreDraft = ref("");
const errorMessage = ref<string | null>(null);
const renamingId = ref<string | null>(null);
const renameDraft = ref("");

const currentPath = computed(() => currentBoardRelativePath() ?? "/");

watch(
  () => props.projectId,
  () => {
    saved.reload();
  },
);

function navigateToSafePath(rawPath: string): void {
  const safePath = normalizeSafeBoardPath(rawPath);
  if (!safePath) {
    errorMessage.value =
      "Unsafe or unsupported path. Only /, /search, /#graph, and /#issues relative routes are allowed.";
    return;
  }
  errorMessage.value = null;
  if (safePath.startsWith("/#") && window.location.pathname === "/") {
    window.location.hash = safePath.slice(1);
    return;
  }
  window.location.assign(safePath);
}

function handleSave(): void {
  errorMessage.value = null;
  const path = currentBoardRelativePath();
  if (!path) {
    errorMessage.value = "Current route cannot be saved as a portable view.";
    return;
  }
  const result = saved.saveView(draftName.value, path);
  if (!result.ok) {
    errorMessage.value = result.error;
    return;
  }
  draftName.value = "";
}

function handleRestore(): void {
  navigateToSafePath(restoreDraft.value);
}

function startRename(id: string, currentName: string): void {
  errorMessage.value = null;
  renamingId.value = id;
  renameDraft.value = currentName;
}

function cancelRename(): void {
  renamingId.value = null;
  renameDraft.value = "";
}

function commitRename(id: string): void {
  errorMessage.value = null;
  const result = saved.renameView(id, renameDraft.value);
  if (!result.ok) {
    errorMessage.value = result.error;
    return;
  }
  cancelRename();
}

function handleDelete(id: string): void {
  errorMessage.value = null;
  if (renamingId.value === id) cancelRename();
  saved.deleteView(id);
}
</script>

<template>
  <section
    class="board-panel saved-views"
    aria-label="Saved views"
    data-saved-views
  >
    <div class="saved-header">
      <div>
        <h2>
          Saved views
          <small v-if="saved.views.value.length">{{
            saved.views.value.length
          }}</small>
        </h2>
        <p class="saved-scope">
          <template v-if="saved.effectiveProjectId.value">
            Opt-in local views for this project. Nothing is saved automatically.
          </template>
          <template v-else>
            Tab-local scope (project ID unknown on this entry route).
          </template>
        </p>
      </div>
      <button
        type="button"
        class="saved-btn secondary"
        aria-label="Close saved views"
        @click="emit('close')"
      >
        Close
      </button>
    </div>

    <div class="board-panel-body saved-body">
      <p
        v-if="!saved.storageAvailable.value"
        class="saved-warning"
        role="status"
        data-saved-views-storage-warning
      >
        Browser storage is unavailable; saved views are kept only for this tab.
      </p>

      <p
        v-if="errorMessage"
        class="saved-error"
        role="alert"
        data-saved-views-error
      >
        {{ errorMessage }}
      </p>

      <form class="saved-form" @submit.prevent="handleSave">
        <div class="saved-field">
          <label :for="nameInputId">View name</label>
          <div class="saved-input-row">
            <input
              :id="nameInputId"
              v-model="draftName"
              type="text"
              maxlength="80"
              placeholder="e.g. Auth blockers or Archived bugs"
            />
            <button
              type="submit"
              class="saved-btn"
              data-save-view-btn
            >
              Save current view
            </button>
          </div>
          <p class="saved-hint">
            Current portable path: <code class="mono">{{ currentPath }}</code>
          </p>
        </div>
      </form>

      <form class="saved-form" @submit.prevent="handleRestore">
        <div class="saved-field">
          <label :for="restoreInputId">Restore copied path</label>
          <div class="saved-input-row">
            <input
              :id="restoreInputId"
              v-model="restoreDraft"
              type="text"
              placeholder="/search?q=… or /#graph?focus=ISSUE-1"
            />
            <button
              type="submit"
              class="saved-btn secondary"
              data-restore-path-btn
            >
              Open path
            </button>
          </div>
        </div>
      </form>

      <div v-if="!saved.views.value.length" class="saved-empty">
        <EmptyState message="No saved views yet. Save a search, issue filter, or graph focus above." />
      </div>

      <ul v-else class="saved-list" data-saved-views-list>
        <li
          v-for="item in saved.views.value"
          :key="item.id"
          class="saved-row"
          :data-saved-view-name="item.name"
        >
          <template v-if="renamingId === item.id">
            <form
              class="rename-form"
              @submit.prevent="commitRename(item.id)"
            >
              <label class="sr-only" :for="renameInputId">New view name</label>
              <input
                :id="renameInputId"
                v-model="renameDraft"
                type="text"
                maxlength="80"
              />
              <button type="submit" class="saved-btn">Save name</button>
              <button
                type="button"
                class="saved-btn secondary"
                @click="cancelRename"
              >
                Cancel
              </button>
            </form>
          </template>
          <template v-else>
            <div class="saved-row-main">
              <div class="saved-row-head">
                <strong class="saved-name">{{ item.name }}</strong>
                <span class="saved-kind">{{ item.kind }}</span>
              </div>
              <code class="saved-path mono break-all">{{ item.path }}</code>
            </div>
            <div class="saved-row-actions">
              <button
                type="button"
                class="saved-btn"
                @click="navigateToSafePath(item.path)"
              >
                Open
              </button>
              <CopyButton
                :text="item.path"
                label="Copy path"
                :target-key="item.id"
              />
              <button
                type="button"
                class="saved-btn secondary"
                @click="startRename(item.id, item.name)"
              >
                Rename
              </button>
              <button
                type="button"
                class="saved-btn secondary"
                @click="handleDelete(item.id)"
              >
                Delete
              </button>
            </div>
          </template>
        </li>
      </ul>
    </div>
  </section>
</template>

<style scoped>
.saved-views {
  margin-bottom: var(--s5);
}
.saved-header {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: center;
  gap: var(--s2) var(--s4);
  padding: var(--s3) var(--s5);
}
.saved-header h2 {
  margin: 0;
  padding: 0;
}
.saved-scope {
  margin: 2px 0 0;
  font: var(--small);
  color: var(--muted);
}
.saved-body {
  display: grid;
  gap: var(--s3);
}
.saved-form {
  display: grid;
}
.saved-field {
  display: grid;
  gap: var(--s1);
}
.saved-field label {
  font: var(--small);
  font-weight: 500;
  color: var(--ink);
}
.saved-input-row,
.rename-form {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s2);
  align-items: center;
}
.saved-input-row input,
.rename-form input {
  flex: 1 1 200px;
  min-width: 0;
  min-height: 34px;
  padding: 4px 10px;
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--panel);
  color: var(--ink);
  font: var(--small);
}
.saved-hint {
  margin: 0;
  font: var(--small);
  color: var(--muted);
  overflow-wrap: anywhere;
}
.saved-warning,
.saved-error {
  margin: 0;
  padding: var(--s2) var(--s3);
  border-radius: var(--control);
  font: var(--small);
  color: var(--ink);
}
.saved-warning {
  border: 1px solid var(--running);
  background: color-mix(in srgb, var(--running) 10%, var(--panel));
}
.saved-error {
  border: 1px solid var(--blocked);
  background: color-mix(in srgb, var(--blocked) 10%, var(--panel));
}
.saved-btn {
  min-height: 32px;
  padding: 4px 10px;
  border: 1px solid var(--accent);
  border-radius: var(--control);
  background: var(--accent);
  color: var(--panel);
  font: var(--small);
  font-weight: 500;
  cursor: pointer;
  white-space: nowrap;
}
.saved-btn.secondary {
  background: var(--subtle);
  border-color: var(--line);
  color: var(--ink);
}
.saved-list {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: var(--s2);
}
.saved-row {
  display: flex;
  flex-wrap: wrap;
  justify-content: space-between;
  align-items: center;
  gap: var(--s2) var(--s3);
  padding: var(--s2) var(--s3);
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  min-width: 0;
}
.saved-row-main {
  display: grid;
  gap: 2px;
  min-width: 0;
  flex: 1 1 220px;
}
.saved-row-head {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: var(--s2);
}
.saved-name {
  color: var(--ink);
  font: var(--small);
  font-weight: 600;
}
.saved-kind {
  display: inline-block;
  padding: 0 6px;
  border: 1px solid var(--line);
  border-radius: 999px;
  background: var(--panel);
  color: var(--muted);
  font: var(--small);
  text-transform: capitalize;
}
.saved-path {
  color: var(--muted);
  overflow-wrap: anywhere;
}
.saved-row-actions {
  display: flex;
  flex-wrap: wrap;
  gap: var(--s2);
  align-items: center;
}
.mono {
  font: var(--code);
}
.break-all {
  word-break: break-all;
}
.sr-only {
  position: absolute;
  width: 1px;
  height: 1px;
  padding: 0;
  margin: -1px;
  overflow: hidden;
  clip-path: inset(50%);
  white-space: nowrap;
  border: 0;
}
</style>
