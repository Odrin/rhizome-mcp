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
    id: "reservation-list",
    title: "Reservation list",
    example: forSection(IssueDetailExample, "reservation-list"),
    variants: ["active", "released", "long", "more"],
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
