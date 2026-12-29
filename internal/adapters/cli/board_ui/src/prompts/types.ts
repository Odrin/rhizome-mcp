export const CANONICAL_ULID_RE = /^[0-7][0-9A-HJKMNP-TV-Z]{25}$/;
export const ISSUE_DISPLAY_ID_RE = /^ISSUE-[1-9][0-9]*$/;

export function isCanonicalUlid(value: unknown): value is string {
  return typeof value === "string" && CANONICAL_ULID_RE.test(value);
}

export function isIssueDisplayId(value: unknown): value is string {
  return typeof value === "string" && ISSUE_DISPLAY_ID_RE.test(value);
}

export function isPositiveSafeInteger(value: unknown): value is number {
  return typeof value === "number" && Number.isSafeInteger(value) && value > 0;
}

export type PromptKind =
  | "context"
  | "implementation"
  | "review"
  | "resume"
  | "analysis"
  | "orchestration";

export type AnalysisMode = "blockers" | "gates";

export interface PromptTargetBase {
  readonly projectId: string;
  readonly issueId: string;
  readonly displayId: string;
}

export interface ContextPromptTarget extends PromptTargetBase {
  readonly kind: "context";
}

export interface ImplementationPromptTarget extends PromptTargetBase {
  readonly kind: "implementation";
}

export interface ReviewPromptTarget extends PromptTargetBase {
  readonly kind: "review";
  readonly reviewRequestId: string;
  readonly targetIssueVersion: number;
  readonly targetEventId: number;
}

export interface ResumePromptTarget extends PromptTargetBase {
  readonly kind: "resume";
  readonly previousAttemptId: string;
}

export interface AnalysisPromptTarget extends PromptTargetBase {
  readonly kind: "analysis";
  readonly mode: AnalysisMode;
}

export interface OrchestrationPromptTarget extends PromptTargetBase {
  readonly kind: "orchestration";
}

export type PromptTarget =
  | ContextPromptTarget
  | ImplementationPromptTarget
  | ReviewPromptTarget
  | ResumePromptTarget
  | AnalysisPromptTarget
  | OrchestrationPromptTarget;

export interface BuiltPrompt {
  readonly kind: PromptKind;
  readonly label: string;
  readonly key: string;
  readonly text: string;
}

export interface PromptDescriptor {
  readonly kind: string;
  readonly label: string;
  readonly key: string;
  readonly text: string;
  readonly disabled?: boolean;
  readonly disabledReason?: string;
}
