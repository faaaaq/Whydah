/** Articles ignored when sorting film/TV titles (Sonarr/Radarr behaviour). */
const LEADING_ARTICLE = /^(the|a|an)\s+/i;

export function stripLeadingArticle(title: string): string {
  return title.replace(LEADING_ARTICLE, "").trim();
}

export function normalizeSortTitle(title: string): string {
  return stripLeadingArticle(title).toLowerCase();
}

/** First character used by the library alphabet index; numbers/punctuation → #. */
export function sortLetter(title: string): string {
  const first = normalizeSortTitle(title).charAt(0);
  return /^[a-z]$/.test(first) ? first.toUpperCase() : "#";
}
