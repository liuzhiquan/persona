// Two-hop lazy loader so StagedNewAgentPage's transitive chunk map stays completely off app-first.
export const loadStagedNewAgentRoute = () =>
  import("./StagedNewAgentPage").then((m) => m.StagedNewAgentRoute);
