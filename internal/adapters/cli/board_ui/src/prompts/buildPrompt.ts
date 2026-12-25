import { buildContextPrompt } from "./context";
import type { BuiltPrompt, PromptTarget } from "./types";

function assertNever(_value: never): null {
  return null;
}

export function buildPrompt(
  target: PromptTarget | null | undefined,
): BuiltPrompt | null {
  if (!target || typeof target !== "object") {
    return null;
  }

  switch (target.kind) {
    case "context":
      return buildContextPrompt(target);
    default:
      return assertNever(target.kind);
  }
}
