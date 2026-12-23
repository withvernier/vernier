import type {
  RAGFolderFile,
  RAGFolderPath,
  RAGFolderUpload,
} from "@/api/desk/rag";

export const NATIVE_FOLDER_DROP_EVENT = "vernier:folder-drop";

export interface FolderDropLimits {
  maxFiles: number;
  maxFileBytes: number;
  maxTotalBytes: number;
}

export const DEFAULT_FOLDER_DROP_LIMITS: Readonly<FolderDropLimits> =
  Object.freeze({
    maxFiles: 100,
    maxFileBytes: 64 * 1024,
    // Leave room for base64 expansion and JSON metadata under Desk's 128 KiB body limit.
    maxTotalBytes: 80 * 1024,
  });

export class FolderDropLimitError extends Error {
  constructor(
    readonly limit: keyof FolderDropLimits,
    readonly maximum: number,
  ) {
    super(`Folder upload exceeds ${limit} (${maximum}).`);
    this.name = "FolderDropLimitError";
  }
}

const excludedDirectories = new Set([
  ".git",
  ".worktrees",
  "node_modules",
  "dist",
  "build",
  "target",
]);
const binaryExtensions = new Set(
  "7z a avi bin bz2 class dll dmg doc docx dylib exe gif gz ico jar jpeg jpg mov mp3 mp4 o otf pdf png so tar ttf wasm webm webp woff woff2 xls xlsx xz zip".split(
    " ",
  ),
);

type DropItem = Pick<DataTransferItem, "kind" | "getAsFile"> &
  Partial<Pick<DataTransferItem, "webkitGetAsEntry">>;

interface FolderDropTransfer {
  items?: ArrayLike<DropItem>;
  files: ArrayLike<File>;
}

type DropEntry = FileSystemEntry | File;

export function readNativeFolderDrop(event: Event): RAGFolderPath | null {
  if (event.type !== NATIVE_FOLDER_DROP_EVENT) return null;
  const detail: unknown = (event as CustomEvent<unknown>).detail;
  const fields =
    detail && typeof detail === "object"
      ? (detail as { root_path?: unknown; path?: unknown })
      : undefined;
  const root = fields ? (fields.root_path ?? fields.path) : detail;
  if (
    typeof root !== "string" ||
    !root.startsWith("/") ||
    hasControlCharacter(root) ||
    root.split("/").some((part) => part === "." || part === "..")
  ) {
    return null;
  }
  return { root_path: root };
}

/** The native picker delivers its selection through NATIVE_FOLDER_DROP_EVENT. */
export function requestNativeFolderPicker(
  host: { webkit?: unknown } | undefined = typeof window === "undefined"
    ? undefined
    : window,
): boolean {
  const webkit = host?.webkit as
    | {
        messageHandlers?: {
          vernierFolderPicker?: { postMessage?: (action: string) => void };
        };
      }
    | undefined;
  const picker = webkit?.messageHandlers?.vernierFolderPicker;
  if (typeof picker?.postMessage !== "function") return false;
  picker.postMessage("open");
  return true;
}

/** Call from the drop handler so the browser still grants access to the data store. */
export async function collectDroppedFiles(
  transfer: FolderDropTransfer,
  limits?: Partial<FolderDropLimits>,
): Promise<RAGFolderUpload> {
  const entries: DropEntry[] = [];
  for (const item of Array.from(transfer.items ?? [])) {
    if (item.kind !== "file") continue;
    const entry = item.webkitGetAsEntry?.() ?? item.getAsFile();
    if (entry) entries.push(entry);
  }
  if (!entries.length) return collectPickedFiles(transfer.files, limits);

  const upload = new FolderUpload(limits);
  for (const entry of entries) {
    if ("isDirectory" in entry) {
      await walkEntry(entry, [], upload);
    } else {
      await addPickedFile(entry, upload);
    }
  }
  return { files: upload.files };
}

/** Accepts FileList from a webkitdirectory input or a regular file picker. */
export async function collectPickedFiles(
  files: ArrayLike<File>,
  limits?: Partial<FolderDropLimits>,
): Promise<RAGFolderUpload> {
  const upload = new FolderUpload(limits);
  for (const file of Array.from(files)) {
    await addPickedFile(file, upload);
  }
  return { files: upload.files };
}

