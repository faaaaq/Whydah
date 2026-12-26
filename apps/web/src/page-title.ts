import { useEffect } from "react";

const APP_NAME = "Whydah";

// The tab title has two layers: the page the route names, and the title a
// detail page supplies once its item has loaded. Recomputing from both means
// leaving a detail page falls back to the current route's name, never to
// whatever title happened to precede the last one.
let baseTitle: string | null = null;
let detailTitle: string | null = null;

function applyTitle(): void {
  const title = detailTitle ?? baseTitle;
  document.title = title ? `${title} · ${APP_NAME}` : APP_NAME;
}

/** Names the tab after the route the shell is showing. */
export function useRouteTitle(title: string | null | undefined): void {
  useEffect(() => {
    baseTitle = title ?? null;
    applyTitle();
  }, [title]);
}

/**
 * A detail page's own title (an item, an artist, an album), used while the
 * page is mounted. Pass nothing until the title is known.
 */
export function useDocumentTitle(title: string | null | undefined): void {
  useEffect(() => {
    detailTitle = title ?? null;
    applyTitle();
    return () => {
      detailTitle = null;
      applyTitle();
    };
  }, [title]);
}
