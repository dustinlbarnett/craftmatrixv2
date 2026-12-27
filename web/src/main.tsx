import { StrictMode } from "react";
import { createRoot } from "react-dom/client";
import { App } from "./app/App";
import { startApp } from "./app/install";
import { startTheme } from "./theme";

startTheme();
startApp();
createRoot(document.getElementById("root")!).render(<StrictMode><App /></StrictMode>);
