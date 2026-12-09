import { createHash, randomBytes } from "node:crypto";
import { createRemoteJWKSet, jwtVerify } from "jose";
import { WhydahError } from "@whydah/core";

export interface OidcConfig {
  issuer: string;
  clientId: string;
  clientSecret: string;
  redirectUrl?: string;
  scopes: string;
  defaultRole: "admin" | "user" | "readonly";
  adminGroup?: string;
}

export function oidcConfig(): OidcConfig | null {
  const issuer = process.env.WHYDAH_OIDC_ISSUER?.trim();
  const clientId = process.env.WHYDAH_OIDC_CLIENT_ID?.trim();
  const clientSecret = process.env.WHYDAH_OIDC_CLIENT_SECRET?.trim();
  if (!issuer || !clientId || !clientSecret) return null;
  const role = process.env.WHYDAH_OIDC_DEFAULT_ROLE;
  return {
    issuer: issuer.replace(/\/$/, ""),
    clientId,
    clientSecret,
    redirectUrl: process.env.WHYDAH_OIDC_REDIRECT_URL?.trim() || undefined,
    scopes: process.env.WHYDAH_OIDC_SCOPES?.trim() || "openid profile email",
    defaultRole: role === "admin" || role === "readonly" ? role : "user",
    adminGroup: process.env.WHYDAH_OIDC_ADMIN_GROUP?.trim() || undefined,
  };
}

interface Discovery {
  authorization_endpoint: string;
  token_endpoint: string;
  jwks_uri: string;
  issuer: string;
}

let cached: { issuer: string; discovery: Discovery } | null = null;

export async function oidcDiscovery(config: OidcConfig): Promise<Discovery> {
  if (cached?.issuer === config.issuer) return cached.discovery;
  const res = await fetch(`${config.issuer}/.well-known/openid-configuration`, { signal: AbortSignal.timeout(15_000) });
  if (!res.ok) throw new WhydahError("oidc_discovery_failed", `OIDC discovery failed (${res.status})`, { status: 502 });
  const discovery = (await res.json()) as Discovery;
  if (!discovery.authorization_endpoint || !discovery.token_endpoint || !discovery.jwks_uri) {
    throw new WhydahError("oidc_discovery_invalid", "OIDC discovery document is missing endpoints", { status: 502 });
  }
  cached = { issuer: config.issuer, discovery };
  return discovery;
}

export function oidcRedirectUrl(config: OidcConfig, req: { headers: Record<string, string | string[] | undefined> }): string {
  if (config.redirectUrl) return config.redirectUrl;
  const proto = (req.headers["x-forwarded-proto"] as string | undefined)?.split(",")[0] ?? "http";
  const host = (req.headers["x-forwarded-host"] as string | undefined) ?? (req.headers.host as string | undefined) ?? "localhost";
  return `${proto}://${host}/api/v1/auth/oidc/callback`;
}

export function pkcePair(): { verifier: string; challenge: string } {
  const verifier = randomBytes(48).toString("base64url");
  const challenge = createHash("sha256").update(verifier).digest("base64url");
  return { verifier, challenge };
}

export async function exchangeCode(
  config: OidcConfig,
  code: string,
  verifier: string,
  redirectUri: string,
): Promise<{ idToken: string }> {
  const discovery = await oidcDiscovery(config);
  const body = new URLSearchParams({
    grant_type: "authorization_code",
    code,
    redirect_uri: redirectUri,
    client_id: config.clientId,
    client_secret: config.clientSecret,
    code_verifier: verifier,
  });
  const res = await fetch(discovery.token_endpoint, {
    method: "POST",
    headers: { "content-type": "application/x-www-form-urlencoded" },
    body,
    signal: AbortSignal.timeout(20_000),
  });
  const text = await res.text();
  if (!res.ok) throw new WhydahError("oidc_token_failed", `OIDC token exchange failed (${res.status})`, { status: 502 });
  const data = JSON.parse(text) as { id_token?: string };
  if (!data.id_token) throw new WhydahError("oidc_token_missing", "OIDC provider did not return an ID token", { status: 502 });
  return { idToken: data.id_token };
}

export async function verifyIdToken(config: OidcConfig, idToken: string): Promise<Record<string, unknown>> {
  const discovery = await oidcDiscovery(config);
  const jwks = createRemoteJWKSet(new URL(discovery.jwks_uri));
  const { payload } = await jwtVerify(idToken, jwks, { issuer: discovery.issuer, audience: config.clientId });
  return payload as Record<string, unknown>;
}
