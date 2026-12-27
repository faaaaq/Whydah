import { useEffect } from "react";
const APP_NAME = "Whydah";
let baseTitle: string | null = null;
let detailTitle: string | null = null;
function applyTitle(): void {
  const title = detailTitle ?? baseTitle;
  document.title = title ? `${title} · ${APP_NAME}` : APP_NAME;
}
export function useRouteTitle(title: string | null | undefined): void {
  useEffect(() => { baseTitle = title ?? null; applyTitle(); }, [title]);
}
export function useDocumentTitle(title: string | null | undefined): void {
  useEffect(() => {
    detailTitle = title ?? null; applyTitle();
    return () => { detailTitle = null; applyTitle(); };
  }, [title]);
}
