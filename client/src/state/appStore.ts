import { atom, createStore } from "jotai";

export const appStore = createStore();

export type AppLanguage = "zh-CN" | "en-US";

function initialLanguage(): AppLanguage {
  const stored = typeof window !== "undefined" ? window.localStorage.getItem("mtp.language") : null;
  return stored === "en-US" || stored === "zh-CN" ? stored : "zh-CN";
}

export const lastRequestIdAtom = atom<string | null>(null);
export const selectedWorkspaceAtom = atom("Production");
export const compactModeAtom = atom(true);
export const languageAtom = atom<AppLanguage>(initialLanguage());
