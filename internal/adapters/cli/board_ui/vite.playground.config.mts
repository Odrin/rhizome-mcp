import { defineConfig } from "vite";
import vue from "@vitejs/plugin-vue";
export default defineConfig({
  root: ".",
  plugins: [vue()],
  appType: "mpa",
  publicDir: false,
  server: {
    host: "127.0.0.1",
    port: 4173,
    strictPort: true,
    cors: false,
    fs: { strict: true },
  },
});
