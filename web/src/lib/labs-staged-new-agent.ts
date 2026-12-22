// Settings › Labs › Agents: full-page staged New Agent canvas (/agents/new, #38552).
import { t } from "../i18n";
import {
  checkUpdate,
  CONFIGURATION_VERSION,
  ConfigurationError,
  type ConfigurationDocument,
  type ConfigurationSource,
  type ConfigurationUpdate,
} from "./configuration/contract";
import { stagedNewAgentLab, subscribeStagedNewAgentLab, writeStagedNewAgentLab } from "./staged-new-agent-lab";

export const STAGED_NEW_AGENT_LAB_ID = "staged-new-agent";
const FIELD = "staged_new_agent";

function document_(): ConfigurationDocument {
  const enabled = stagedNewAgentLab();
  return {
    schema_version: CONFIGURATION_VERSION,
    id: STAGED_NEW_AGENT_LAB_ID,
    revision: String(enabled),
    title: t("settings-labs.area_agents"),
    groups: [
      {
        id: STAGED_NEW_AGENT_LAB_ID,
        title: t("settings-labs.trial"),
        fields: [
          {
            id: FIELD,
            kind: "toggle",
            default: false,
            title: t("settings-labs.staged_new_agent_title"),
            description: t("settings-labs.staged_new_agent_hint"),
            details: [
              { title: t("settings-labs.scope"), description: t("settings-labs.scope_browser") },
              { title: t("settings-labs.activation"), description: t("settings-labs.staged_new_agent_activation") },
              { title: t("settings-labs.rollback"), description: t("settings-labs.staged_new_agent_rollback") },
            ],
          },
        ],
      },
    ],
    values: { [FIELD]: enabled },
  };
}

export function stagedNewAgentLabsSource(): ConfigurationSource {
  return {
    key: `labs:${STAGED_NEW_AGENT_LAB_ID}`,
    read: async () => document_(),
    update: async (update: ConfigurationUpdate) => {
      const refused = checkUpdate(document_(), update);
      if (refused) throw refused;
      const enabled = update.reset?.includes(FIELD) ? false : update.changes?.[FIELD] === true;
      if (!writeStagedNewAgentLab(enabled)) {
        throw new ConfigurationError("storage_failed", t("settings-labs.save_failed"));
      }
      return document_();
    },
    subscribe: subscribeStagedNewAgentLab,
  };
}
