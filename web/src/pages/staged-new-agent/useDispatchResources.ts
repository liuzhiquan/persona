// Dispatch-consistent machine resource snapshot hook used by the staged New Agent computer selector.
import { useCallback, useEffect, useRef, useState, useSyncExternalStore } from "react";
import { api, ApiError, credentialOwner, errorText, isAbort, subscribeCredentialOwner } from "../../lib/api";
import type { MachineResources } from "../../lib/machine-resources";
import {
  parsePlacementRecommendResponse,
  type PlacementLoadState,
  type PlacementLoadStatus,
} from "../../lib/placement-recommend";

/** Dispatch-consistent machine resource snapshot used only by the staged New Agent computer picker. */
export interface DispatchMachineResources extends MachineResources {
  auto_machine_id: string;
  hub_fallback: boolean;
}

/** Validates a dispatch resource answer; older hubs without its identifying fields stay unsupported. */
export function parseDispatchMachineResources(raw: unknown): DispatchMachineResources | null {
  if (!raw || typeof raw !== "object") return null;
  const rec = raw as Record<string, unknown>;
  if (!Array.isArray(rec.machines)) return null;
  const hasDispatchFields = typeof rec.auto_machine_id === "string" || Array.isArray(rec.recommendations);
  if (!hasDispatchFields) return null;
  const parsed = parsePlacementRecommendResponse({
    recommendations: Array.isArray(rec.recommendations) ? rec.recommendations : [],
  });
  return {
    complete: typeof rec.complete === "boolean" ? rec.complete : undefined,
    excluded_count: typeof rec.excluded_count === "number" ? rec.excluded_count : undefined,
    machines: rec.machines,
    recommendations: parsed?.recommendations ?? [],
    auto_machine_id: typeof rec.auto_machine_id === "string" ? rec.auto_machine_id : "",
    hub_fallback: rec.hub_fallback === true,
  };
}

async function fetchDispatchMachineResources(
  opts: { headers?: Record<string, string>; signal?: AbortSignal } = {},
): Promise<DispatchMachineResources | null> {
  const raw = await api<unknown>("/assistant/machine-resources?for_dispatch=1", {
    headers: opts.headers,
    signal: opts.signal,
  });
  return parseDispatchMachineResources(raw);
}

function dispatchHeadersKey(headers?: Record<string, string>): string {
  if (!headers) return "";
  return JSON.stringify(Object.entries(headers).sort(([a], [b]) => a.localeCompare(b)));
}

/** Dispatch-aligned machine resources with credential/sequence fencing and graceful fallback. */
export function useDispatchMachineResources(
  opts: { enabled?: boolean; headers?: Record<string, string> } = {},
): PlacementLoadState<DispatchMachineResources> {
  const credential = useSyncExternalStore(subscribeCredentialOwner, credentialOwner, credentialOwner);
  const enabled = opts.enabled !== false;
  const hKey = dispatchHeadersKey(opts.headers);
  const [reload, setReload] = useState(0);
  const activeKey = enabled ? `${hKey}|${credential}#${reload}` : "";
  const [state, setState] = useState<{ key: string; status: PlacementLoadStatus; data: DispatchMachineResources | null; error: string }>({
    key: "",
    status: "idle",
    data: null,
    error: "",
  });
  const seqRef = useRef(0);
  const headersRef = useRef(opts.headers);
  headersRef.current = opts.headers;

  const retry = useCallback(() => setReload((n) => n + 1), []);

  useEffect(() => {
    if (!activeKey) return;
    const seq = ++seqRef.current;
    const owner = credentialOwner();
    const controller = new AbortController();
    const headers = headersRef.current;

    void fetchDispatchMachineResources({ headers, signal: controller.signal })
      .then((parsed) => {
        if (controller.signal.aborted || seq !== seqRef.current || owner !== credentialOwner()) return;
        if (!parsed) {
          setState({ key: activeKey, status: "unavailable", data: null, error: "" });
          return;
        }
        setState({ key: activeKey, status: "ready", data: parsed, error: "" });
      })
      .catch((err) => {
        if (controller.signal.aborted || isAbort(err) || seq !== seqRef.current || owner !== credentialOwner()) return;
        if (err instanceof ApiError && (err.status === 401 || err.status === 403 || err.status === 404)) {
          setState({ key: activeKey, status: "unavailable", data: null, error: "" });
          return;
        }
        setState({ key: activeKey, status: "error", data: null, error: errorText(err) });
      });

    return () => controller.abort();
  }, [activeKey]);

  if (!activeKey) return { status: "idle", data: null, error: "", retry };
  if (state.key !== activeKey) return { status: "loading", data: null, error: "", retry };
  return { status: state.status, data: state.data, error: state.error, retry };
}
