import * as React from "react";
import { FolderOpen, Package, RefreshCw, Upload } from "lucide-react";
import { toast } from "sonner";
import {
  postRAGIngestDocs,
  postRAGIngestFolder,
  postRAGIngestPackages,
  postRAGSyncDocs,
  type RAGAuthority,
  type RAGCreateSourcePayload,
  type RAGIngestResponse,
  type RAGTrust,
} from "@/api/desk/rag";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { SmoothCollapse } from "@/components/ui/smooth-collapse";
import {
  collectDroppedFiles,
  collectPickedFiles,
  NATIVE_FOLDER_DROP_EVENT,
  readNativeFolderDrop,
  requestNativeFolderPicker,
} from "@/lib/folder-drop";
import { type Locale, t, useLocale } from "@/lib/i18n";

const selectCls =
  "h-8 rounded-lg border border-border bg-surface px-2.5 text-[12px] text-foreground outline-none focus:border-border-strong";

export function RAGAddSourceForm({ open, submitting, onSubmit, onCancel }: {
  open: boolean; submitting: boolean;
  onSubmit: (payload: RAGCreateSourcePayload) => Promise<boolean>; onCancel: () => void;
}) {
  const [sourceKey, setSourceKey] = React.useState("");
  const [title, setTitle] = React.useState("");
  const [rootPath, setRootPath] = React.useState("");
  const [authority, setAuthority] = React.useState<RAGAuthority>(2);
  const [trust, setTrust] = React.useState<RAGTrust>("trusted");

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!sourceKey.trim() || !title.trim() || !rootPath.trim()) return;
    if (await onSubmit({ source_key: sourceKey, title, root_path: rootPath, authority, trust })) {
      setSourceKey("");
      setTitle("");
      setRootPath("");
      setAuthority(2);
      setTrust("trusted");
    }
  };

  return (
    <SmoothCollapse open={open}>
      <form onSubmit={handleSubmit} data-rag-add-form="true" className="space-y-2.5 rounded-xl border border-border bg-surface-subtle/50 p-3">
        <div className="text-[11.5px] font-semibold text-foreground">{t("rag.addSourceHeading")}</div>
        <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
          <Input value={sourceKey} onChange={(e) => setSourceKey(e.target.value)} placeholder={t("rag.sourceKeyPlaceholder")} aria-label={t("rag.sourceKeyAria")} className="h-8 font-mono text-[12px]" required />
          <Input value={title} onChange={(e) => setTitle(e.target.value)} placeholder={t("rag.sourceTitlePlaceholder")} aria-label={t("rag.sourceTitlePlaceholder")} className="h-8 text-[12px]" required />
        </div>
        <Input value={rootPath} onChange={(e) => setRootPath(e.target.value)} placeholder={t("rag.rootPathPlaceholder")} aria-label={t("rag.rootPathAria")} className="h-8 font-mono text-[12px]" required />
        <div className="flex flex-wrap items-center gap-2">
          <select aria-label={t("rag.authorityAria")} value={authority} onChange={(e) => setAuthority(Number(e.target.value) as RAGAuthority)} className={selectCls}>
            {([1, 2, 3, 4] as const).map((lvl) => <option key={lvl} value={lvl}>{t(`rag.auth${lvl}Option`)}</option>)}
          </select>
          <select aria-label={t("rag.trustAria")} value={trust} onChange={(e) => setTrust(e.target.value as RAGTrust)} className={selectCls}>
            <option value="trusted">trusted</option>
            <option value="untrusted">untrusted</option>
          </select>
          <div className="ml-auto flex items-center gap-1.5">
            <Button type="button" variant="ghost" size="xs" onClick={onCancel} disabled={submitting}>{t("common.cancel")}</Button>
            <Button variant="primary" size="xs" type="submit" disabled={submitting || !sourceKey.trim() || !title.trim() || !rootPath.trim()}>{t("rag.connectBtn")}</Button>
          </div>
        </div>
      </form>
    </SmoothCollapse>
  );
}


