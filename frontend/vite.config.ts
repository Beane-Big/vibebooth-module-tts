import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import moduleIcon from "./vite-icon";

export default defineConfig({
  base: "/apps/tts/",
  plugins: [react(), moduleIcon()],
  server: {
    proxy: {
      "/api": process.env.VB_API ?? "http://localhost:8080",
    },
  },
});
