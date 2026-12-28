import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { useT } from "@/i18n";
import { EBOOK_EMAILS_PER_HOUR_MAX, type EbookEmailDraft } from "./accessGroupDraft";
import { ToggleRow } from "./AccessGroupFields";

/** Whether the group's members may email ebooks, and how many an hour. */
export function AccessGroupEbookEmailSection({ draft }: { draft: EbookEmailDraft }) {
  const t = useT();
  if (draft.allowed === undefined) return null;
  return (
    <section className="surface-panel space-y-3 rounded-2xl border-0 p-5">
      <ToggleRow
        label={t("web.settings.ebookEmail.title")}
        description={t("web.settings.ebookEmail.description")}
        checked={draft.allowed}
        onCheckedChange={draft.setAllowed}
      />
      {draft.allowed ? (
        <div className="grid gap-4 sm:grid-cols-2">
          <div className="space-y-2">
            <Label htmlFor="group-ebook-emails">{t("web.settings.ebookEmail.perHour")}</Label>
            <Input
              id="group-ebook-emails"
              type="number"
              inputMode="numeric"
              min={1}
              max={EBOOK_EMAILS_PER_HOUR_MAX}
              step={1}
              value={draft.text}
              aria-invalid={draft.perHour === null ? true : undefined}
              onChange={(event) => draft.setText(event.target.value)}
            />
          </div>
        </div>
      ) : null}
    </section>
  );
}
