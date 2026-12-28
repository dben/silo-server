import { useId, useState } from "react";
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

/**
 * Settings → Email ebooks: the addresses this profile emails ebooks to. A child
 * profile sees the primary profile's and can't change them. Saved addresses can
 * still be deleted when the account may no longer email ebooks.
 */
export default function EbookEmailSettings() {
  const t = useT();
  const capability = useEbookEmailCapability();
  const available = ebookEmailAvailable(capability.data);
  const destinations = useEbookEmailDestinations(capability.isSuccess);
  const [editing, setEditing] = useState<EbookEmailDestination | "new" | null>(null);
  const [deleting, setDeleting] = useState<EbookEmailDestination | null>(null);

  const rows = destinations.data;
  const canDelete = capability.data?.can_edit_destinations === true;
  const canEdit = available && canDelete;
  // A failed reload keeps what an earlier one loaded.
  const failed =
    (capability.isError && !capability.data) || (available && destinations.isError && !rows);

  return (
    <div className="space-y-6">
      <PageHeader
        title={t("web.settings.ebookEmail.title")}
        actions={
          rows && canEdit ? (
            <Button onClick={() => setEditing("new")}>
              <Plus data-icon="inline-start" />
              {t("web.settings.notifications.email.addAddress")}
            </Button>
          ) : null
        }
      />
      {failed ? (
        <p role="alert" className="text-destructive text-sm">
          {t("web.issues.detail.actionFailed")}
        </p>
      ) : !capability.data || (available && !rows) ? (
        <Skeleton className="h-32 w-full" />
      ) : (
        <>
          {available ? null : (
            <p role="status" className="text-muted-foreground text-sm">
              {t(
                capability.data.state === "available"
                  ? "error.permission_denied"
                  : "error.capability_not_configured",
              )}
            </p>
          )}
          {rows && rows.length > 0 ? (
            <SettingsGroup title={t("web.settings.ebookEmail.addresses")}>
              <ul className="divide-border divide-y">
                {rows.map((destination) => (
                  <DestinationRow
                    key={destination.id}
                    destination={destination}
                    onEdit={canEdit ? () => setEditing(destination) : undefined}
                    onDelete={canDelete ? () => setDeleting(destination) : undefined}
                  />
                ))}
              </ul>
            </SettingsGroup>
          ) : null}
          {capability.data.from_address && canEdit ? (
            <SenderGroup address={capability.data.from_address} />
          ) : null}
        </>
      )}
      {editing ? (
        <DestinationDialog
          destination={editing === "new" ? null : editing}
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
  /** Absent when this profile can't change the address. */
  onEdit?: () => void;
  onDelete?: () => void;
}) {
  const t = useT();
  const update = useUpdateEbookEmailDestination();
  const nameId = useId();

  return (
    <li className="flex flex-wrap items-center justify-between gap-3 py-3 first:pt-0">
      <div className="min-w-0 space-y-0.5">
        <p className="flex flex-wrap items-center gap-2 font-medium break-words">
          <span id={nameId}>{destination.name}</span>
          {destination.is_default ? (
            <Badge variant="outline">{t("web.settings.ebookEmail.default")}</Badge>
          ) : null}
        </p>
        <p className="text-muted-foreground text-sm break-all">{destination.address}</p>
      </div>
      <div className="flex flex-wrap gap-2">
        {onEdit && !destination.is_default ? (
          <Button
            variant="outline"
            size="sm"
            disabled={update.isPending}
            aria-describedby={nameId}
            onClick={() =>
              update.mutate(
                { id: destination.id, patch: { is_default: true } },
                {
                  onError: (error) =>
                    toast.error(v2ErrorText(error, t("web.issues.detail.actionFailed"))),
                },
              )
            }
          >
            {t("web.settings.ebookEmail.makeDefault")}
          </Button>
        ) : null}
        {onEdit ? (
          <Button variant="outline" size="sm" aria-describedby={nameId} onClick={onEdit}>
            {t("web.settings.notifications.webhooks.edit")}
          </Button>
        ) : null}
        {onDelete ? (
          <Button variant="outline" size="sm" aria-describedby={nameId} onClick={onDelete}>
            {t("web.settings.notifications.webhooks.delete")}
          </Button>
        ) : null}
      </div>
    </li>
  );
}

/** The server's one sending address, which some services want approved. */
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
    </SettingsGroup>
  );
}

function saveErrorText(t: Translate, error: unknown): string {
  const field = error instanceof V2ProblemError ? error.problem.errors?.[0] : undefined;
  if (field?.location === "body.address") {
    return field.code === "duplicate" ? t("error.field.duplicate") : t("web.auth.invalidEmail");
  }
  return v2ErrorText(error, t("web.issues.detail.actionFailed"));
}

function DestinationDialog({
  destination,
  onClose,
}: {
  /** The address being edited; null adds one. */
  destination: EbookEmailDestination | null;
  onClose: () => void;
}) {
  const t = useT();
  const create = useCreateEbookEmailDestination();
  const update = useUpdateEbookEmailDestination();
  const [name, setName] = useState(destination?.name ?? "");
  const [address, setAddress] = useState(destination?.address ?? "");
  const pending = create.isPending || update.isPending;
  const error = create.error ?? update.error;

  function submit(event: FormEvent) {
    event.preventDefault();
    if (pending) return;
    const body = { name: name.trim(), address: address.trim() };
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
              ? t("web.settings.notifications.webhooks.edit")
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
            <Label htmlFor="ebook-email-address">{t("web.auth.email")}</Label>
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
      title={t("web.settings.notifications.webhooks.deleteTitle", { name: destination.name })}
      description={destination.address}
      confirmLabel={t("web.settings.notifications.webhooks.delete")}
      variant="destructive"
      isPending={remove.isPending}
      error={remove.error ? v2ErrorText(remove.error, t("web.issues.detail.actionFailed")) : null}
      onConfirm={(event) => {
        event.preventDefault();
        remove.mutate(destination.id, { onSuccess: onClose });
      }}
    />
  );
}
