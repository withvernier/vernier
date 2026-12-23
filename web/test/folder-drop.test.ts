import { describe, expect, it } from "bun:test";
import {
  postRAGIngestDocs,
  postRAGIngestFolder,
  postRAGIngestPackages,
  postRAGSyncDocs,
} from "@/api/desk/rag";
import {
  collectDroppedFiles,
  collectPickedFiles,
  FolderDropLimitError,
  NATIVE_FOLDER_DROP_EVENT,
  readNativeFolderDrop,
  requestNativeFolderPicker,
} from "@/lib/folder-drop";

function pickedFile(path: string, content: BlobPart): File {
  const file = new File([content], path.split("/").at(-1)!);
  Object.defineProperty(file, "webkitRelativePath", { value: path });
  return file;
}

function fileEntry(file: File, onRead?: () => void): FileSystemFileEntry {
  return {
    name: file.name,
    isFile: true,
    isDirectory: false,
    file(read: (file: File) => void) {
      onRead?.();
      read(file);
    },
  } as unknown as FileSystemFileEntry;
}

function directoryEntry(
  name: string,
  batches: FileSystemEntry[][],
  onOpen?: () => void,
) {
  let batch = 0;
  const entry = {
    isFile: false,
    isDirectory: true,
    name,
    createReader() {
      onOpen?.();
      return {
        readEntries(read: (entries: FileSystemEntry[]) => void) {
          queueMicrotask(() => read(batches[batch++] ?? []));
        },
      };
    },
  } as unknown as FileSystemDirectoryEntry;
  return { entry, reads: () => batch };
}

function decode(content: string): string {
  return new TextDecoder().decode(
    Uint8Array.from(atob(content), (c) => c.charCodeAt(0)),
  );
}

function nativeDrop(detail: unknown): Event {
  return new CustomEvent(NATIVE_FOLDER_DROP_EVENT, { detail });
}

describe("browser folder drop", () => {
  it("captures all drag entries synchronously, walks every batch, and preserves relative paths", async () => {
    const first = fileEntry(new File(["# Путеводитель"], "guide.md"));
    const second = fileEntry(new File(["reference"], "reference.txt"));
    const docs = directoryEntry("docs", [[first], [second]]);
    const root = directoryEntry("repo", [[docs.entry]]);
    const loose = fileEntry(new File(["notes"], "note.md"));
    let readable = true;
    const dragItem = (entry: FileSystemEntry) => ({
      kind: "file",
      webkitGetAsEntry: () => (readable ? entry : null),
      getAsFile: () => null,
    });

    const upload = collectDroppedFiles({
      items: [dragItem(root.entry), dragItem(loose)],
      files: [],
    });
    readable = false;
    const { files } = await upload;
    expect(docs.reads()).toBe(3);
    expect(
      files.map((file) => [file.path, decode(file.content_base64)]),
    ).toEqual([
      ["repo/docs/guide.md", "# Путеводитель"],
      ["repo/docs/reference.txt", "reference"],
      ["note.md", "notes"],
    ]);
  });

  it("does not enter ignored directories or open known binary files", async () => {
    const opened: string[] = [];
    const ignored = [".git", "node_modules", "dist"].map((name) =>
      directoryEntry(name, [], () => opened.push(name)),
    );
    const binary = fileEntry(new File(["dummy binary"], "app.exe"), () =>
      opened.push("app.exe"),
    );
    const text = fileEntry(new File(["body"], "readme.md"));
    const root = directoryEntry("repo", [
      [...ignored.map((dir) => dir.entry), binary, text],
    ]);

    const upload = await collectDroppedFiles({
      items: [
        {
          kind: "file",
          webkitGetAsEntry: () => root.entry,
          getAsFile: () => null,
        },
      ],
      files: [],
    });
    expect(upload).toEqual({
      files: [{ path: "repo/readme.md", content_base64: "Ym9keQ==" }],
    });
    expect(opened).toEqual([]);
  });

  it("falls back to file items and the flat file list when entries are unavailable", async () => {
    const file = new File(["text"], "notes");
    const expected = { files: [{ path: "notes", content_base64: "dGV4dA==" }] };
    const upload = await collectDroppedFiles({
      items: [
        {
          kind: "string",
          getAsFile: () => {
            throw new Error("Non-file item was read");
          },
        },
        { kind: "file", webkitGetAsEntry: () => null, getAsFile: () => file },
      ],
      files: [file],
    });
    expect(upload).toEqual(expected);
    expect(await collectDroppedFiles({ files: [file] })).toEqual(expected);
  });

  it("propagates read failures from the directory reader", async () => {
    const failure = new DOMException("Directory disappeared", "NotFoundError");
    const entry = {
      name: "docs",
      isDirectory: true,
      createReader: () => ({
        readEntries: (_read: unknown, reject: (error: DOMException) => void) =>
          reject(failure),
      }),
    } as unknown as FileSystemDirectoryEntry;
    const result = await collectDroppedFiles({
      items: [
        { kind: "file", webkitGetAsEntry: () => entry, getAsFile: () => null },
      ],
      files: [],
    }).catch((error: unknown) => error);
    expect(result).toBe(failure);
  });
});

