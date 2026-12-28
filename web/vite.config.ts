import react from "@vitejs/plugin-react";
import { defineConfig } from "vite";

export default defineConfig({
  plugins: [react()],
  // "npm run dev" uses the API of a running container.
  server: { proxy: { "/api": "http://127.0.0.1:81" } },
});
