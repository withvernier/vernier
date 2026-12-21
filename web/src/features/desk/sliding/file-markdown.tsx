import * as React from "react";
import { BookOpen, Code2 } from "lucide-react";
import { MarkdownLink, MarkdownProse } from "@/components/ui/markdown";
import { parseRepositoryFileTarget, type RepositoryFileTarget, useDeskNav } from "@/lib/nav-graph";
import { useLocale } from "@/lib/i18n";
import { FileCode, fileLanguage } from "./file-code";
import { cn } from "@/lib/cn";

export function resolveMarkdownFileLink(from: RepositoryFileTarget, href: string): RepositoryFileTarget | undefined {
  if (!href || href.startsWith("//") || /^[a-z][a-z0-9+.-]*:/i.test(href) || href.includes("?")) return;
  const [raw, fragment] = href.split("#");
  if (!raw && !/^L[1-9]\d{0,7}$/.test(fragment ?? "")) return;
  let path: string;
  try {
    path = decodeURIComponent(raw);
  } catch {
    return;
  }
  const parents = raw ? from.path.split("/").slice(0, -1) : from.path.split("/");
  if (path.startsWith("/")) parents.length = 0;
  for (const part of path.split("/")) {
    if (!part || part === ".") continue;
    if (part === "..") {
      if (!parents.length) return;
      parents.pop();
    } else {
      parents.push(part);
    }
  }
  const suffix = /^L[1-9]\d{0,7}$/.test(fragment ?? "") ? `#${fragment}` : "";
  const target = parseRepositoryFileTarget(parents.map(encodeURIComponent).join("/") + suffix);
  return target && { ...target, head: from.head, repo: from.repo };
}

function FencedFileCode({ text, language }: { text: string; language?: string }) {
  return <FileCode text={text} language={language} embedded />;
}

export function FileDocument({ name, text, source }: { name: string; text: string; source?: RepositoryFileTarget }) {
  const [locale] = useLocale();
  const lang = fileLanguage(name);
  if (lang !== "markdown") return <FileCode text={text} language={lang} line={source?.line} />;
  return <MarkdownFileDocument key={name} locale={locale} text={text} source={source} />;
}

const MarkdownFileSourceContext = React.createContext<RepositoryFileTarget | undefined>(undefined);

function MarkdownFileLink({ href, children }: { href?: string; children?: React.ReactNode }) {
  const source = React.useContext(MarkdownFileSourceContext);
  const openFile = useDeskNav()?.openFile;
  const target = source && href ? resolveMarkdownFileLink(source, href) : undefined;
  if (target && openFile) {
    return (
      <button
        type="button"
        className="inline text-l2-fg underline underline-offset-2"
        onClick={(event) => {
          event.stopPropagation();
          openFile(target);
        }}
      >
        {children}
      </button>
    );
  }
  return /^https?:\/\//i.test(href ?? "") ? <MarkdownLink href={href}>{children}</MarkdownLink> : <span>{children}</span>;
}

const FILE_PREVIEW = { link: MarkdownFileLink, code: FencedFileCode };

function MarkdownFileDocument({ text, source, locale }: { text: string; source?: RepositoryFileTarget; locale: string }) {
  const [raw, setRaw] = React.useState(Boolean(source?.line));
  const labels = locale === "ru" ? ["Просмотр", "Исходник"] : ["Preview", "Source"];
  return (
    <div data-file-markdown={raw ? "source" : "preview"}>
      <div role="group" aria-label="Markdown" className="flex items-center gap-1 border-b border-border-subtle px-3 py-1.5">
        {[false, true].map((mode, index) => {
          const Icon = mode ? Code2 : BookOpen;
          return <button key={index} type="button" aria-pressed={raw === mode}
            className={cn("inline-flex items-center gap-1.5 rounded px-2 py-1 text-xs", raw === mode
              ? "bg-surface-hover text-foreground" : "text-muted-foreground hover:bg-surface-subtle")}
            onClick={() => setRaw(mode)}><Icon aria-hidden className="size-3.5" />{labels[index]}</button>;
        })}
      </div>
      {raw ? <FileCode text={text} language="markdown" line={source?.line} /> : (
        <MarkdownFileSourceContext.Provider value={source}>
          <MarkdownProse content={text} className="px-4 py-4" filePreview={FILE_PREVIEW} />
        </MarkdownFileSourceContext.Provider>
      )}
    </div>
  );
}