describe("browser folder picker", () => {
  it("filters excluded directories, unsafe paths, scanner exclusions, and binary contents", async () => {
    const longText = "文".repeat(4_000);
    const { files } = await collectPickedFiles([
      pickedFile("repo/docs/readme.MD", longText),
      pickedFile("repo/.git/config", "ignored"),
      pickedFile("repo/node_modules/package/readme.md", "ignored"),
      pickedFile("repo/docs/dist/out.md", "ignored"),
      pickedFile("repo/docs/.env.local", "ignored"),
      pickedFile("repo/docs/file.png", "ignored"),
      pickedFile(
        "repo/docs/looks-like-text.md",
        new Uint8Array([0x61, 0, 0x62]),
      ),
      pickedFile("repo/docs/bad-encoding.txt", new Uint8Array([0x80])),
      pickedFile("repo/../outside.txt", "ignored"),
      pickedFile("repo/docs\\counterfeit.txt", "ignored"),
      pickedFile("/root/outside.txt", "ignored"),
      pickedFile("other/empty.txt", ""),
    ]);
    expect(
      files.map((file) => [file.path, decode(file.content_base64)]),
    ).toEqual([
      ["repo/docs/readme.MD", longText],
      ["other/empty.txt", ""],
    ]);
  });

  it("accepts files at the limits and rejects batches that exceed count or total bytes", async () => {
    const files = [
      pickedFile("root/a.md", "ab"),
      pickedFile("root/b.md", "cd"),
    ];
    const accepted = await collectPickedFiles(files, {
      maxFiles: 2,
      maxFileBytes: 2,
      maxTotalBytes: 4,
    });
    expect(accepted.files).toHaveLength(2);
    const countError = await collectPickedFiles(files, { maxFiles: 1 }).catch(
      (error: unknown) => error,
    );
    expect(countError).toBeInstanceOf(FolderDropLimitError);
    expect((countError as FolderDropLimitError).limit).toBe("maxFiles");

    const sizeError = await collectPickedFiles(files, {
      maxTotalBytes: 3,
    }).catch((error: unknown) => error);
    expect(sizeError).toBeInstanceOf(FolderDropLimitError);
    expect((sizeError as FolderDropLimitError).limit).toBe("maxTotalBytes");
  });

  it("rejects oversized files before reading their bytes", async () => {
    const file = pickedFile("root/large.md", "large");
    Object.defineProperty(file, "arrayBuffer", {
      value: () => {
        throw new Error("Oversized file was read");
      },
    });
    const error = await collectPickedFiles([file], { maxFileBytes: 4 }).catch(
      (error: unknown) => error,
    );
    expect(error).toBeInstanceOf(FolderDropLimitError);
    expect((error as FolderDropLimitError).limit).toBe("maxFileBytes");
  });

  it("rejects duplicate upload paths across selected entries", async () => {
    const result = await collectPickedFiles([
      pickedFile("root/readme.md", "one"),
      pickedFile("root/readme.md", "two"),
    ]).catch((error: unknown) => error);
    expect(result).toBeInstanceOf(Error);
    expect((result as Error).message).toContain(
      "Duplicate folder upload path: root/readme.md",
    );
  });
});

