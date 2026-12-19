function restoreGlobalDescriptor(
  key: PropertyKey,
  descriptor: PropertyDescriptor | undefined,
): void {
  if (descriptor) {
    Object.defineProperty(globalThis, key, descriptor);
  } else {
    Reflect.deleteProperty(globalThis, key);
  }
}

function isPromiseLike(value: unknown): value is PromiseLike<unknown> {
  return (
    value !== null &&
    (typeof value === "object" || typeof value === "function") &&
    "then" in value &&
    typeof (value as PromiseLike<unknown>).then === "function"
  );
}

export function overrideGlobals(entries: Record<string, unknown>): () => void {
  const saved = Object.keys(entries).map(
    (key) => [key, Object.getOwnPropertyDescriptor(globalThis, key)] as const,
  );
  for (const [key, value] of Object.entries(entries)) {
    Object.defineProperty(globalThis, key, {
      value,
      configurable: true,
      writable: true,
    });
  }
  let restored = false;
  return () => {
    if (restored) return;
    restored = true;
    for (let i = saved.length - 1; i >= 0; i -= 1) {
      const [key, descriptor] = saved[i];
      restoreGlobalDescriptor(key, descriptor);
    }
  };
}

export function withGlobalProperty<T>(key: string, value: unknown, run: () => T): T {
  const restore = overrideGlobals({ [key]: value });
  let deferred = false;
  try {
    const result = run();
    if (isPromiseLike(result)) {
      deferred = true;
      return Promise.resolve(result).finally(restore) as unknown as T;
    }
    return result;
  } finally {
    if (!deferred) restore();
  }
}

export function withWindow<T>(value: unknown, run: () => T): T {
  return withGlobalProperty("window", value, run);
}
