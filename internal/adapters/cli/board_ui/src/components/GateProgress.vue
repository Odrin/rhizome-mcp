<script setup lang="ts">
import type { NormalizedGates } from "../api/issue";

defineProps<{
  gates: NormalizedGates;
}>();
</script>

<template>
  <div class="gate-progress">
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
        >
          <div class="gate-key">
            <code>{{ item.requirementKey }}</code>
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
  gap: var(--s2);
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
