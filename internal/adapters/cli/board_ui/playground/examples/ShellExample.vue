<script setup lang="ts">
import BoardShell from "../../src/components/BoardShell.vue";
import SectionPanel from "../../src/components/SectionPanel.vue";
import IssueLink from "../../src/components/IssueLink.vue";
import { shellFixture } from "../fixtures/shell";
const props = defineProps<{ variant: string }>();
const fixture = shellFixture(props.variant);
</script>
<template>
  <BoardShell
    :page="fixture.page"
    :initial-hash="variant === 'graph' ? '#graph' : ''"
    :project-id="fixture.projectId"
    :changes-enabled="false"
    :search-enabled="false"
    connection="connecting"
    ><div class="board-columns">
      <SectionPanel :title="fixture.title" :count="0"
        ><IssueLink
          display-id="ISSUE-42"
          id="01J00000000000000000000000" /></SectionPanel
      ><SectionPanel title="Details">Example content</SectionPanel>
    </div></BoardShell
  >
</template>
