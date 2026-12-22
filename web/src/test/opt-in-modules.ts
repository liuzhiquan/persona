// A simulated live hub for tests of the default-off opt-in modules (recording, health; core/module-host.ts
// `defaultOff`): such a module is on only while the store's connection is online and announces both `modules` and
// `module.<id>`. These tests render a module's page or its sidebar entries directly, without App.tsx connecting the
// module host or a real hello arriving, so they call this before rendering.
import { connectModuleHub, MODULES_FEATURE, moduleFeature } from "../core/module-host";
import { getState, subscribe } from "../lib/store";

/** The hello features a live hub that serves these modules announces: the module marker and each module's flag. */
export function optInModuleFeatures(...ids: string[]): string[] {
  return [MODULES_FEATURE, ...ids.map(moduleFeature)];
}

/**
 * Connects the module host to the store and makes the store state a live online hub announcing `modules` and
 * `module.<id>` for each requested module. Returns the features so a test that later replaces `state.features` can
 * include them again and keep the module on. `loaded` is left as the test had it, so a test that renders the
 * pre-refresh shell keeps that state.
 */
export function optInModules(...ids: string[]): string[] {
  connectModuleHub(getState, subscribe);
  const features = optInModuleFeatures(...ids);
  Object.assign(getState(), { conn: "online", features });
  return features;
}