async function addPickedFile(file: File, upload: FolderUpload): Promise<void> {
  const parts = file.webkitRelativePath
    ? file.webkitRelativePath.split("/")
    : [file.name];
  if (
    parts.every(isSafeSegment) &&
    !parts.slice(0, -1).some(isExcludedDirectory)
  ) {
    await upload.add(file, parts.join("/"));
  }
}

async function walkEntry(
  entry: FileSystemEntry,
  parents: string[],
  upload: FolderUpload,
): Promise<void> {
  if (!isSafeSegment(entry.name)) return;
  const parts = [...parents, entry.name];
  if (entry.isDirectory) {
    if (isExcludedDirectory(entry.name)) return;
    const reader = (entry as FileSystemDirectoryEntry).createReader();
    // Chromium can return a directory in batches, even when a batch has fewer than 100 entries.
    while (true) {
      const batch = await new Promise<FileSystemEntry[]>((resolve, reject) => {
        reader.readEntries(resolve, reject);
      });
      if (!batch.length) break;
      for (const child of batch) await walkEntry(child, parts, upload);
    }
  } else if (entry.isFile && !isExcludedFile(entry.name)) {
    const file = await new Promise<File>((resolve, reject) => {
      (entry as FileSystemFileEntry).file(resolve, reject);
    });
    await upload.add(file, parts.join("/"));
  }
}

class FolderUpload {
  readonly files: RAGFolderFile[] = [];
  private readonly paths = new Set<string>();
  private readonly limits: FolderDropLimits;
  private totalBytes = 0;

  constructor(limits?: Partial<FolderDropLimits>) {
    this.limits = { ...DEFAULT_FOLDER_DROP_LIMITS, ...limits };
    for (const [name, value] of Object.entries(this.limits)) {
      if (!Number.isSafeInteger(value) || value <= 0) {
        throw new RangeError(`Invalid folder upload limit: ${name}.`);
      }
    }
  }

  async add(file: File, path: string): Promise<void> {
    const name = path.slice(path.lastIndexOf("/") + 1);
    if (isExcludedFile(name)) return;
    this.checkLimit("maxFileBytes", file.size);

    const bytes = new Uint8Array(await file.arrayBuffer());
    if (!isText(bytes)) return;

    if (this.paths.has(path))
      throw new Error(`Duplicate folder upload path: ${path}`);
    this.checkLimit("maxFiles", this.files.length + 1);
    this.checkLimit("maxTotalBytes", this.totalBytes + bytes.length);
    this.files.push({ path, content_base64: encodeBase64(bytes) });
    this.paths.add(path);
    this.totalBytes += bytes.length;
  }

  private checkLimit(limit: keyof FolderDropLimits, value: number): void {
    if (value > this.limits[limit])
      throw new FolderDropLimitError(limit, this.limits[limit]);
  }
}

function isSafeSegment(name: string): boolean {
  return (
    !!name &&
    name !== "." &&
    name !== ".." &&
    !name.includes("/") &&
    !name.includes("\\") &&
    !/^[a-z]:/i.test(name) &&
    !hasControlCharacter(name)
  );
}

function hasControlCharacter(value: string): boolean {
  return /\p{Cc}/u.test(value);
}

function isExcludedDirectory(name: string): boolean {
  return excludedDirectories.has(name.toLowerCase());
}

function isExcludedFile(name: string): boolean {
  const lower = name.toLowerCase();
  const extension = lower.slice(lower.lastIndexOf(".") + 1);
  // Match the native scanner's exclusions for credential and metadata filenames.
  return (
    lower === ".git" ||
    lower === ".ds_store" ||
    lower === ".env" ||
    lower.startsWith(".env.") ||
    lower.includes("token") ||
    [".key", ".pem", ".p12", ".jks"].some((suffix) => lower.endsWith(suffix)) ||
    (lower.includes(".") && binaryExtensions.has(extension))
  );
}

function isText(bytes: Uint8Array): boolean {
  if (
    bytes.some(
      (byte) =>
        (byte < 32 && byte !== 9 && byte !== 10 && byte !== 13) || byte === 127,
    )
  ) {
    return false;
  }
  try {
    new TextDecoder("utf-8", { fatal: true }).decode(bytes);
    return true;
  } catch {
    return false;
  }
}

function encodeBase64(bytes: Uint8Array): string {
  const chunks: string[] = [];
  const chunkSize = 8192;
  for (let offset = 0; offset < bytes.length; offset += chunkSize) {
    chunks.push(
      String.fromCharCode(...bytes.subarray(offset, offset + chunkSize)),
    );
  }
  return btoa(chunks.join(""));
}
