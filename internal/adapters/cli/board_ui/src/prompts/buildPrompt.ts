import { buildAnalysisPrompt } from "./analysis";
import { buildContextPrompt } from "./context";
import { buildImplementationPrompt } from "./implementation";
import { buildOrchestrationPrompt } from "./orchestration";
import { buildResumePrompt } from "./resume";
import { buildReviewPrompt } from "./review";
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
    case "implementation":
      return buildImplementationPrompt(target);
    case "review":
      return buildReviewPrompt(target);
    case "resume":
      return buildResumePrompt(target);
    case "analysis":
      return buildAnalysisPrompt(target);
    case "orchestration":
      return buildOrchestrationPrompt(target);
    default:
      return assertNever(target);
  }
}
