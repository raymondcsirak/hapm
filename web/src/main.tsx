import "@fontsource-variable/geist-mono/wght.css";
import "@fontsource-variable/mona-sans/wdth.css";
import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./App";
import "./style.css";
import { springEasing } from "./ui";

document.documentElement.style.setProperty("--spring", springEasing(21, 190, 0.62));

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <App />
  </StrictMode>,
);
