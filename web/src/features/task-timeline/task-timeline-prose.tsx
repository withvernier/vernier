import { CheckCircle2, ChevronDown, CircleAlert } from "lucide-react";
import { useMemo, useState } from "react";
import type { DeskScenarioEvidence } from "@/api/desk/types";
import { MarkdownProse } from "@/components/ui/markdown";
import { cn } from "@/lib/cn";
import type { StreamEntity } from "@/lib/stream-items";
import { type Review, splitProposal } from "./timeline";

/** Shorten long raw hex digests (e.g. evidence_sha256=64-hex) so prose cards never break mid-hash. */
export function formatReadableProse(raw: string): string {
  return raw.replace(
    /\b(evidence_sha256|sha256)=([0-9a-f]{12})[0-9a-f]{20,}\b/gi,
    (_m, key: string, head: string) => `\`${key}=${head}…\``,
  );
}

function normalizeProseForCompare(raw: string): string {
  return raw
    .replace(/```[\s\S]*?```/g, " ")
    .replace(/[`*_~>#[\]()]/g, " ")
    .replace(/\s+/g, " ")
    .trim()
    .toLowerCase();
}

/** True when a summary/preview text is already contained in or opens the full rendered body. */
export function isTextRedundantWithBody(
  summary: string | undefined,
  body: string | undefined,
): boolean {
  const normSummary = normalizeProseForCompare(summary ?? "")
    .replace(/(?:\.{3}|…)+$/, "")
    .trim();
  const normBody = normalizeProseForCompare(body ?? "");
  if (!normSummary || !normBody) return false;
  if (normBody.includes(normSummary)) return true;
  if (
    normSummary.length >= 40 &&
    normBody.startsWith(normSummary.slice(0, 40))
  ) {
    return true;
  }
  return normSummary.length >= 16 && normBody.startsWith(normSummary);
}

/** True when closedReason already appears verbatim inside a system letter of the thread. */
export function isClosedReasonInLetters(
  closedReason: string | null | undefined,
  letters: StreamEntity["letters"],
): boolean {
  const reason = closedReason?.trim();
  if (!reason || letters.length === 0) return false;
  return letters.some((letter) => {
    const isSystem =
      letter.sender.trim().toLowerCase() === "система" ||
      (letter.senderKind as string | undefined) === "system" ||
      letter.body.trimStart().startsWith("Задача закрыта оператором");
    return isSystem && letter.body.includes(reason);
  });
}

const checkLabels = {
  passed: "Пройдено",
  failed: "Ошибка",
  skipped: "Пропущено",
  missing: "Нет данных",
};

type EvidenceRow = Pick<DeskScenarioEvidence, "scenario" | "status" | "report">;

const commands = new Set(
  "shell go bun node npm pnpm yarn deno java gradle gradlew mvn mvnw python python3 pytest cargo make sh bash".split(
    " ",
  ),
);
const settings = new Set(
  "DATABASE_URL PGHOST PGPORT PGDATABASE REDIS_URL DOCKER_HOST MOCK_SERVER_URL MOCK_MODE".split(
    " ",
  ),
);

function RunConditions({ check }: { check: EvidenceRow }) {
  if (check.status !== "passed" || !check.report) return null;
  const facts = / facts_v1=([a-z0-9,]+):([A-Z_,]*):[a-f0-9]{64}$/.exec(
    check.report,
  );
  const tools = facts?.[1].split(",") ?? [];
  const env = facts?.[2] ? facts[2].split(",") : [];
  if (
    !tools.length ||
    !tools.every((t) => commands.has(t)) ||
    !env.every((k) => settings.has(k))
  ) {
    return (
      <span className="block text-muted-foreground">
        Нет данных об условиях запуска
      </span>
    );
  }
  return (
    <span className="mt-1 block text-[11px] leading-relaxed text-muted-foreground [overflow-wrap:anywhere]">
      Запуск · {tools.join(", ")}
      {env.length ? (
        <span className="block">
          Переданы {env.join(", ")}. Использование сервисов не подтверждено.
        </span>
      ) : (
        <span className="block">Известные настройки среды не обнаружены</span>
      )}
    </span>
  );
}

export function EvidenceList({ evidence }: { evidence: EvidenceRow[] }) {
  if (evidence.length === 0) return null;
  return (
    <div className="rounded-xl border border-border-subtle bg-surface-subtle/30 divide-y divide-border-subtle/70">
      {evidence.map((check, i) => {
        const passed = check.status === "passed";
        const failed = check.status === "failed";
        return (
          <div
            key={i}
            className="flex items-start gap-2 px-3 py-2 text-[12px] leading-snug"
          >
            {passed ? (
              <CheckCircle2 className="mt-0.5 size-3.5 shrink-0 text-success-fg" />
            ) : (
              <CircleAlert
                className={cn(
                  "mt-0.5 size-3.5 shrink-0",
                  failed ? "text-danger-fg" : "text-warning-fg",
                )}
              />
            )}
            <span className="min-w-0 flex-1 text-foreground-secondary">
              {check.scenario}
              <RunConditions check={check} />
            </span>
            <span
              className={cn(
                "shrink-0 font-mono text-[10px] font-medium",
                passed
                  ? "text-success-fg"
                  : failed
                    ? "text-danger-fg"
                    : "text-warning-fg",
              )}
            >
              {checkLabels[check.status]}
            </span>
          </div>
        );
      })}
    </div>
  );
}

export function DiffCommentsList({
  comments,
}: {
  comments?: Review["diffComments"];
}) {
  if (!comments?.length) return null;
  return (
    <ul data-slot="diff-comments-list" className="space-y-1.5 pt-1">
      {comments.map((c) => (
        <li
          key={c.id}
          className="rounded-md border border-border-subtle bg-surface/80 px-2.5 py-1.5 text-[12px]"
        >
          <div className="flex flex-wrap items-center gap-1.5 font-mono text-[11px] text-muted-foreground">
            <span className="font-medium text-foreground">
              {c.filePath}:{c.lineNumber}
            </span>
            {c.commitSha && <span>{c.commitSha.slice(0, 7)}</span>}
          </div>
          <p className="mt-0.5 text-foreground-secondary">{c.body}</p>
        </li>
      ))}
    </ul>
  );
}

interface TaskDescriptionBlockProps {
  entity: StreamEntity;
  incoming: boolean;
  sourceBody?: string;
  renderedBody?: string;
  cleanTitle: string;
}

export function TaskDescriptionBlock({
  entity,
  incoming,
  sourceBody,
  renderedBody,
  cleanTitle,
}: TaskDescriptionBlockProps) {
  const [descExpanded, setDescExpanded] = useState(false);

  const taskDescription = useMemo(() => {
    if (incoming) return "";
    let candidate = "";
    if (sourceBody) {
      const prose = splitProposal(sourceBody).text.trim();
      if (prose) candidate = prose;
    }
    if (!candidate) {
      const proposalDoc = entity.openspecFiles.find((f) =>
        f.path.endsWith("proposal.md"),
      );
      if (proposalDoc?.body?.trim()) {
        candidate = proposalDoc.body.trim();
      }
    }
    if (!candidate) {
      const sum = entity.summary?.trim() ?? "";
      if (
        sum &&
        sum.toLowerCase() !== cleanTitle.toLowerCase() &&
        sum.toLowerCase() !== (entity.parts[0]?.text ?? "").trim().toLowerCase()
      ) {
        candidate = sum;
      }
    }
    if (!candidate) return "";
    if (renderedBody && isTextRedundantWithBody(candidate, renderedBody)) {
      return "";
    }
    return candidate;
  }, [
    incoming,
    sourceBody,
    renderedBody,
    entity.openspecFiles,
    entity.summary,
    entity.parts,
    cleanTitle,
  ]);

  const descNeedsClamp = useMemo(() => {
    if (!taskDescription) return false;
    return (
      taskDescription.length > 380 || taskDescription.split("\n").length > 7
    );
  }, [taskDescription]);

  if (!taskDescription) return null;

  return (
    <div data-task-description={entity.code} className="min-w-0 space-y-1">
      <div
        className={cn(
          "relative min-w-0",
          descNeedsClamp && !descExpanded && "max-h-[144px] overflow-hidden",
        )}
      >
        <MarkdownProse
          content={formatReadableProse(taskDescription)}
          className="text-[13px] leading-[1.58] text-foreground/90"
        />
        {descNeedsClamp && !descExpanded && (
          <div
            aria-hidden="true"
            className="pointer-events-none absolute inset-x-0 bottom-0 h-10 bg-gradient-to-t from-surface via-surface/85 to-transparent"
          />
        )}
      </div>
      {descNeedsClamp && (
        <button
          type="button"
          onClick={() => setDescExpanded((v) => !v)}
          className="inline-flex items-center gap-1 text-[11.5px] font-medium text-muted-foreground hover:text-foreground transition-colors cursor-pointer"
        >
          {descExpanded ? "Свернуть описание" : "Показать полностью"}
          <ChevronDown
            className={cn(
              "size-3 transition-transform duration-150",
              descExpanded && "rotate-180",
            )}
          />
        </button>
      )}
    </div>
  );
}
