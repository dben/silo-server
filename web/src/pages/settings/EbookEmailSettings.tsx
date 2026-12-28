import { useState } from "react";
import type { FormEvent } from "react";
import { Copy, Plus } from "lucide-react";
import { toast } from "sonner";

import { ebookEmailAvailable, type EbookEmailDestination } from "@/api/v2/ebookEmail";
import { V2ProblemError, v2ErrorText } from "@/api/v2/request";
import { ConfirmDialog } from "@/components/ConfirmDialog";
import { PageHeader } from "@/components/page/PageHeader";
import { SettingsGroup } from "@/components/settings/SettingsGroup";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Skeleton } from "@/components/ui/skeleton";
import { Switch } from "@/components/ui/switch";
import {
  useCreateEbookEmailDestination,
  useDeleteEbookEmailDestination,
  useEbookEmailCapability,
  useEbookEmailDestinations,
  useUpdateEbookEmailDestination,
} from "@/hooks/queries/ebookEmail";
import { useT, type Translate } from "@/i18n";
import { copyTextToClipboard } from "@/lib/clipboard";

const NAME_MAX = 60;
const ADDRESS_MAX = 254;

/** Settings → E-reader email: the addresses this profile emails ebooks to. */
export default function EbookEmailSettings() {
  const t = useT();
  const capability = useEbookEmailCapability();
  const available = ebookEmailAvailable(capability.data);
  const destinations = useEbookEmailDestinations(available);
  const [editing, setEditing] = useState<EbookEmailDestination | "new" | null>(null);
  const [deleting, setDeleting] = useState<EbookEmailDestination | null>(null);

  const rows = destinations.data;
  const max = capability.data?.max_destinations ?? 0;
  const atLimit = rows !== undefined && rows.length >= max;
  const failed = capability.isError || destinations.isError;

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("web.settings.ebookEmail.title")}
        subtitle={t("web.settings.ebookEmail.subtitle")}
        actions={
          rows && !atLimit ? (
            <Button onClick={() => setEditing("new")}>
              <Plus data-icon="inline-start" />
              {t("web.settings.notifications.email.addAddress")}
            </Button>
          ) : null
        }
      />
      {failed ? (
        <p role="alert" className="text-destructive text-sm">
          {t("web.settings.ebookEmail.loadFailed")}
        </p>
      ) : capability.data && !available ? (
        <p role="status" className="text-muted-foreground text-sm">
          {t("web.settings.ebookEmail.unavailable")}
        </p>
      ) : !rows ? (
        <Skeleton className="h-32 w-full" />
      ) : (
        <>
          <SettingsGroup title={t("web.settings.ebookEmail.list.title")}>
            {rows.length === 0 ? (
              <p className="text-muted-foreground text-sm">
                {t("web.settings.ebookEmail.list.empty")}
              </p>
            ) : (
              <ul className="divide-border divide-y">
                {rows.map((destination) => (
                  <DestinationRow
                    key={destination.id}
                    destination={destination}
                    onEdit={() => setEditing(destination)}
                    onDelete={() => setDeleting(destination)}
                  />
                ))}
              </ul>
            )}
            {atLimit ? (
              <p role="status" className="text-muted-foreground text-sm">
                {t("web.settings.ebookEmail.list.limitReached", { max })}
              </p>
            ) : null}
          </SettingsGroup>
          {capability.data?.from_address ? (
            <SenderGroup address={capability.data.from_address} />
          ) : null}
        </>
      )}
      {editing ? (
        <DestinationDialog
          destination={editing === "new" ? null : editing}
          first={rows?.length === 0}
          onClose={() => setEditing(null)}
        />
      ) : null}
      {deleting ? <DeleteDialog destination={deleting} onClose={() => setDeleting(null)} /> : null}
    </div>
  );
}

function DestinationRow({
  destination,
  onEdit,
  onDelete,
}: {
  destination: EbookEmailDestination;
  onEdit: () => void;
  onDelete: () => void;
}) {
  const t = useT();
  const update = useUpdateEbookEmailDestination();
  const { name } = destination;

  return (
    <li className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0">
      <div className="min-w-0 space-y-0.5">
        <p className="flex flex-wrap items-center gap-2 font-medium break-words">
          {name}
          {destination.is_default ? (
            <Badge variant="outline">{t("web.settings.accessibility.default")}</Badge>
          ) : null}
        </p>
        <p className="text-muted-foreground text-sm break-all">{destination.address}</p>
      </div>
      <div className="flex flex-wrap gap-2">
        {destination.is_default ? null : (
          <Button
            variant="outline"
            size="sm"
            disabled={update.isPending}
            aria-label={t("web.settings.ebookEmail.list.makeDefaultNamed", { name })}
            onClick={() =>
              update.mutate(
                { id: destination.id, patch: { is_default: true } },
                {
                  onError: (error) =>
                    toast.error(v2ErrorText(error, t("web.settings.ebookEmail.saveFailed"))),
                },
              )
            }
          >
            {t("web.settings.ebookEmail.list.makeDefault")}
          </Button>
        )}
        <Button
          variant="outline"
          size="sm"
          aria-label={t("web.settings.ebookEmail.list.editNamed", { name })}
          onClick={onEdit}
        >
          {t("web.settings.notifications.webhooks.edit")}
        </Button>
        <Button
          variant="outline"
          size="sm"
          aria-label={t("web.settings.ebookEmail.list.deleteNamed", { name })}
          onClick={onDelete}
        >
          {t("web.settings.notifications.webhooks.delete")}
        </Button>
      </div>
    </li>
  );
}

