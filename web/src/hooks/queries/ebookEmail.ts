import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { captureProfileRequestContext } from "@/api/client";
import {
  createEbookEmailDestination,
  deleteEbookEmailDestination,
  getEbookEmailCapability,
  listEbookEmailDestinations,
  updateEbookEmailDestination,
  type EbookEmailDestination,
  type EbookEmailDestinationPatch,
} from "@/api/v2/ebookEmail";
import { v2ErrorText } from "@/api/v2/request";
import { useCurrentProfile } from "@/hooks/useCurrentProfile";
import { t } from "@/i18n";
import { EBOOK_EMAIL_FAILURES, emailEbook } from "@/lib/ebookEmailDelivery";
import { ebookKeys } from "./keys";

/** Whether this account may email ebooks, the sender address, and what can be sent. */
export function useEbookEmailCapability() {
  const { profile } = useCurrentProfile();
  return useQuery({
    queryKey: ebookKeys.emailCapability(profile?.id),
    queryFn: getEbookEmailCapability,
    enabled: Boolean(profile),
    staleTime: 60_000,
  });
}

/** The acting profile's saved addresses, oldest first. */
export function useEbookEmailDestinations(enabled: boolean) {
  const { profile } = useCurrentProfile();
  return useQuery({
    queryKey: ebookKeys.emailDestinations(profile?.id),
    queryFn: listEbookEmailDestinations,
    enabled: enabled && Boolean(profile),
  });
}

// A change to one address can move the default to or from another, so every
// write reloads the list.
function useDestinationWrite<Input, Result>(write: (input: Input) => Promise<Result>) {
  const queryClient = useQueryClient();
  const { profile } = useCurrentProfile();
  return useMutation({
    mutationFn: write,
    retry: false,
    onSettled: () =>
      queryClient.invalidateQueries({ queryKey: ebookKeys.emailDestinations(profile?.id) }),
  });
}

export function useCreateEbookEmailDestination() {
  return useDestinationWrite(createEbookEmailDestination);
}

export function useUpdateEbookEmailDestination() {
  return useDestinationWrite(({ id, patch }: { id: string; patch: EbookEmailDestinationPatch }) =>
    updateEbookEmailDestination(id, patch),
  );
}

export function useDeleteEbookEmailDestination() {
  return useDestinationWrite(deleteEbookEmailDestination);
}

/** Emails a book. One toast follows the send to its outcome, also after the page is left. */
export function useEmailEbook() {
  return useMutation({
    retry: false,
    mutationFn: async ({
      contentId,
      fileId,
      destination,
    }: {
      contentId: string;
      fileId: number;
      destination: EbookEmailDestination;
    }) => {
      const context = captureProfileRequestContext();
      if (!context) return;
      const name = destination.name;
      const id = toast.loading(t("web.detail.ebookEmail.sending", { name }));
      // A loading toast never closes by itself; its outcome does.
      const outcome = { id, duration: undefined };
      try {
        const delivery = await emailEbook(
          { contentId, fileId, destinationId: destination.id },
          context,
        );
        if (!delivery) {
          toast.warning(t("web.detail.ebookEmail.statusUnknown"), outcome);
        } else if (delivery.state === "succeeded") {
          toast.success(t("web.detail.ebookEmail.sent", { name }), outcome);
        } else {
          toast.error(t(EBOOK_EMAIL_FAILURES[delivery.failure ?? "uncertain"], { name }), outcome);
        }
      } catch (error) {
        toast.error(v2ErrorText(error, t("web.detail.ebookEmail.sendFailed")), outcome);
      }
    },
  });
}
