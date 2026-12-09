import type { FastifyInstance } from "fastify";
import { z } from "zod";
import { badRequest } from "@whydah/core";
import { guard, parse } from "../http.js";

export async function vpnRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;
  const assertVpn = () => {
    if (!c.modules.isEnabled("vpn")) throw badRequest("The VPN module is not enabled in this deployment");
  };

  app.get("/vpn/status", async (req) => {
    guard(req);
    if (!c.modules.isEnabled("vpn")) {
      return { state: "disabled", provider: null, isolationVerified: false };
    }
    return c.vpn.status(true);
  });

  app.get("/vpn/providers", async (req) => {
    guard(req);
    assertVpn();
    return c.vpnRegistry.list().map((p) => ({ id: p.id, label: p.label, protocol: p.protocol }));
  });

  app.get("/vpn/servers", async (req) => {
    guard(req);
    assertVpn();
    const config = await c.vpn.activeConfig();
    if (!config) return [];
    const adapter = c.vpnRegistry.tryGet(config.provider);
    return adapter ? adapter.listServers() : [];
  });

  app.post("/vpn/connect", async (req) => {
    guard(req, "admin");
    assertVpn();
    const body = parse(z.object({ serverId: z.string().optional(), country: z.string().optional() }).default({}), req.body ?? {});
    await c.vpn.connect(body.serverId, body.country);
    await c.auth.audit(req.auth!.userId, "vpn.connect", body.serverId ?? body.country ?? "auto");
    // A managed forwarded port is tied to the tunnel; refresh it when needed.
    const portForward = await c.vpnPortForward
      .ensureFresh()
      .catch((err: Error) => {
        c.logger.warn({ err }, "VPN forwarded-port refresh failed");
        return null;
      });
    return { ...(await c.vpn.status(true)), portForward };
  });

  app.post("/vpn/disconnect", async (req) => {
    guard(req, "admin");
    assertVpn();
    await c.vpn.disconnect();
    await c.auth.audit(req.auth!.userId, "vpn.disconnect");
    return c.vpn.status(true);
  });

  app.post("/vpn/test-leak", async (req) => {
    guard(req, "user");
    assertVpn();
    return c.vpn.testLeak();
  });
}
