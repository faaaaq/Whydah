import type { AccessDenial } from "../navigation.js";
import { OPEN_SEARCH_EVENT } from "../components/CommandPalette.js";
import { navigate } from "../App.js";

/**
 * Honest dead ends. An address that matches nothing, or a page the account
 * can't open, says so and offers a way forward instead of quietly showing
 * another page.
 */
export function PageNotFound({ path, homePath, homeLabel }: { path: string; homePath: string; homeLabel: string }) {
  return (
    <div className="status-page">
      <div className="status-page-mark" aria-hidden="true">404</div>
      <h1 className="page-title">Page not found</h1>
      <p className="page-sub">
        <span className="mono">{path || "/"}</span> doesn't match anything in Whydah. It may have moved — search for what you were after, or check the address.
      </p>
      <div className="row status-page-actions">
        <button className="btn primary" onClick={() => window.dispatchEvent(new CustomEvent(OPEN_SEARCH_EVENT))}>Search for it</button>
        <button className="btn" onClick={() => navigate(homePath)}>Back to {homeLabel}</button>
      </div>
    </div>
  );
}

export function AccessDeniedPage({ denial, homePath, homeLabel }: { denial: AccessDenial; homePath: string; homeLabel: string }) {
  return (
    <div className="status-page">
      <h1 className="page-title">{denial.title}</h1>
      <p className="page-sub">{denial.detail}</p>
      <div className="row status-page-actions">
        {denial.fix && <button className="btn primary" onClick={() => navigate(denial.fix!.path)}>{denial.fix.label}</button>}
        <button className={denial.fix ? "btn" : "btn primary"} onClick={() => navigate(homePath)}>Back to {homeLabel}</button>
      </div>
    </div>
  );
}
