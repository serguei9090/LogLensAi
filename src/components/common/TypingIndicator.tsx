import { StatusRegion } from "@/components/ui/status-region";

/**
 * Professional pulsing dots to indicate AI is working.
 */
export function TypingIndicator() {
  return (
    <StatusRegion variant="unstyled" className="flex items-center gap-1.5 px-1 py-2">
      <div
        aria-hidden="true"
        className="size-1.5 bg-violet-400 rounded-full animate-pulse motion-reduce:animate-none [animation-delay:-0.3s]"
      />
      <div
        aria-hidden="true"
        className="size-1.5 bg-violet-400/70 rounded-full animate-pulse motion-reduce:animate-none [animation-delay:-0.15s]"
      />
      <div
        aria-hidden="true"
        className="size-1.5 bg-violet-400/40 rounded-full animate-pulse motion-reduce:animate-none"
      />
      <span className="sr-only">AI is generating a response</span>
    </StatusRegion>
  );
}
