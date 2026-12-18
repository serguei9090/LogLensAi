import {
  type ReactNode,
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
} from "react";

export type AnnouncePoliteness = "polite" | "assertive";

export interface AnnounceOptions {
  /** Live region politeness. Defaults to "polite". */
  politeness?: AnnouncePoliteness;
  /** Optional key for throttling rapid updates from the same workflow. */
  throttleKey?: string;
  /** Minimum interval in milliseconds between announcements for the same throttleKey. */
  minIntervalMs?: number;
  /** Current percentage (0-100) for milestone-based throttling. */
  milestone?: number;
  /** Percentage step for milestone announcements (default: 25). */
  milestoneStep?: number;
  /** Bypass throttling and announce immediately (e.g., on start, completion, or error). */
  force?: boolean;
}

export interface LiveAnnouncerContextValue {
  announce: (message: string, politenessOrOptions?: AnnouncePoliteness | AnnounceOptions) => void;
  clear: (politeness?: AnnouncePoliteness) => void;
}

interface ThrottleState {
  lastAnnouncedAt: number;
  lastMilestoneBucket: number | null;
}

const NOOP_CONTEXT: LiveAnnouncerContextValue = {
  announce: () => {},
  clear: () => {},
};

const LiveAnnouncerContext = createContext<LiveAnnouncerContextValue>(NOOP_CONTEXT);

const RESET_DELAY_MS = 16;

interface LiveAnnouncerProviderProps {
  readonly children: ReactNode;
}

/**
 * Permanently mounts polite and assertive `sr-only` live regions at the application root.
 * Pre-mounting avoids dropped announcements in VoiceOver, Orca, WKWebView, and WebKitGTK,
 * and shared throttling prevents high-frequency progress updates from flooding screen readers.
 */
export function LiveAnnouncerProvider({ children }: LiveAnnouncerProviderProps) {
  const [politeMessage, setPoliteMessage] = useState("");
  const [assertiveMessage, setAssertiveMessage] = useState("");

  const politeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const assertiveTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const throttleMapRef = useRef<Map<string, ThrottleState>>(new Map());

  useEffect(() => {
    return () => {
      if (politeTimerRef.current !== null) {
        clearTimeout(politeTimerRef.current);
      }
      if (assertiveTimerRef.current !== null) {
        clearTimeout(assertiveTimerRef.current);
      }
    };
  }, []);

  const clear = useCallback((politeness?: AnnouncePoliteness) => {
    if (!politeness || politeness === "polite") {
      if (politeTimerRef.current !== null) {
        clearTimeout(politeTimerRef.current);
        politeTimerRef.current = null;
      }
      setPoliteMessage("");
    }
    if (!politeness || politeness === "assertive") {
      if (assertiveTimerRef.current !== null) {
        clearTimeout(assertiveTimerRef.current);
        assertiveTimerRef.current = null;
      }
      setAssertiveMessage("");
    }
  }, []);

  const announce = useCallback(
    (rawMessage: string, politenessOrOptions?: AnnouncePoliteness | AnnounceOptions) => {
      const message = rawMessage.trim();
      if (!message) {
        return;
      }

      const options: AnnounceOptions =
        typeof politenessOrOptions === "string"
          ? { politeness: politenessOrOptions }
          : (politenessOrOptions ?? {});

      const politeness: AnnouncePoliteness = options.politeness ?? "polite";
      const { throttleKey, minIntervalMs, milestone, milestoneStep = 25, force = false } = options;

      if (throttleKey && !force) {
        const now = Date.now();
        const prev = throttleMapRef.current.get(throttleKey);
        const step = Math.max(1, milestoneStep);
        const clampedMilestone =
          typeof milestone === "number" ? Math.min(100, Math.max(0, Math.round(milestone))) : null;
        const currentBucket =
          clampedMilestone !== null ? Math.floor(clampedMilestone / step) * step : null;

        if (clampedMilestone !== null && currentBucket !== null) {
          const isBoundary = clampedMilestone === 0 || clampedMilestone === 100;
          const bucketChanged = prev === undefined || prev.lastMilestoneBucket !== currentBucket;
          const isExactMilestone = clampedMilestone % step === 0;

          if (!bucketChanged) {
            return;
          }
          if (!isBoundary && !isExactMilestone && prev !== undefined) {
            // Announce when crossing into a new milestone bucket (e.g. 24% -> 27% crosses 25%)
            const prevBucket = prev.lastMilestoneBucket ?? -1;
            if (currentBucket <= prevBucket) {
              return;
            }
          }
        }

        if (
          typeof minIntervalMs === "number" &&
          minIntervalMs > 0 &&
          prev !== undefined &&
          now - prev.lastAnnouncedAt < minIntervalMs
        ) {
          return;
        }

        throttleMapRef.current.set(throttleKey, {
          lastAnnouncedAt: now,
          lastMilestoneBucket: currentBucket,
        });
      } else if (throttleKey && force) {
        const clampedMilestone =
          typeof milestone === "number" ? Math.min(100, Math.max(0, Math.round(milestone))) : null;
        const step = Math.max(1, milestoneStep);
        throttleMapRef.current.set(throttleKey, {
          lastAnnouncedAt: Date.now(),
          lastMilestoneBucket:
            clampedMilestone !== null ? Math.floor(clampedMilestone / step) * step : null,
        });
      }

      const timerRef = politeness === "assertive" ? assertiveTimerRef : politeTimerRef;
      const setMessage = politeness === "assertive" ? setAssertiveMessage : setPoliteMessage;

      if (timerRef.current !== null) {
        clearTimeout(timerRef.current);
      }

      // Brief text-clear reset ensures WKWebView, WebKitGTK, and VoiceOver re-announce
      // even when the same status text repeats.
      setMessage("");
      timerRef.current = setTimeout(() => {
        setMessage(message);
        timerRef.current = null;
      }, RESET_DELAY_MS);
    },
    [],
  );

  const contextValue = useMemo<LiveAnnouncerContextValue>(
    () => ({ announce, clear }),
    [announce, clear],
  );

  return (
    <LiveAnnouncerContext.Provider value={contextValue}>
      {children}
      <div
        // biome-ignore lint/a11y/useSemanticElements: persistent ARIA status live region per WCAG 2.2 SC 4.1.3 (ARIA22)
        role="status"
        aria-live="polite"
        aria-atomic="true"
        data-testid="live-announcer-polite"
        className="sr-only"
      >
        {politeMessage}
      </div>
      <div
        role="alert"
        aria-live="assertive"
        aria-atomic="true"
        data-testid="live-announcer-assertive"
        className="sr-only"
      >
        {assertiveMessage}
      </div>
    </LiveAnnouncerContext.Provider>
  );
}

/**
 * Hook to announce polite or assertive messages via the root `LiveAnnouncerProvider`.
 * Safely falls back to a no-op outside a provider (e.g., isolated component tests).
 */
export function useAnnounce(): LiveAnnouncerContextValue {
  return useContext(LiveAnnouncerContext);
}
