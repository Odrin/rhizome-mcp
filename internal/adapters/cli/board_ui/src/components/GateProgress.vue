<script lang="ts">
import type { NormalizedGateUnmet } from "../api/issue";

export const GATES_SECTION_HASH = "gates";

export interface GateRequirementTarget {
  readonly policyId: string;
  readonly requirementKey: string;
}

export type ParsedGateHash =
  | { readonly kind: "section" }
  | {
      readonly kind: "requirement";
      readonly policyId: string;
      readonly requirementKey: string;
    };

export function encodeGateHash(
  target?: GateRequirementTarget | null,
): string {
  if (!target || (!target.policyId && !target.requirementKey)) {
    return `#${GATES_SECTION_HASH}`;
  }
  const params = new URLSearchParams();
  if (target.policyId) params.set("policy", target.policyId);
  if (target.requirementKey) params.set("key", target.requirementKey);
  return `#gate?${params.toString()}`;
}

export function buildGateHref(
  issueIdentifier: string,
  target?: GateRequirementTarget | null,
): string {
  return `/issues/${encodeURIComponent(issueIdentifier)}${encodeGateHash(target)}`;
}

export function parseGateHash(hash: string): ParsedGateHash | null {
  const raw = hash.startsWith("#") ? hash.slice(1) : hash;
  if (raw === GATES_SECTION_HASH || raw === "workflow-gates") {
    return { kind: "section" };
  }
  if (raw.startsWith("gate?")) {
    const params = new URLSearchParams(raw.slice("gate?".length));
    const policyId = params.get("policy") ?? "";
    const requirementKey = params.get("key") ?? "";
    if (!policyId && !requirementKey) {
      return { kind: "section" };
    }
    return { kind: "requirement", policyId, requirementKey };
  }
  return null;
}

export function findMatchingUnmetIndex(
  unmet: readonly NormalizedGateUnmet[],
  target: ParsedGateHash | null,
): number {
  if (!target || target.kind !== "requirement") return -1;
  if (target.policyId && target.requirementKey) {
    return unmet.findIndex(
      (item) =>
        item.policyId === target.policyId &&
        item.requirementKey === target.requirementKey,
    );
  }
  if (target.policyId) {
    const matches: number[] = [];
    for (let i = 0; i < unmet.length; i++) {
      if (unmet[i]!.policyId === target.policyId) matches.push(i);
    }
    return matches.length === 1 ? matches[0]! : -1;
  }
  if (target.requirementKey) {
    const matches: number[] = [];
    for (let i = 0; i < unmet.length; i++) {
      if (unmet[i]!.requirementKey === target.requirementKey) matches.push(i);
    }
    return matches.length === 1 ? matches[0]! : -1;
  }
  return -1;
}
</script>

<script setup lang="ts">
import {
  computed,
  nextTick,
  onMounted,
  ref,
  watch,
  type ComponentPublicInstance,
} from "vue";
import type { NormalizedGates } from "../api/issue";

const props = defineProps<{
  gates: NormalizedGates;
  target?: ParsedGateHash | null;
}>();

const containerRef = ref<HTMLElement | null>(null);
const unmetItemRefs = new Map<number, HTMLElement>();

function setUnmetRef(
  idx: number,
  el: Element | ComponentPublicInstance | null,
): void {
  if (el instanceof HTMLElement) {
    unmetItemRefs.set(idx, el);
  } else {
    unmetItemRefs.delete(idx);
  }
}

const matchedIndex = computed(() =>
  findMatchingUnmetIndex(props.gates.unmet, props.target ?? null),
);

const fallbackNotice = computed<string | null>(() => {
  if (props.target?.kind !== "requirement" || matchedIndex.value !== -1) {
    return null;
  }
  if (props.gates.state === "complete") {
    return "The linked gate requirement is no longer unmet — all requirements are now satisfied.";
  }
  if (props.gates.state === "none") {
    return "The linked gate requirement is no longer unmet — no workflow gate requirements currently apply.";
  }
  return "The linked gate requirement is no longer listed as unmet. Review the current workflow gates below.";
});

async function focusTarget(): Promise<void> {
  await nextTick();
  if (!props.target) return;
  const el =
    matchedIndex.value >= 0
      ? unmetItemRefs.get(matchedIndex.value) ?? containerRef.value
      : containerRef.value;
  if (!el) return;
  el.scrollIntoView({ block: "nearest" });
  el.focus();
}

onMounted(() => {
  if (props.target) {
    void focusTarget();
  }
});

watch(
  () => props.target,
  (next) => {
    if (next) {
      void focusTarget();
    }
  },
);

