import { onMounted, onUnmounted, ref, watch } from "vue";
export type Theme = "system" | "light" | "dark";
const key = "rhizome.board.theme";
export function useTheme(initial?: Theme) {
  let stored: string | null = null;
  try {
    stored = localStorage.getItem(key);
  } catch {
    /* storage is optional */
  }
  const theme = ref<Theme>(
    initial ?? (stored === "light" || stored === "dark" ? stored : "system"),
  );
  let media: MediaQueryList | undefined;
  const apply = () => {
    if (theme.value === "system") delete document.documentElement.dataset.theme;
    else document.documentElement.dataset.theme = theme.value;
  };
  const change = () => apply();
  const update = () => {
    media?.removeEventListener("change", change);
    media = undefined;
    if (theme.value === "system") {
      media = window.matchMedia("(prefers-color-scheme: dark)");
      media.addEventListener("change", change);
    }
    apply();
  };
  onMounted(update);
  watch(theme, () => {
    try {
      if (theme.value === "system") localStorage.removeItem(key);
      else localStorage.setItem(key, theme.value);
    } catch {
      /* retain selection */
    }
    update();
  });
  onUnmounted(() => media?.removeEventListener("change", change));
  return { theme };
}
