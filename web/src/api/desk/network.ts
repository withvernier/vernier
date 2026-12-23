import { t } from "@/lib/i18n";

export class DeskConnectionError extends TypeError {
  constructor(cause: unknown) {
    super(t("header.fallbackTitle"), { cause });
    this.name = "DeskConnectionError";
  }
}

// A fetch TypeError may also mean invalid request options. Only handle known
// transport failures, never arbitrary application errors or cancelled requests.
function isConnectionLoss(error: unknown): boolean {
  if (error instanceof DOMException) return error.name === "NetworkError";
  return error instanceof TypeError && [
    "Load failed",
    "Failed to fetch",
    "NetworkError when attempting to fetch resource.",
    "Network connection lost.",
  ].includes(error.message);
}

function waitForRetry(delay: number, signal?: AbortSignal | null): Promise<void> {
  return new Promise((resolve, reject) => {
    signal?.throwIfAborted();
    const timer = setTimeout(() => {
      signal?.removeEventListener("abort", cancel);
      resolve();
    }, delay);
    function cancel() {
      clearTimeout(timer);
      reject(signal?.reason);
    }
    signal?.addEventListener("abort", cancel, { once: true });
  });
}

const readBackoffMs = [300, 1_000];

export async function withDeskRecovery<T>(
  request: () => Promise<T>,
  canRetryRead: () => boolean,
  signal?: AbortSignal | null,
): Promise<T> {
  for (let attempt = 0; ; attempt++) {
    signal?.throwIfAborted();
    try {
      return await request();
    } catch (error) {
      signal?.throwIfAborted();
      if (!isConnectionLoss(error)) throw error;
      const delay = readBackoffMs[attempt];
      if (delay === undefined || !canRetryRead()) throw new DeskConnectionError(error);
      await waitForRetry(delay + Math.random() * 100, signal);
      // The project or account can change while the web view is offline.
      if (!canRetryRead()) throw new DeskConnectionError(error);
    }
  }
}

// Preserve TanStack's normal browser retry budget for unrelated queries.
export function retryDeskQuery(failureCount: number, error: unknown): boolean {
  return !(error instanceof DeskConnectionError) && failureCount < 3;
}
