import "./styles/base.css";
import { createApp, type InjectionKey } from "vue";
import Board from "./App.vue";
import { readBootstrap, type Bootstrap } from "./api/bootstrap";

export { Board };
export { decodeBootstrap } from "./api/bootstrap";
export const bootstrapKey: InjectionKey<Bootstrap> = Symbol("board bootstrap");

function mountBoard(target: HTMLElement, seed: Bootstrap): void {
  const app = createApp(Board, { seed });
  app.provide(bootstrapKey, seed);
  let failed = false;
  app.config.errorHandler = () => {
    failed = true;
  };
  try {
    app.mount(target);
    if (failed) throw new Error("Vue mount failed");
    app.config.errorHandler = undefined;
  } catch (error) {
    app.unmount();
    throw error;
  }
}

export function bootstrap(document: Document): boolean {
  const fallback = document.querySelector<HTMLElement>("main[data-board-main]");
  const target = document.querySelector<HTMLElement>("#board-app");
  if (!fallback || !target) return false;
  try {
    const seed = readBootstrap(document);
    mountBoard(target, seed);
    for (const attribute of Array.from(fallback.attributes)) {
      if (
        attribute.name.startsWith("data-board-") ||
        attribute.name === "aria-label" ||
        attribute.name === "aria-labelledby"
      ) {
        target.setAttribute(attribute.name, attribute.value);
        fallback.removeAttribute(attribute.name);
      }
    }
    document.querySelector("body > .theme-controls")?.remove();
    document.querySelector("body > footer")?.remove();
    fallback.hidden = true;
    target.hidden = false;
    return true;
  } catch {
    target.replaceChildren();
    return false;
  }
}
bootstrap(document);
