import { createLazyLocaleResolver, type Locale, t } from "@/lib/i18n";

interface Labels {
  select: string;
  keys: string;
  note: string;
  draft: string;
}

function buildScreenshotLabels(locale: Locale): Labels {
  const tr = (key: Parameters<typeof t>[0]) => t(key, undefined, locale);
  return {
    select: tr("screenshotRemark.select"),
    keys: tr("screenshotRemark.keys"),
    note: tr("screenshotRemark.note"),
    draft: tr("screenshotRemark.draft"),
  };
}

const screenshotResolver = createLazyLocaleResolver(buildScreenshotLabels);

export const screenshotLabels: Readonly<Record<Locale, Labels>> =
  screenshotResolver.map;

export function getScreenshotLabels(locale: Locale): Labels {
  return screenshotResolver.get(locale);
}
