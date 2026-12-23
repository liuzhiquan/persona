// Jittered retry delays and per-endpoint exponential backoff for high-frequency list reads.
// Breaks positive-feedback 499 timeout / 503 retry storms while preserving immediate post-write refreshes.
import { ApiError, HubTimeoutError, isAbort, isTransient, jitteredDelay } from "./api";

export { jitteredDelay };

const DEFAULT_BASE_MS = 2_000;
const DEFAULT_MAX_MS = 30_000;
const MAX_EXPONENT = 10;

/** True for transient transport/server overload failures and read timeouts that warrant backoff. */
export function isBackoffFailure(error: unknown): boolean {
  if (isAbort(error)) return false;
  if (error instanceof HubTimeoutError) return true;
  if (isTransient(error)) return true;
  return error instanceof ApiError && error.status === 429;
}

export interface ListBackoffOptions {
  baseMs?: number;
  maxMs?: number;
  now?: () => number;
  random?: () => number;
}

interface BackoffState {
  failures: number;
  until: number;
  lastError: unknown;
}

/** Tracks consecutive timeout/transient failures per endpoint key with capped exponential jittered backoff. */
export class ListBackoff {
  private readonly baseMs: number;
  private readonly maxMs: number;
  private readonly now: () => number;
  private readonly random: () => number;
  private readonly entries = new Map<string, BackoffState>();

  constructor(options: ListBackoffOptions = {}) {
    this.baseMs = options.baseMs ?? DEFAULT_BASE_MS;
    this.maxMs = options.maxMs ?? DEFAULT_MAX_MS;
    this.now = options.now ?? (() => Date.now());
    this.random = options.random ?? (() => Math.random());
  }

  /** Records a failed read. Non-transient errors and aborts return 0 without penalizing the key. */
  recordFailure(key: string, error: unknown): number {
    if (!isBackoffFailure(error)) return 0;
    const failures = (this.entries.get(key)?.failures ?? 0) + 1;
    const raw = Math.min(this.maxMs, this.baseMs * (2 ** Math.min(failures - 1, MAX_EXPONENT)));
    let delay = jitteredDelay(raw, this.random);
    if (error instanceof ApiError && typeof error.retryAfter === "number" && error.retryAfter > 0) {
      delay = Math.max(delay, Math.min(this.maxMs, error.retryAfter * 1_000));
    }
    this.entries.set(key, { failures, until: this.now() + delay, lastError: error });
    return delay;
  }

  /** Clears backoff state for key after a successful read. */
  recordSuccess(key: string): void {
    this.entries.delete(key);
  }

  /** Remaining backoff cooldown in milliseconds for key (0 when ready). */
  remainingMs(key: string): number {
    const entry = this.entries.get(key);
    if (!entry) return 0;
    return Math.max(0, entry.until - this.now());
  }

  /** Most recent backoff-triggering error recorded for key, if still in backoff. */
  lastError(key: string): unknown {
    return this.entries.get(key)?.lastError;
  }

  /** Current consecutive failure count for key. */
  failureCount(key: string): number {
    return this.entries.get(key)?.failures ?? 0;
  }

  /** Clears one key or all keys (used on explicit user refresh, writes, manager switches, and sign-out). */
  reset(key?: string): void {
    if (key === undefined) this.entries.clear();
    else this.entries.delete(key);
  }
}