const INGEST_COPY = {
  en: {
    drop: "Drop folders or files to index",
    pickFolder: "Choose folder",
    pickFiles: "Choose files",
    website: "Documentation website URL",
    scrape: "Index website",
    syncSites: "Reindex websites",
    syncPackages: "Sync package docs",
    presets: "Connect a project folder",
    invalidUrl: "Enter an HTTP or HTTPS documentation URL.",
    emptyUpload: "No supported text files found.",
    success: "Knowledge sources updated",
    error: "Could not index knowledge sources",
  },
  ru: {
    drop: "Перетащите папки или файлы для индексации",
    pickFolder: "Выбрать папку",
    pickFiles: "Выбрать файлы",
    website: "URL сайта документации",
    scrape: "Индексировать сайт",
    syncSites: "Переиндексировать сайты",
    syncPackages: "Синхронизировать документацию пакетов",
    presets: "Подключить папку проекта",
    invalidUrl: "Введите HTTP- или HTTPS-адрес сайта документации.",
    emptyUpload: "Поддерживаемые текстовые файлы не найдены.",
    success: "Источники знаний обновлены",
    error: "Не удалось индексировать источники знаний",
  },
  de: {
    drop: "Ordner oder Dateien zum Indexieren ablegen",
    pickFolder: "Ordner auswählen",
    pickFiles: "Dateien auswählen",
    website: "URL der Dokumentationswebsite",
    scrape: "Website indexieren",
    syncSites: "Websites neu indexieren",
    syncPackages: "Paketdokumentation synchronisieren",
    presets: "Projektordner verbinden",
    invalidUrl: "Geben Sie eine HTTP- oder HTTPS-Adresse der Dokumentation ein.",
    emptyUpload: "Keine unterstützten Textdateien gefunden.",
    success: "Wissensquellen aktualisiert",
    error: "Wissensquellen konnten nicht indexiert werden",
  },
  es: {
    drop: "Suelta carpetas o archivos para indexarlos",
    pickFolder: "Elegir carpeta",
    pickFiles: "Elegir archivos",
    website: "URL del sitio de documentación",
    scrape: "Indexar sitio",
    syncSites: "Reindexar sitios",
    syncPackages: "Sincronizar documentación de paquetes",
    presets: "Conectar una carpeta del proyecto",
    invalidUrl: "Introduce una URL HTTP o HTTPS de la documentación.",
    emptyUpload: "No se encontraron archivos de texto compatibles.",
    success: "Fuentes de conocimiento actualizadas",
    error: "No se pudieron indexar las fuentes de conocimiento",
  },
  fr: {
    drop: "Déposez des dossiers ou des fichiers à indexer",
    pickFolder: "Choisir un dossier",
    pickFiles: "Choisir des fichiers",
    website: "URL du site de documentation",
    scrape: "Indexer le site",
    syncSites: "Réindexer les sites",
    syncPackages: "Synchroniser la documentation des paquets",
    presets: "Connecter un dossier du projet",
    invalidUrl: "Saisissez une URL HTTP ou HTTPS de la documentation.",
    emptyUpload: "Aucun fichier texte compatible trouvé.",
    success: "Sources de connaissances mises à jour",
    error: "Impossible d’indexer les sources de connaissances",
  },
  ja: {
    drop: "フォルダーやファイルをドロップしてインデックスに追加",
    pickFolder: "フォルダーを選択",
    pickFiles: "ファイルを選択",
    website: "ドキュメントサイトのURL",
    scrape: "サイトをインデックスに追加",
    syncSites: "サイトを再インデックス",
    syncPackages: "パッケージのドキュメントを同期",
    presets: "プロジェクトフォルダーを接続",
    invalidUrl: "ドキュメントのHTTPまたはHTTPSのURLを入力してください。",
    emptyUpload: "対応するテキストファイルが見つかりませんでした。",
    success: "ナレッジソースを更新しました",
    error: "ナレッジソースをインデックスに追加できませんでした",
  },
  ko: {
    drop: "폴더나 파일을 놓아 색인에 추가",
    pickFolder: "폴더 선택",
    pickFiles: "파일 선택",
    website: "문서 사이트 URL",
    scrape: "사이트 색인 생성",
    syncSites: "사이트 색인 재생성",
    syncPackages: "패키지 문서 동기화",
    presets: "프로젝트 폴더 연결",
    invalidUrl: "문서의 HTTP 또는 HTTPS URL을 입력하세요.",
    emptyUpload: "지원되는 텍스트 파일이 없습니다.",
    success: "지식 소스를 업데이트했습니다",
    error: "지식 소스의 색인을 생성할 수 없습니다",
  },
  "pt-BR": {
    drop: "Solte pastas ou arquivos para indexar",
    pickFolder: "Escolher pasta",
    pickFiles: "Escolher arquivos",
    website: "URL do site de documentação",
    scrape: "Indexar site",
    syncSites: "Reindexar sites",
    syncPackages: "Sincronizar documentação de pacotes",
    presets: "Conectar uma pasta do projeto",
    invalidUrl: "Insira uma URL HTTP ou HTTPS da documentação.",
    emptyUpload: "Nenhum arquivo de texto compatível encontrado.",
    success: "Fontes de conhecimento atualizadas",
    error: "Não foi possível indexar as fontes de conhecimento",
  },
  "zh-CN": {
    drop: "拖放文件夹或文件以建立索引",
    pickFolder: "选择文件夹",
    pickFiles: "选择文件",
    website: "文档网站网址",
    scrape: "索引网站",
    syncSites: "重新索引网站",
    syncPackages: "同步软件包文档",
    presets: "连接项目文件夹",
    invalidUrl: "请输入 HTTP 或 HTTPS 文档网址。",
    emptyUpload: "未找到受支持的文本文件。",
    success: "知识来源已更新",
    error: "无法索引知识来源",
  },
} satisfies Record<Locale, Record<"drop" | "pickFolder" | "pickFiles" | "website" | "scrape" | "syncSites" | "syncPackages" | "presets" | "invalidUrl" | "emptyUpload" | "success" | "error", string>>;