watch(matchedIndex, async (next, prev) => {
  if (!props.target || prev < 0 || next !== -1) return;
  await nextTick();
  const active = typeof document !== "undefined" ? document.activeElement : null;
  if (
    active === null ||
    active === document.body ||
    Boolean(containerRef.value?.contains(active))
  ) {
    containerRef.value?.scrollIntoView({ block: "nearest" });
    containerRef.value?.focus();
  }
});
</script>

<template>
  <div
    ref="containerRef"
    class="gate-progress"
    tabindex="-1"
    data-gate-section="true"
  >
    <p v-if="fallbackNotice" class="gate-fallback" role="status">
      {{ fallbackNotice }}
    </p>
    <p v-if="gates.state === 'none'" class="gate-summary none">
      No workflow gate requirements apply.
    </p>
    <template v-else>
      <p class="gate-summary" :class="gates.state">
        <template v-if="gates.state === 'complete'">
          All {{ gates.satisfiedCount }}/{{ gates.requirementCount }}
          requirements satisfied.
        </template>
        <template v-else>
          {{ gates.satisfiedCount }}/{{ gates.requirementCount }} requirements
          satisfied.
        </template>
      </p>
      <div v-if="gates.satisfiedCount > 0" class="gate-satisfied">
        <span>{{ gates.satisfiedCount }} requirements</span
        ><span>Satisfied</span>
      </div>
      <p class="gate-meta">
        Evaluated at <code>{{ gates.enforcementPoint }}</code>
        <template v-if="gates.snapshotFingerprint">
          · snapshot <code>{{ gates.snapshotFingerprint }}</code>
        </template>
        <template v-else> · live policies</template>
      </p>
      <ul v-if="gates.unmet.length" class="gate-unmet">
        <li
          v-for="(item, idx) in gates.unmet"
          :key="`${item.policyId}::${item.requirementKey}::${idx}`"
          :ref="(el) => setUnmetRef(idx, el)"
          tabindex="-1"
          :class="{ 'is-targeted': idx === matchedIndex }"
          :data-gate-targeted="idx === matchedIndex ? 'true' : undefined"
          :data-gate-policy-id="item.policyId"
          :data-gate-key="item.requirementKey"
        >
          <div class="gate-key">
            <span class="gate-identity">
              <code>{{ item.requirementKey }}</code>
              <span v-if="item.policyId" class="gate-policy">
                Policy <code>{{ item.policyId }}</code>
              </span>
            </span>
            <span class="gate-tag">Unmet</span>
          </div>
          <div class="gate-reason">{{ item.reason }}</div>
          <div class="gate-next">
            <strong>Next action:</strong>
            {{ item.nextAction || "No next action specified." }}
          </div>
        </li>
      </ul>
    </template>
  </div>
</template>

<style scoped>
.gate-progress {
  display: grid;
  gap: var(--s2);
  overflow-wrap: anywhere;
}
.gate-fallback {
  margin: 0;
  padding: var(--s2) var(--s3);
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  color: var(--ink);
  font: var(--small);
}
.gate-summary {
  margin: 0;
  font-weight: 500;
  color: var(--ink);
}
.gate-summary.complete {
  color: var(--accent);
}
.gate-summary.unmet {
  color: var(--running);
}
.gate-summary.none {
  color: var(--muted);
}
.gate-satisfied {
  display: flex;
  justify-content: space-between;
  gap: var(--s2);
  color: var(--accent);
  font: var(--small);
}
.gate-meta {
  margin: 0;
  font: var(--small);
  color: var(--muted);
}
.gate-meta code,
.gate-key code {
  font: var(--code);
  word-break: break-all;
}
.gate-key {
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  flex-wrap: wrap;
  gap: var(--s1) var(--s2);
}
.gate-identity {
  display: flex;
  flex-wrap: wrap;
  align-items: baseline;
  gap: var(--s1) var(--s2);
  min-width: 0;
}
.gate-policy {
  font: var(--small);
  color: var(--muted);
}
.gate-tag {
  color: var(--blocked);
  font: var(--small);
}
.gate-unmet {
  margin: 0;
  padding: 0;
  list-style: none;
  display: grid;
  gap: var(--s3);
}
.gate-unmet li {
  padding: var(--s3);
  border: 1px solid var(--line);
  border-radius: var(--control);
  background: var(--subtle);
  display: grid;
  gap: var(--s1);
}
.gate-unmet li.is-targeted {
  border-color: var(--focus);
  background: color-mix(in srgb, var(--focus) 8%, var(--panel));
}
.gate-reason {
  color: var(--ink);
}
.gate-next {
  font: var(--small);
  color: var(--muted);
}
.gate-next strong {
  color: var(--ink);
}
</style>
