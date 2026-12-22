import * as React from "react";
import {
  clearAuthRequired,
  getDeskBaseUrl,
  setDeskBaseUrl,
} from "@/api/desk/auth-session";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { useT } from "@/lib/i18n";

export interface DeskServerUrlFormProps {
  inputId: string;
  formKind: "auth" | "fallback";
  submitLabel: string;
  submitVariant?: "primary" | "outline";
  onApplied: (nextServer: string) => void;
  onNavigate?: (url: string) => void;
}

export function DeskServerUrlForm({
  inputId,
  formKind,
  submitLabel,
  submitVariant = "outline",
  onApplied,
  onNavigate,
}: DeskServerUrlFormProps) {
  const t = useT();
  const [serverInput, setServerInput] = React.useState(() => getDeskBaseUrl());

  const handleSubmit = (e: React.FormEvent) => {
    e.preventDefault();
    const cleaned = serverInput.trim();
    if (/^https?:\/\//i.test(cleaned)) {
      if (onNavigate) onNavigate(cleaned);
      else if (typeof window !== "undefined") window.location.assign(cleaned);
      return;
    }
    setDeskBaseUrl(cleaned || null);
    clearAuthRequired();
    onApplied(cleaned);
  };

  return (
    <form
      onSubmit={handleSubmit}
      data-auth-server-form={formKind === "auth" ? "true" : undefined}
      data-fallback-server-form={formKind === "fallback" ? "true" : undefined}
      className="space-y-2 border-t border-border-subtle pt-3"
    >
      <label
        htmlFor={inputId}
        className="block text-[11.5px] font-medium text-foreground"
      >
        {t("serverUrl.label")}
      </label>
      <div className="flex items-center gap-2">
        <Input
          id={inputId}
          value={serverInput}
          onChange={(e) => setServerInput(e.target.value)}
          placeholder={t("serverUrl.placeholder")}
          className="h-8 flex-1 font-mono text-[12px]"
        />
        <Button type="submit" variant={submitVariant} size="sm">
          {submitLabel}
        </Button>
      </div>
    </form>
  );
}