export function useKnowledgeIngest(enabled: boolean, localTools: boolean, onImported: () => void) {
  const [locale] = useLocale();
  const copy = INGEST_COPY[locale];
  const rootRef = React.useRef<HTMLDivElement>(null);
  const nativePickerPending = React.useRef(false);
  const pending = React.useRef(false);
  const dragDepth = React.useRef(0);
  const [busy, setBusy] = React.useState(false);
  const [dragging, setDragging] = React.useState(false);

  const run = React.useCallback(async (action: () => Promise<RAGIngestResponse>) => {
    if (!enabled || pending.current) return false;
    pending.current = true;
    setBusy(true);
    try {
      await action();
      onImported();
      toast.success(copy.success);
      return true;
    } catch (error) {
      toast.error(copy.error, { description: error instanceof Error ? error.message : String(error) });
      return false;
    } finally {
      pending.current = false;
      setBusy(false);
    }
  }, [enabled, copy, onImported]);

  const upload = (collect: () => ReturnType<typeof collectPickedFiles>) => run(async () => {
    const payload = await collect();
    if (!payload.files.length) throw new Error(copy.emptyUpload);
    return postRAGIngestFolder(payload);
  });

  const resetDrag = React.useCallback(() => {
    dragDepth.current = 0;
    setDragging(false);
  }, []);

  React.useEffect(() => {
    if (!enabled) {
      resetDrag();
      return;
    }
    const onNativeDrop = (event: Event) => {
      const wasPicking = nativePickerPending.current;
      nativePickerPending.current = false;
      const root = rootRef.current;
      if (!localTools || !root || (!wasPicking && !root.contains(root.ownerDocument.activeElement))) return;
      const payload = readNativeFolderDrop(event);
      if (payload) {
        resetDrag();
        void run(() => postRAGIngestFolder(payload));
      }
    };
    window.addEventListener("blur", resetDrag);
    window.addEventListener("dragend", resetDrag);
    window.addEventListener(NATIVE_FOLDER_DROP_EVENT, onNativeDrop);
    return () => {
      window.removeEventListener("blur", resetDrag);
      window.removeEventListener("dragend", resetDrag);
      window.removeEventListener(NATIVE_FOLDER_DROP_EVENT, onNativeDrop);
    };
  }, [enabled, localTools, resetDrag, run]);

  const isFileDrag = (event: React.DragEvent) => Array.from(event.dataTransfer.types).includes("Files");
  const allowDrop = (event: React.DragEvent) => {
    if (!event.currentTarget.contains(event.target as Node) || !isFileDrag(event)) return false;
    event.preventDefault();
    event.stopPropagation();
    return true;
  };

  const dropHandlers: React.HTMLAttributes<HTMLDivElement> = enabled ? {
    onDragEnterCapture: (event) => {
      if (!allowDrop(event) || pending.current) return;
      dragDepth.current += 1;
      setDragging(true);
    },
    onDragOverCapture: (event) => {
      if (allowDrop(event)) event.dataTransfer.dropEffect = pending.current ? "none" : "copy";
    },
    onDragLeaveCapture: (event) => {
      if (!isFileDrag(event)) return;
      dragDepth.current = Math.max(0, dragDepth.current - 1);
      if (!dragDepth.current) resetDrag();
    },
    onDropCapture: (event) => {
      if (!allowDrop(event)) return;
      resetDrag();
      void upload(() => collectDroppedFiles(event.dataTransfer));
    },
  } : {};

  return {
    rootRef, copy, busy, dragging, dropHandlers, run,
    pickFiles: (files: FileList) => upload(() => collectPickedFiles(files)),
    pickNative: () => {
      if (!localTools) return false;
      nativePickerPending.current = true;
      if (requestNativeFolderPicker()) return true;
      nativePickerPending.current = false;
      return false;
    },
  };
}

