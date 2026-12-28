import { Link } from "react-router";
import { ChevronDown, Loader2, Send, Settings2 } from "lucide-react";

import type { FileVersion } from "@/api/types";
import { ebookEmailAvailable, type EbookEmailDestination } from "@/api/v2/ebookEmail";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import {
  useEbookEmailCapability,
  useEbookEmailDestinations,
  useEmailEbook,
} from "@/hooks/queries/ebookEmail";
import { useT } from "@/i18n";
import { ebookEmailVersion } from "@/lib/ebookEmailDelivery";
import { userSettingsHref } from "@/lib/userSettingsNav";

const SETTINGS_HREF = userSettingsHref("ebook-email");

/**
 * Emails the book to the profile's default address, or to another picked from
 * the menu. Hidden when the account may not email ebooks or no file of this
 * book can be sent. A child profile sends to the primary profile's addresses
 * and can't change them.
 */
export default function EmailEbookButton({
  contentId,
  versions,
}: {
  contentId: string;
  versions: FileVersion[];
}) {
  const t = useT();
  const { data: capability } = useEbookEmailCapability();
  const available = ebookEmailAvailable(capability);
  const { data: destinations } = useEbookEmailDestinations(available);
  const send = useEmailEbook();

  const file = available && capability ? ebookEmailVersion(versions, capability) : undefined;
  if (!file || !capability || !destinations) return null;
  const canEdit = capability.can_edit_destinations;

  const preferred = destinations.find((entry) => entry.is_default) ?? destinations[0];
  if (!preferred) {
    if (!canEdit) return null;
    return (
      <Button
        asChild
        variant="secondary"
        className="h-10 max-w-full flex-[1_0_auto] gap-2 rounded-full px-3.5 md:h-9"
      >
        <Link to={SETTINGS_HREF}>
          <Send className="h-4 w-4 shrink-0" />
          <span className="truncate">{t("web.detail.ebookEmail.email")}</span>
        </Link>
      </Button>
    );
  }

  const emailTo = (destination: EbookEmailDestination) =>
    send.mutate({ contentId, fileId: file.file_id, destination });

  return (
    <div className="flex max-w-full min-w-0 flex-[1_0_auto]">
      <Button
        type="button"
        variant="secondary"
        className="h-10 min-w-0 flex-1 gap-2 rounded-s-full rounded-e-none ps-3.5 pe-3 md:h-9"
        disabled={send.isPending}
        onClick={() => emailTo(preferred)}
      >
        {send.isPending ? (
          <Loader2 className="h-4 w-4 shrink-0 animate-spin" />
        ) : (
          <Send className="h-4 w-4 shrink-0" />
        )}
        <span className="truncate">
          {t("web.detail.ebookEmail.emailTo", { name: preferred.name })}
        </span>
      </Button>
      <DropdownMenu modal={false}>
        <DropdownMenuTrigger asChild>
          <Button
            type="button"
            variant="secondary"
            className="border-foreground/15 h-10 shrink-0 rounded-s-none rounded-e-full border-s ps-2.5 pe-3 md:h-9"
            disabled={send.isPending}
            aria-label={t("web.settings.ebookEmail.addresses")}
            title={t("web.settings.ebookEmail.addresses")}
          >
            <ChevronDown className="h-4 w-4" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" className="w-72 max-w-[calc(100vw-2rem)]">
          {destinations.map((destination) => (
            <DropdownMenuItem key={destination.id} onSelect={() => emailTo(destination)}>
              <span className="grid min-w-0 flex-1">
                <span className="truncate">{destination.name}</span>
                <span className="text-muted-foreground truncate text-xs">
                  {destination.address}
                </span>
              </span>
              {destination.is_default && (
                <Badge variant="outline">{t("web.settings.ebookEmail.default")}</Badge>
              )}
            </DropdownMenuItem>
          ))}
          {canEdit ? (
            <>
              <DropdownMenuSeparator />
              <DropdownMenuItem asChild>
                <Link to={SETTINGS_HREF}>
                  <Settings2 className="size-4" />
                  {t("web.settings.ebookEmail.addresses")}
                </Link>
              </DropdownMenuItem>
            </>
          ) : null}
        </DropdownMenuContent>
      </DropdownMenu>
    </div>
  );
}
