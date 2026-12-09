import { describe, expect, it } from "vitest";
import { DEFAULT_SEEDING_POLICIES, evaluatePolicy, policyApplies, selectPolicy, type SeedingPolicyDef } from "../src/seeding/policy.js";

const policies: SeedingPolicyDef[] = DEFAULT_SEEDING_POLICIES.map((p, i) => ({ ...p, id: `p${i}` }));

const torrent = (over: Partial<Parameters<typeof evaluatePolicy>[1]> = {}) => ({
  infoHash: "abc",
  ratio: 0,
  seedingTimeHours: 0,
  uploadedBytes: 0,
  isPrivate: false,
  category: "whydah",
  trackerHosts: ["tracker.example.com"],
  ...over,
});

describe("seeding policies", () => {
  it("public policy never applies to private torrents", () => {
    const publicPolicy = policies.find((p) => p.appliesTo === "public")!;
    expect(policyApplies(publicPolicy, torrent({ isPrivate: true })).applies).toBe(false);
    expect(policyApplies(publicPolicy, torrent()).applies).toBe(true);
  });

  it("public torrents are paused immediately on completion", () => {
    const selected = selectPolicy(policies, torrent());
    const result = evaluatePolicy(selected, torrent());
    expect(result.policy?.appliesTo).toBe("public");
    expect(result.satisfied).toBe(true);
    expect(result.policy?.action).toBe("pause");
  });

  it("private torrents seed until ratio 2 OR 48h", () => {
    const selected = selectPolicy(policies, torrent({ isPrivate: true, ratio: 0.5, seedingTimeHours: 10 }));
    const notYet = evaluatePolicy(selected, torrent({ isPrivate: true, ratio: 0.5, seedingTimeHours: 10 }));
    expect(notYet.satisfied).toBe(false);
    const ratioMet = evaluatePolicy(selected, torrent({ isPrivate: true, ratio: 2.1, seedingTimeHours: 10 }));
    expect(ratioMet.satisfied).toBe(true);
    const timeMet = evaluatePolicy(selected, torrent({ isPrivate: true, ratio: 0.2, seedingTimeHours: 49 }));
    expect(timeMet.satisfied).toBe(true);
  });

  it("supports AND semantics (ratio 2 AND 48h)", () => {
    const andPolicy: SeedingPolicyDef = {
      id: "and",
      name: "ratio 2 AND 48h",
      enabled: true,
      appliesTo: "private",
      conditions: { logic: "all", items: [{ metric: "ratio", value: 2 }, { metric: "time", value: 48 }] },
      action: "stop",
      priority: 99,
    };
    expect(evaluatePolicy(andPolicy, torrent({ isPrivate: true, ratio: 3, seedingTimeHours: 1 })).satisfied).toBe(false);
    expect(evaluatePolicy(andPolicy, torrent({ isPrivate: true, ratio: 3, seedingTimeHours: 50 })).satisfied).toBe(true);
  });

  it("tracker-specific policy outranks generic private policy", () => {
    const trackerPolicy: SeedingPolicyDef = {
      id: "tr",
      name: "specific tracker 7d",
      enabled: true,
      appliesTo: "tracker",
      match: { trackers: ["tracker.example.com"] },
      conditions: { logic: "all", items: [{ metric: "time", value: 168 }] },
      action: "pause",
      priority: 20,
    };
    const selected = selectPolicy([...policies, trackerPolicy], torrent({ isPrivate: true }));
    expect(selected?.id).toBe("tr");
  });
});