type KnowledgeIngest = ReturnType<typeof useKnowledgeIngest>;

export function KnowledgeDropHighlight({ ingest }: { ingest: KnowledgeIngest }) {
  if (!ingest.dragging) return null;
  return (
    <div
      data-knowledge-drop-highlight="true"
      className="pointer-events-none absolute inset-0 z-30 grid place-items-center rounded-xl border-2 border-dashed border-l1-fg bg-surface/85 p-4"
    >
      <div role="status" className="flex items-center gap-2 rounded-lg bg-surface px-4 py-3 text-sm font-medium text-foreground shadow-sm">
        <Upload className="size-4 text-l1-fg" />
        {ingest.copy.drop}
      </div>
    </div>
  );
}

export function KnowledgeIngestControls({ ingest, localTools }: { ingest: KnowledgeIngest; localTools: boolean }) {
  const [website, setWebsite] = React.useState("");
  const filesRef = React.useRef<HTMLInputElement>(null);
  const folderRef = React.useRef<HTMLInputElement>(null);
  const { busy, copy, run, pickFiles, pickNative } = ingest;

  const onPick = (event: React.ChangeEvent<HTMLInputElement>) => {
    if (event.currentTarget.files?.length) void pickFiles(event.currentTarget.files);
    event.currentTarget.value = "";
  };

  const submitWebsite = (event: React.FormEvent) => {
    event.preventDefault();
    const url = URL.canParse(website.trim()) ? new URL(website.trim()) : null;
    if (!url || !["http:", "https:"].includes(url.protocol) || url.username || url.password) {
      toast.error(copy.invalidUrl);
      return;
    }
    void run(() => postRAGIngestDocs({ url: url.href, trust: "untrusted" }));
  };

  return (
    <div className="space-y-3 rounded-xl border border-border-subtle bg-surface-subtle/50 p-3" aria-busy={busy}>
      <div className="flex flex-wrap items-center gap-2">
        <span className="mr-auto inline-flex items-center gap-1.5 text-xs text-muted-foreground">
          <Upload className="size-3.5" />{copy.drop}
        </span>
        <input ref={folderRef} type="file" hidden multiple {...{ webkitdirectory: "" }} onChange={onPick} />
        <input ref={filesRef} type="file" hidden multiple onChange={onPick} />
        <Button type="button" variant="outline" size="xs" disabled={busy} onClick={() => {
          if (!pickNative()) folderRef.current?.click();
        }}>
          <FolderOpen className="size-3" />{copy.pickFolder}
        </Button>
        <Button type="button" variant="outline" size="xs" disabled={busy} onClick={() => filesRef.current?.click()}>
          {copy.pickFiles}
        </Button>
      </div>
      <form data-knowledge-docs-form="true" onSubmit={submitWebsite} className="flex flex-wrap items-center gap-2">
        <span className="text-xs font-medium">Cursor @Docs</span>
        <Input type="url" required value={website} onInput={(event) => setWebsite(event.currentTarget.value)}
          aria-label={copy.website} placeholder="https://docs.example.com" className="h-8 min-w-40 flex-1 text-xs" />
        <Button type="submit" variant="primary" size="xs" disabled={busy || !website.trim()}>{copy.scrape}</Button>
        <Button type="button" variant="outline" size="xs" disabled={busy} onClick={() => void run(() => postRAGSyncDocs())}>
          <RefreshCw className="size-3" />{copy.syncSites}
        </Button>
      </form>
      {localTools && (
        <div className="flex flex-wrap items-center gap-2" role="group" aria-label={copy.presets}>
          {["analytics/", "docs/", "openspec/specs/"].map((rootPath) => (
            <Button key={rootPath} type="button" variant="outline" size="xs" disabled={busy}
              onClick={() => void run(() => postRAGIngestFolder({ root_path: rootPath }))}>
              <span className="font-mono">{rootPath}</span>
            </Button>
          ))}
          <Button type="button" variant="outline" size="xs" disabled={busy} onClick={() => void run(() => postRAGIngestPackages())}>
            <Package className="size-3" />{copy.syncPackages}
          </Button>
        </div>
      )}
    </div>
  );
}
