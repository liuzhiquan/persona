// Protocol 2, docs/assistant/voice.md §3.2. Older peers omit the feature or the reply id.
export const PLAYOUT_FEATURE: string = 'playout';
export const PLAYOUT_REPORT_MS: number = 500;

export function parseVoiceReplyId(raw: Object | undefined): number | undefined {
  return typeof raw === 'number' && Number.isSafeInteger(raw) && raw > 0 ? raw : undefined;
}

export function buildVoicePlayoutFrame(replyId: number, playedMs: number): Record<string, Object> {
  const frame: Record<string, Object> = { type: PLAYOUT_FEATURE, reply_id: replyId, played_ms: playedMs };
  return frame;
}

interface RendererSpan {
  start: number;
  end: number;
}

/** The renderer head includes silence, but only the PCM prefix of each write belongs to a reply. */
export class VoiceRendererClock {
  private written: number = 0;
  private played: number = 0;
  private lastMeasuredHead: number = 0;
  private sampledMs: number = 0;
  private usingUptime: boolean = false;
  private measured: boolean = false;
  private spans: RendererSpan[] = [];
  held: boolean = false;

  advance(uptimeMs: number | undefined, framePos: number | undefined, rate: number): void {
    // Re-anchor rather than subtracting timestamps from two different clocks.
    const hasUptime = uptimeMs !== undefined && Number.isFinite(uptimeMs);
    const nowMs = hasUptime && uptimeMs !== undefined ? uptimeMs : Date.now();
    const elapsed = this.usingUptime === hasUptime ? Math.max(0, nowMs - this.sampledMs) : 0;
    this.usingUptime = hasUptime;
    this.sampledMs = nowMs;
    if (this.held) return;
    // Track lastMeasuredHead separately from played so a transient elapsed-time overestimate never
    // causes valid resumed head reads to be rejected; hold played until the real head catches up.
    if (framePos !== undefined && Number.isSafeInteger(framePos) && framePos >= this.lastMeasuredHead && framePos <= this.written) {
      this.lastMeasuredHead = framePos;
      if (framePos > this.played) this.played = framePos;
      this.measured = true;
    } else {
      this.played = Math.min(this.written, this.played + elapsed * rate / 1000);
      this.measured = false;
    }
    this.prune();
  }

  private prune(): void {
    while (this.spans.length > 0 && this.spans[0].end <= this.played) this.spans.shift();
  }

  write(pcmFrames: number, bufferFrames: number, rate: number): void {
    if (pcmFrames > 0) {
      const last = this.spans[this.spans.length - 1];
      if (last && last.end === this.written) {
        last.end += pcmFrames;
      } else {
        const span: RendererSpan = { start: this.written, end: this.written + pcmFrames };
        this.spans.push(span);
      }
    }
    this.written += bufferFrames;
    // Bound drift only for the estimate (3 s JS + 0.5 s renderer in gate.go's 3.5 s budget).
    if (!this.measured) {
      this.played = Math.max(this.played, this.written - Math.max(bufferFrames, rate / 2));
      this.prune();
    }
  }

  pendingFrames(): number {
    let frames = 0;
    for (const span of this.spans) frames += span.end - Math.max(span.start, this.played);
    return frames;
  }
}

/** Track one reply. The shared speaker queue can still contain the tail of the previous reply. */
export class VoicePlayoutTracker {
  private id: number | undefined = undefined;
  private receivedSeconds: number = 0;
  private lastReportedMs: number = -1;

  get active(): boolean { return this.id !== undefined; }
  get hasAudio(): boolean { return this.receivedSeconds > 0; }

  replyId(): number | undefined { return this.id; }

  begin(replyId: number | undefined): void {
    this.reset();
    this.id = parseVoiceReplyId(replyId);
  }

  addAudioSeconds(seconds: number): void {
    if (!this.active || !Number.isFinite(seconds) || seconds <= 0) return;
    this.receivedSeconds += seconds;
  }

  addAudioBytes(byteLength: number, outputRate: number, queuedBefore?: number, queuedAfter?: number): void {
    if (!this.active || !Number.isFinite(byteLength) || byteLength <= 0 ||
      !Number.isFinite(outputRate) || outputRate <= 0) return;
    const before = this.receivedSeconds;
    this.addAudioSeconds(byteLength / (outputRate * 2));
    // Overflow evicts only JS-queued PCM, oldest first. Neither renderer PCM nor heard audio can be evicted.
    if (queuedBefore !== undefined && queuedAfter !== undefined) {
      this.receivedSeconds = Math.min(this.receivedSeconds, Math.max(0, before - queuedBefore) + queuedAfter);
    }
  }

  playedSeconds(pendingSeconds: number): number {
    const finitePending = Number.isFinite(pendingSeconds) ? pendingSeconds : 0;
    return Math.max(0, this.receivedSeconds - Math.max(0, finitePending));
  }

  report(pendingSeconds: number, force: boolean = false): Record<string, Object> | undefined {
    const id = this.id;
    if (id === undefined || (!force && !this.hasAudio)) return undefined;
    const playedMs = Math.round(this.playedSeconds(pendingSeconds) * 1000);
    if (!force && playedMs === this.lastReportedMs) return undefined;
    this.lastReportedMs = playedMs;
    return buildVoicePlayoutFrame(id, playedMs);
  }

  reset(): void {
    this.id = undefined;
    this.receivedSeconds = 0;
    this.lastReportedMs = -1;
  }
}
