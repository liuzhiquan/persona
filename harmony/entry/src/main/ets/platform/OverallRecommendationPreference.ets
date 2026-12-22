import { common } from '@kit.AbilityKit';
import { preferences } from '@kit.ArkData';

const PREFERENCES_NAME = 'persona_layout_recommendations';
const DISMISSED_KEYS = 'dismissed_overall_recommendation_keys';
const REMEMBERED_LIMIT = 40;

// Remembers dismissed recommendation digests on this device only. The full key is the tuple
// (Hub owner scope, form factor, recommendation digest), so a new digest resurfaces automatically.
// A store failure falls back to in-memory dismissal for the current process; the banner may return
// after a restart, which is harmless and never changes Hub state.
export class OverallRecommendationPreference {
  private store: preferences.Preferences | undefined;
  private attempted: boolean = false;
  private keys: string[] = [];

  load(context: common.Context | undefined): void {
    if (this.attempted || !context) return;
    this.attempted = true;
    try {
      const store = preferences.getPreferencesSync(context, { name: PREFERENCES_NAME });
      const raw = store.getSync(DISMISSED_KEYS, '[]');
      if (typeof raw === 'string') {
        const parsed = JSON.parse(raw) as Object[];
        if (Array.isArray(parsed)) {
          const restored: string[] = [];
          for (const item of parsed) {
            if (typeof item === 'string' && item.length > 0) restored.push(item);
          }
          this.keys = restored.slice(-REMEMBERED_LIMIT);
        }
      }
      this.store = store;
    } catch (_) {
      this.store = undefined;
    }
  }

  dismissed(key: string): boolean {
    return this.keys.includes(key);
  }

  snapshot(): string[] {
    return this.keys.slice();
  }

  dismiss(key: string): void {
    if (this.keys.includes(key)) return;
    this.keys = [...this.keys, key].slice(-REMEMBERED_LIMIT);
    const store = this.store;
    if (!store) return;
    try {
      store.putSync(DISMISSED_KEYS, JSON.stringify(this.keys));
      store.flush().catch(() => {});
    } catch (_) { /* Keep the in-memory dismissal for this session. */ }
  }
}

export const overallRecommendationPreference = new OverallRecommendationPreference();