describe("native folder bridge", () => {
  it("returns the absolute root path exactly as selected", () => {
    expect(
      readNativeFolderDrop(nativeDrop({ path: "/Users/me/my notes " })),
    ).toEqual({
      root_path: "/Users/me/my notes ",
    });
    expect(readNativeFolderDrop(nativeDrop("/Volumes/docs"))).toEqual({
      root_path: "/Volumes/docs",
    });
    expect(
      readNativeFolderDrop(nativeDrop({ root_path: "/Volumes/spec" })),
    ).toEqual({ root_path: "/Volumes/spec" });
  });

  it("ignores malformed events and non-absolute paths", () => {
    for (const detail of [
      null,
      {},
      5,
      "docs",
      "file:///docs",
      "/a/../b",
      "/a\0b",
    ]) {
      expect(readNativeFolderDrop(nativeDrop(detail))).toBeNull();
    }
    expect(
      readNativeFolderDrop(
        new CustomEvent("drop", { detail: "/Volumes/docs" }),
      ),
    ).toBeNull();
  });

  it("opens the native folder picker when installed and signals browser fallback otherwise", () => {
    expect(requestNativeFolderPicker({})).toBe(false);
    const actions: string[] = [];
    expect(
      requestNativeFolderPicker({
        webkit: {
          messageHandlers: {
            vernierFolderPicker: {
              postMessage: (action: string) => actions.push(action),
            },
          },
        },
      }),
    ).toBe(true);
    expect(actions).toEqual(["open"]);
  });
});

it("posts all ingest operations with the expected JSON for native and browser folders", async () => {
  const originalFetch = globalThis.fetch;
  const calls: unknown[] = [];
  globalThis.fetch = (async (input, init) => {
    calls.push([
      input,
      init?.method,
      new Headers(init?.headers).get("Content-Type"),
      JSON.parse(String(init?.body)),
    ]);
    return Response.json({ indexed_docs: 1 });
  }) as typeof fetch;
  try {
    const response = await postRAGIngestDocs({
      url: "https://example.test/docs",
    });
    expect(response.indexed_docs).toBe(1);
    await postRAGSyncDocs({ source_key: "example" });
    await postRAGIngestPackages();
    const native = readNativeFolderDrop(nativeDrop({ path: "/Users/me/docs" }));
    if (!native) throw new Error("Missing native folder");
    await postRAGIngestFolder(native);
    await postRAGIngestFolder(
      await collectPickedFiles([pickedFile("docs/guide.md", "hello")]),
    );

    expect(calls).toEqual([
      [
        "/api/rag/ingest/docs",
        "POST",
        "application/json",
        { url: "https://example.test/docs" },
      ],
      [
        "/api/rag/sync/docs",
        "POST",
        "application/json",
        { source_key: "example" },
      ],
      ["/api/rag/ingest/packages", "POST", "application/json", {}],
      [
        "/api/rag/ingest/folder",
        "POST",
        "application/json",
        { root_path: "/Users/me/docs" },
      ],
      [
        "/api/rag/ingest/folder",
        "POST",
        "application/json",
        {
          files: [{ path: "docs/guide.md", content_base64: "aGVsbG8=" }],
        },
      ],
    ]);
  } finally {
    globalThis.fetch = originalFetch;
  }
});
