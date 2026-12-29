import { defineComponent, h, type Component } from "vue";
import Tokens from "./examples/TokensExample.vue";
import Shell from "./examples/ShellExample.vue";
import ThemeSelector from "./examples/ThemeSelectorExample.vue";
import ConnectionStatus from "./examples/ConnectionStatusExample.vue";
import StatusLabel from "./examples/StatusLabelExample.vue";
import IssueLink from "./examples/IssueLinkExample.vue";
import Panel from "./examples/PanelExample.vue";
import SearchHit from "./examples/SearchHitExample.vue";
import IssueDetailExample from "./examples/IssueDetailExample.vue";
import OverviewExample from "./examples/OverviewExample.vue";
import GraphExample from "./examples/GraphExample.vue";
import CopyButtonExample from "./examples/CopyButtonExample.vue";
import PromptPreviewExample from "./examples/PromptPreviewExample.vue";

function forSection(component: Component, section: string): Component {
  return defineComponent({
    name: `Section_${section}`,
    props: { variant: { type: String, required: true } },
    setup(props) {
      return () => h(component, { section, variant: props.variant });
    },
  });
}
export interface CatalogItem {
  readonly id: string;
  readonly title: string;
  readonly example: Component;
  readonly variants: readonly string[];
}
export const catalog: readonly CatalogItem[] = [
  { id: "tokens", title: "Tokens", example: Tokens, variants: ["default"] },
  {
    id: "shell",
    title: "Shell",
    example: Shell,
    variants: ["overview", "search", "graph", "issue"],
  },
  {
    id: "theme-selector",
    title: "Theme selector",
    example: ThemeSelector,
    variants: ["system", "light", "dark"],
  },
  {
    id: "connection-status",
    title: "Connection status",
    example: ConnectionStatus,
    variants: ["connecting", "live", "polling", "stale", "stale-unknown"],
  },
  {
    id: "status-label",
    title: "Status label",
    example: StatusLabel,
    variants: ["all", "unknown"],
  },
  {
    id: "issue-link",
    title: "Issue link",
    example: IssueLink,
    variants: ["display", "ulid", "missing", "long"],
  },
  {
    id: "panel",
    title: "Panel",
    example: Panel,
    variants: [
      "loading",
      "populated",
      "empty",
      "error",
      "truncated",
      "complete",
    ],
  },
  {
    id: "search-hit",
    title: "Search hit",
    example: SearchHit,
    variants: [
      "display",
      "orphan",
      "decision",
      "reservation",
      "highlights",
      "malformed",
      "hostile",
      "long",
    ],
  },
  {
    id: "gate-progress",
    title: "Gate progress",
    example: forSection(IssueDetailExample, "gate-progress"),
    variants: ["none", "complete", "partial", "missing-action"],
  },
  {
    id: "activity-list",
    title: "Activity list",
    example: forSection(IssueDetailExample, "activity-list"),
    variants: ["empty", "mixed", "more"],
  },
  {
    id: "markdown-prose",
    title: "Markdown prose",
    example: forSection(IssueDetailExample, "markdown-prose"),
    variants: ["rich", "hostile", "code-only"],
  },
  {
    id: "reservation-list",
    title: "Reservation list",
    example: forSection(IssueDetailExample, "reservation-list"),
    variants: ["active", "released", "long", "more"],
  },
  {
    id: "status-counts",
    title: "Status counts",
    example: forSection(OverviewExample, "status-counts"),
    variants: ["all", "zero", "unknown"],
  },
  {
    id: "attempt-row",
    title: "Attempt row",
    example: forSection(OverviewExample, "attempt-row"),
    variants: [
      "active",
      "unnamed",
      "missing-gates",
      "long-path",
      "many-reservations",
    ],
  },
  {
    id: "blocker-row",
    title: "Blocker row",
    example: forSection(OverviewExample, "blocker-row"),
    variants: ["manual", "dependency", "combined"],
  },
  {
    id: "review-row",
    title: "Review row",
    example: forSection(OverviewExample, "review-row"),
    variants: ["normal", "missing-owner"],
  },
  {
    id: "overview",
    title: "Overview",
    example: forSection(OverviewExample, "overview"),
    variants: ["list-100", "list-101"],
  },
  {
    id: "graph",
    title: "Graph",
    example: GraphExample,
    variants: [
      "empty",
      "isolated",
      "preview",
      "dependency",
      "cycle",
      "wide",
      "barycenter",
      "truncated",
      "large",
    ],
  },
  {
    id: "copy-button",
    title: "Copy button",
    example: CopyButtonExample,
    variants: [
      "normal",
      "compact",
      "disabled",
      "empty",
      "multiline",
      "manual",
    ],
  },
  {
    id: "prompt-preview",
    title: "Prompt preview",
    example: PromptPreviewExample,
    variants: [
      "context",
      "implementation",
      "review",
      "resume",
      "analysis",
      "gate-analysis",
      "orchestration",
      "alternatives",
      "long",
      "changing",
      "disabled",
      "narrow",
    ],
  },
];
const ids = new Set<string>();
for (const item of catalog) {
  if (
    !/^[a-z]+(?:-[a-z]+)*$/.test(item.id) ||
    ids.has(item.id) ||
    !item.variants.length ||
    item.variants.some((v) => !v.trim()) ||
    new Set(item.variants).size !== item.variants.length
  )
    throw new Error("Invalid playground catalog");
  ids.add(item.id);
}
