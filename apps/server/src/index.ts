#!/usr/bin/env node
import { loadConfig } from "./config.js";
import { createContainer } from "./container.js";
import { buildApp } from "./app.js";
import { registerJobs, registerSchedules } from "./jobs/index.js";

const command = process.argv[2] ?? "serve";


if (command === "reset-password" || command === "verify-password") {
  await import("./cli.js");
} else {

async function main(): Promise<void> {
  const config = loadConfig();
  const container = await createContainer(config);
  const { logger } = container;

  container.jobs.registerAll(registerJobs(container) as never[]);
  registerSchedules(container.scheduler, container.modules);
  container.jobs.start();
  container.scheduler.start();
  if (command !== "worker" && process.env.WHYDAH_AUTO_IMPORT === "1") {
    await enqueueInitialImport(container);
  }
  if (container.modules.isEnabled("vpn")) container.vpn.start();
  // IRC announce connections live in the API process only; the worker polls
  // RSS feeds. Two processes holding the same IRC nick would fight.
  if (command !== "worker") void container.announcements.start();
  await container.events.replayPending();

  if (command === "worker") {
    logger.info({ types: container.jobs.types.length }, "whydah worker started");
    installShutdown(async () => {
      await container.jobs.stop(20_000);
      container.scheduler.stop();
      container.vpn.stop();
      container.announcements.stop();
      await container.db.close();
    });
    return;
  }

  const app = await buildApp(container);
  await app.listen({ host: config.host, port: config.port });
  logger.info({ port: config.port, driver: config.db.driver }, "whydah api listening");
  await container.events.emit("system.started", { version: "0.1.0" });

  installShutdown(async () => {
    logger.info("shutting down");
    await app.close();
    await container.jobs.stop(15_000);
    container.scheduler.stop();
    container.vpn.stop();
    container.announcements.stop();
    await container.db.close();
  });
}

/**
 * First boot on a stock library: queue a metadata-first import for every root
 * folder. Disabled by default (WHYDAH_AUTO_IMPORT=1 enables it) because large
 * libraries take a while and are better started deliberately.
 */
async function enqueueInitialImport(container: Awaited<ReturnType<typeof createContainer>>): Promise<void> {
  const existing = await container.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM library_items`);
  if ((existing?.n ?? 0) > 0) return;
  const roots = await container.appConfig.rootFolders();
  if (roots.length === 0) return;
  const profiles = await container.appConfig.qualityProfiles();
  const pick = (category: string) =>
    (category === "anime"
      ? profiles.find((p) => /anime/i.test(p.name))
      : profiles.find((p) => /1080p/i.test(p.name)))?.id ?? profiles[0]?.id;
  for (const root of roots) {
    const kind = root.category === "movies" ? "movie" : root.category === "anime" ? "anime" : "series";
    const profileId = pick(root.category);
    if (!profileId) continue;
    await container.jobs.enqueue("library.sync", {
      payload: { rootFolderId: root.id, path: root.path, kind, qualityProfileId: profileId },
      category: "maintenance",
      dedupeKey: `import:${root.id}`,
    });
    container.logger.info({ root: root.path, kind }, "auto-import queued");
  }
}

function installShutdown(fn: () => Promise<void>): void {
  let running = false;
  const handler = (signal: string) => {
    if (running) return;
    running = true;
    console.log(`received ${signal}, shutting down gracefully`);
    fn()
      .then(() => process.exit(0))
      .catch((err) => {
        console.error("shutdown failed", err);
        process.exit(1);
      });
  };
  process.on("SIGTERM", () => handler("SIGTERM"));
  process.on("SIGINT", () => handler("SIGINT"));
}

  main().catch((err) => {
    console.error(err);
    process.exit(1);
  });
}
