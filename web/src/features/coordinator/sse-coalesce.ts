export const SSE_DEBOUNCE_MS = 100;
export const SSE_MAX_WAIT_MS = 250;

type Timer = ReturnType<typeof setTimeout>;

function isPromiseLike(value: unknown): value is PromiseLike<unknown> {
  return typeof (value as PromiseLike<unknown> | null)?.then === "function";
}

export function waitForSSERefreshes(results: unknown[]) {
  const promises = results.filter(isPromiseLike);
  if (promises.length > 0) return Promise.allSettled(promises);
}

export function createSSECoalescer(
  refresh: () => unknown,
  debounceMs = SSE_DEBOUNCE_MS,
  maxWaitMs = SSE_MAX_WAIT_MS,
) {
  let debounceTimer: Timer | undefined;
  let deadlineTimer: Timer | undefined;
  let inFlight = false;
  let ready = false;
  let disposed = false;

  function clearTimers() {
    clearTimeout(debounceTimer);
    clearTimeout(deadlineTimer);
    debounceTimer = undefined;
    deadlineTimer = undefined;
  }

  function finish() {
    inFlight = false;
    if (ready && !disposed) flush();
  }

  function flush() {
    clearTimers();
    ready = true;
    if (inFlight) return;

    ready = false;
    inFlight = true;
    try {
      const work = refresh();
      if (isPromiseLike(work)) {
        void Promise.resolve(work).then(finish, finish);
        return;
      }
    } catch (error) {
      finish();
      throw error;
    }
    finish();
  }

  return {
    schedule() {
      if (disposed || ready) return;
      if (debounceMs <= 0) {
        flush();
        return;
      }
      deadlineTimer ??= setTimeout(flush, maxWaitMs);
      clearTimeout(debounceTimer);
      debounceTimer = setTimeout(flush, debounceMs);
    },
    dispose() {
      disposed = true;
      ready = false;
      clearTimers();
    },
  };
}
