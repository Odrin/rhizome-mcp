import { buildPrompt } from "../../src/prompts/buildPrompt";
import type { PromptDescriptor } from "../../src/prompts/types";

export const PROMPT_PROJECT_ID = "01ARZ3NDEKTSV4RRFFQ69G5FA0";
export const PROMPT_ISSUE_ID_A = "01ARZ3NDEKTSV4RRFFQ69G5FA1";
export const PROMPT_ISSUE_ID_B = "01ARZ3NDEKTSV4RRFFQ69G5FA2";
export const PROMPT_DISPLAY_ID_A = "ISSUE-42";
export const PROMPT_DISPLAY_ID_B = "ISSUE-99";
export const PROMPT_REVIEW_REQUEST_ID = "01ARZ3NDEKTSV4RRFFQ69G5FA3";
export const PROMPT_PREVIOUS_ATTEMPT_ID = "01ARZ3NDEKTSV4RRFFQ69G5FA4";
export const PROMPT_TARGET_ISSUE_VERSION = 3;
export const PROMPT_TARGET_EVENT_ID = 42;

const builtA = buildPrompt({
  kind: "context",
  projectId: PROMPT_PROJECT_ID,
  issueId: PROMPT_ISSUE_ID_A,
  displayId: PROMPT_DISPLAY_ID_A,
});

const builtB = buildPrompt({
  kind: "context",
  projectId: PROMPT_PROJECT_ID,
  issueId: PROMPT_ISSUE_ID_B,
  displayId: PROMPT_DISPLAY_ID_B,
});

const builtImpl = buildPrompt({
  kind: "implementation",
  projectId: PROMPT_PROJECT_ID,
  issueId: PROMPT_ISSUE_ID_A,
  displayId: PROMPT_DISPLAY_ID_A,
});

const builtReview = buildPrompt({
  kind: "review",
  projectId: PROMPT_PROJECT_ID,
  issueId: PROMPT_ISSUE_ID_A,
  displayId: PROMPT_DISPLAY_ID_A,
  reviewRequestId: PROMPT_REVIEW_REQUEST_ID,
  targetIssueVersion: PROMPT_TARGET_ISSUE_VERSION,
  targetEventId: PROMPT_TARGET_EVENT_ID,
});

const builtResume = buildPrompt({
  kind: "resume",
  projectId: PROMPT_PROJECT_ID,
  issueId: PROMPT_ISSUE_ID_A,
  displayId: PROMPT_DISPLAY_ID_A,
  previousAttemptId: PROMPT_PREVIOUS_ATTEMPT_ID,
});

const builtBlockerAnalysis = buildPrompt({
  kind: "analysis",
  mode: "blockers",
  projectId: PROMPT_PROJECT_ID,
  issueId: PROMPT_ISSUE_ID_A,
  displayId: PROMPT_DISPLAY_ID_A,
});

const builtGateAnalysis = buildPrompt({
  kind: "analysis",
  mode: "gates",
  projectId: PROMPT_PROJECT_ID,
  issueId: PROMPT_ISSUE_ID_A,
  displayId: PROMPT_DISPLAY_ID_A,
});

const builtOrchestration = buildPrompt({
  kind: "orchestration",
  projectId: PROMPT_PROJECT_ID,
  issueId: PROMPT_ISSUE_ID_A,
  displayId: PROMPT_DISPLAY_ID_A,
});

if (
  !builtA ||
  !builtB ||
  !builtImpl ||
  !builtReview ||
  !builtResume ||
  !builtBlockerAnalysis ||
  !builtGateAnalysis ||
  !builtOrchestration
) {
  throw new Error("Invalid prompt playground fixtures");
}

export const CONTEXT_DESCRIPTOR_A: PromptDescriptor = builtA;
export const CONTEXT_DESCRIPTOR_B: PromptDescriptor = builtB;
export const IMPLEMENTATION_DESCRIPTOR: PromptDescriptor = builtImpl;
export const REVIEW_DESCRIPTOR: PromptDescriptor = builtReview;
export const RESUME_DESCRIPTOR: PromptDescriptor = builtResume;
export const BLOCKER_ANALYSIS_DESCRIPTOR: PromptDescriptor = builtBlockerAnalysis;
export const GATE_ANALYSIS_DESCRIPTOR: PromptDescriptor = builtGateAnalysis;
export const ORCHESTRATION_DESCRIPTOR: PromptDescriptor = builtOrchestration;

export const ALTERNATE_DESCRIPTOR: PromptDescriptor = {
  kind: "context-short",
  label: "Copy summary reminder",
  key: `context-short:${PROMPT_PROJECT_ID}:${PROMPT_ISSUE_ID_A}:${PROMPT_DISPLAY_ID_A}`,
  text: [
    "# Short Context Check",
    "",
    `- Project: \`${PROMPT_PROJECT_ID}\``,
    `- Issue: \`${PROMPT_DISPLAY_ID_A}\` (\`${PROMPT_ISSUE_ID_A}\`)`,
    "- Mode: Read-only verification only. <script>alert('literal')<" + "/script>",
    "",
  ].join("\n"),
};

const longBodyLines = Array.from({ length: 42 }, (_, index) => {
  const num = String(index + 1).padStart(2, "0");
  return `Line ${num}: long-deterministic-segment-${num}-without-spaces-to-verify-wrapping-and-scroll-behavior`;
});

export const LONG_PROMPT_DESCRIPTOR: PromptDescriptor = {
  kind: "context-long",
  label: "Copy long context prompt",
  key: `context-long:${PROMPT_PROJECT_ID}:${PROMPT_ISSUE_ID_A}:${PROMPT_DISPLAY_ID_A}`,
  text: `${CONTEXT_DESCRIPTOR_A.text}\n## Extended Deterministic Fixture\n\n${longBodyLines.join("\n")}\n`,
};

export const DISABLED_PROMPT_DESCRIPTOR: PromptDescriptor = {
  kind: "context",
  label: "Copy context prompt",
  key: "context:unavailable",
  text: "",
  disabled: true,
  disabledReason: "Project identity is unavailable in this snapshot.",
};
