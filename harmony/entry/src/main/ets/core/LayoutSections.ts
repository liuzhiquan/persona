import { secondarySectionLabel } from './SecondaryPlacements';
import type { SecondaryPlacementSection } from './SecondaryPlacements';
import type { ConversationPlacementSection } from './ConversationPlacements';

export type LayoutSection = ConversationPlacementSection | SecondaryPlacementSection | 'prompts' | 'device';

// Settings section headings share these keys with the overall recommendation preview.
export function layoutSectionTitleKey(section: LayoutSection): string {
  switch (section) {
    case 'header': return 'conversation_layout_header';
    case 'messages': return 'conversation_layout_messages';
    case 'composer': return 'conversation_layout_composer';
    case 'prompts': return 'conversation_layout_prompt_shortcuts';
    case 'device': return 'meeting_this_device';
    default: {
      const secondary: SecondaryPlacementSection = section;
      return secondarySectionLabel(secondary);
    }
  }
}
