import { defineConfig } from "vite";
import vue from "@vitejs/plugin-vue";
import { readFileSync } from "node:fs";

const notices = ["@vueuse/core", "@vueuse/shared", "ohash"] as const;

export default defineConfig({
  plugins: [
    {
      name: "reject-playground",
      enforce: "pre",
      transform(_code, id) {
        const path = id.split("?")[0].replaceAll("\\", "/");
        if (path.includes("/board_ui/playground/"))
          throw new Error("Playground module in production build");
      },
    },
    {
      name: "shipped-dependency-notices",
      apply: "build",
      generateBundle(_options, bundle) {
        for (const chunk of Object.values(bundle)) {
          if (chunk.type !== "chunk") continue;
          const modules = Object.keys(chunk.modules).map((id) =>
            id.replaceAll("\\", "/"),
          );
          const shipped = notices.filter((name) =>
            modules.some((id) => id.includes(`/node_modules/${name}/`)),
          );
          if (!shipped.length) continue;
          const banner = shipped
            .map((name) => {
              const license = readFileSync(
                new URL(`./node_modules/${name}/LICENSE`, import.meta.url),
                "utf8",
              );
              return `/*! ${name}\n${license.replaceAll("*/", "* /")}\n*/`;
            })
            .join("\n");
          chunk.code = `${banner}\n${chunk.code}`;
        }
      },
    },
    vue(),
  ],
  define: {
    "process.env.NODE_ENV": JSON.stringify("production"),
  },
  build: {
    target: "es2022",
    cssCodeSplit: false,
    sourcemap: false,
    lib: {
      entry: "src/main.ts",
      name: "RhizomeBoard",
      formats: ["iife"],
      fileName: () => "board.js",
      cssFileName: "board",
    },
    rollupOptions: {
      output: { inlineDynamicImports: true },
    },
  },
});
