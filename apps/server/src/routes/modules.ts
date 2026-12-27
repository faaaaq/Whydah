import type { FastifyInstance } from "fastify";
import { guard } from "../http.js";
export async function moduleRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;
  app.get("/modules", async (req) => {
    guard(req);
    return { modules: c.modules.all(), capabilities: { libraryKinds: c.modules.libraryKinds(), embeddedEngines: c.modules.isEnabled("embedded-engines"), vpn: c.modules.isEnabled("vpn"), restartRequiredForChanges: true, }, };
  });
}
