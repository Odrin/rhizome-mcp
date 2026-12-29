export function shellFixture(variant: string) {
  return {
    page: (variant === "search"
      ? "search"
      : variant === "issue"
        ? "issue"
        : "board") as "board" | "search" | "issue",
    title: variant[0].toUpperCase() + variant.slice(1),
    lastSuccess: "2025-01-02 03:04 UTC",
    projectId: "01J00000000000000000000000",
  };
}
