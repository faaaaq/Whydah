import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { QueryClientProvider } from "@tanstack/react-query";
import "./styles/base.css";
import "./styles/components.css";
import "./styles/editorial.css";
import { App } from "./App.js";
import { queryClient } from "./api.js";
import { ToastProvider } from "./components/ui.js";

const stored = localStorage.getItem("whydah-theme");
if (stored) document.documentElement.dataset.theme = stored;

createRoot(document.getElementById("root")!).render(
  <StrictMode>
    <QueryClientProvider client={queryClient}>
      <ToastProvider>
        <App />
      </ToastProvider>
    </QueryClientProvider>
  </StrictMode>,
);