/** The server's one sending address, which e-reader services ask people to approve. */
function SenderGroup({ address }: { address: string }) {
  const t = useT();

  async function copy() {
    try {
      await copyTextToClipboard(address);
      toast.success(t("web.settings.webhooks.copied"));
    } catch {
      toast.error(t("web.auth.appCode.addressFailed"));
    }
  }

  return (
    <SettingsGroup
      title={t("web.settings.ebookEmail.sender.title")}
      description={t("web.settings.ebookEmail.sender.description")}
    >
      <div className="flex flex-wrap items-center gap-3">
        <code className="min-w-0 text-sm break-all">{address}</code>
        <Button
          variant="outline"
          size="sm"
          aria-label={t("web.auth.appCode.copyAddress")}
          onClick={() => void copy()}
        >
          <Copy data-icon="inline-start" />
          {t("web.settings.webhooks.detail.copy")}
        </Button>
      </div>
      <ul className="text-muted-foreground space-y-1 text-sm">
        <li>{t("web.settings.ebookEmail.sender.kindle")}</li>
        <li>{t("web.settings.ebookEmail.sender.kobo")}</li>
      </ul>
    </SettingsGroup>
  );
}

function saveErrorText(t: Translate, error: unknown): string {
  const field = error instanceof V2ProblemError ? error.problem.errors?.[0] : undefined;
  if (field?.location === "body.address") {
    return field.code === "duplicate" ? t("error.field.duplicate") : t("web.auth.invalidEmail");
  }
  return v2ErrorText(error, t("web.settings.ebookEmail.saveFailed"));
}

function DestinationDialog({
  destination,
  first,
  onClose,
}: {
  /** The address being edited; null adds one. */
  destination: EbookEmailDestination | null;
  /** The profile's first address is its default, so there is nothing to choose. */
  first: boolean;
  onClose: () => void;
}) {
  const t = useT();
  const create = useCreateEbookEmailDestination();
  const update = useUpdateEbookEmailDestination();
  const [name, setName] = useState(destination?.name ?? "");
  const [address, setAddress] = useState(destination?.address ?? "");
  const [isDefault, setIsDefault] = useState(false);
  const pending = create.isPending || update.isPending;
  const error = create.error ?? update.error;

  function submit(event: FormEvent) {
    event.preventDefault();
    if (pending) return;
    const body = {
      name: name.trim(),
      address: address.trim(),
      ...(isDefault && { is_default: true }),
    };
    const options = { onSuccess: onClose };
    if (destination) update.mutate({ id: destination.id, patch: body }, options);
    else create.mutate(body, options);
  }

  return (
    <Dialog
      open
      onOpenChange={(open) => {
        if (!open && !pending) onClose();
      }}
    >
      <DialogContent aria-describedby={undefined}>
        <DialogHeader>
          <DialogTitle>
            {destination
              ? t("web.settings.ebookEmail.form.editTitle")
              : t("web.settings.notifications.email.addAddress")}
          </DialogTitle>
        </DialogHeader>
        <form onSubmit={submit} className="flex flex-col gap-4">
          <div className="flex flex-col gap-2">
            <Label htmlFor="ebook-email-name">
              {t("web.settings.notifications.webhooks.name")}
            </Label>
            <Input
              id="ebook-email-name"
              value={name}
              maxLength={NAME_MAX}
              autoComplete="off"
              required
              onChange={(event) => setName(event.target.value)}
            />
          </div>
          <div className="flex flex-col gap-2">
            <Label htmlFor="ebook-email-address">{t("web.settings.ebookEmail.form.address")}</Label>
            <Input
              id="ebook-email-address"
              type="email"
              dir="ltr"
              value={address}
              maxLength={ADDRESS_MAX}
              autoComplete="off"
              autoCapitalize="none"
              spellCheck={false}
              required
              onChange={(event) => setAddress(event.target.value)}
            />
          </div>
          {first || destination?.is_default ? null : (
            <div className="flex items-center justify-between gap-3">
              <Label htmlFor="ebook-email-default">
                {t("web.settings.ebookEmail.form.makeDefault")}
              </Label>
              <Switch id="ebook-email-default" checked={isDefault} onCheckedChange={setIsDefault} />
            </div>
          )}
          {error ? (
            <p role="alert" className="text-destructive text-sm">
              {saveErrorText(t, error)}
            </p>
          ) : null}
          <DialogFooter>
            <Button type="button" variant="outline" disabled={pending} onClick={onClose}>
              {t("common.cancel")}
            </Button>
            <Button type="submit" disabled={pending || !name.trim() || !address.trim()}>
              {pending ? t("web.settings.notifications.webhooks.saving") : t("common.save")}
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function DeleteDialog({
  destination,
  onClose,
}: {
  destination: EbookEmailDestination;
  onClose: () => void;
}) {
  const t = useT();
  const remove = useDeleteEbookEmailDestination();
  return (
    <ConfirmDialog
      open
      onOpenChange={(open) => {
        if (!open) onClose();
      }}
      title={t("web.settings.ebookEmail.delete.title", { name: destination.name })}
      description={destination.address}
      confirmLabel={t("web.settings.notifications.webhooks.delete")}
      variant="destructive"
      isPending={remove.isPending}
      error={
        remove.error ? v2ErrorText(remove.error, t("web.settings.ebookEmail.deleteFailed")) : null
      }
      onConfirm={(event) => {
        event.preventDefault();
        remove.mutate(destination.id, { onSuccess: onClose });
      }}
    />
  );
}
