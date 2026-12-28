import type { ProfileRequestContextSnapshot } from "@/api/client";
import {
  getEbookEmailDelivery,
  sendEbookEmail,
  type EbookEmailCapability,
  type EbookEmailDelivery,
} from "@/api/v2/ebookEmail";
import { V2ProblemError } from "@/api/v2/request";
import type { FileVersion } from "@/api/types";
import type { MessageKey } from "@/i18n";
import { randomUUID } from "@/lib/uuid";
import { readerFileFormat } from "@/reader/FoliateBookReader";

/** What to say about a delivery that failed. */
export const EBOOK_EMAIL_FAILURES: Record<
  NonNullable<EbookEmailDelivery["failure"]>,
  MessageKey
> = {
  too_large: "web.detail.ebookEmail.tooLarge",
  rejected: "web.detail.ebookEmail.sendFailed",
  not_sent: "web.detail.ebookEmail.sendFailed",
  uncertain: "web.detail.ebookEmail.uncertain",
  interrupted: "web.detail.ebookEmail.uncertain",
  unreadable: "web.detail.ebookEmail.sendFailed",
};

/**
 * The file to email: EPUB first, then a file the server converts to EPUB, then PDF,
 * whose pages don't reflow.
 */
export function ebookEmailVersion(
  versions: readonly FileVersion[],
  capability: Pick<EbookEmailCapability, "source_formats" | "max_attachment_bytes">,
): FileVersion | undefined {
  const rank = (format: string) => (format === "epub" ? 0 : format === "pdf" ? 2 : 1);
  return versions
    .map((version) => ({ version, format: readerFileFormat(version) }))
    .filter(
      ({ version, format }) =>
        capability.source_formats.includes(format) &&
        version.file_size <= capability.max_attachment_bytes,
    )
    .sort((a, b) => rank(a.format) - rank(b.format))[0]?.version;
}

const FAST_POLL_MS = 2_000;
const SLOW_POLL_MS = 10_000;
const FAST_POLLS = 15;
const MAX_POLL_ERRORS = 5;

const wait = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));

/**
 * Emails a book and waits for the outcome. Resolves with the finished delivery,
 * or null when the send may have started and its outcome couldn't be read.
 * Rejects when the server refused it. The server ends every delivery within its
 * own deadline, so the wait ends too.
 */
export async function emailEbook(
  request: { contentId: string; fileId: number; destinationId: string },
  profileContext: ProfileRequestContextSnapshot,
): Promise<EbookEmailDelivery | null> {
  const body = {
    delivery_id: randomUUID(),
    content_id: request.contentId,
    file_id: String(request.fileId),
    destination_id: request.destinationId,
  };
  let delivery: EbookEmailDelivery;
  try {
    delivery = await sendEbookEmail(body, profileContext);
  } catch (error) {
    if (error instanceof V2ProblemError) throw error;
    // The answer was lost, so the send may have started. The same id can't
    // send the book twice.
    try {
      delivery = await sendEbookEmail(body, profileContext);
    } catch (retryError) {
      if (!(retryError instanceof V2ProblemError)) return null;
      // A refusal may be about now, such as a limit just reached, and say
      // nothing of the first request. The delivery itself tells.
      try {
        delivery = await getEbookEmailDelivery(body.delivery_id, profileContext);
      } catch (readError) {
        if (readError instanceof V2ProblemError && readError.status === 404) throw retryError;
        return null;
      }
    }
  }
  let errors = 0;
  for (let polls = 0; !delivery.terminal; polls += 1) {
    await wait(polls < FAST_POLLS ? FAST_POLL_MS : SLOW_POLL_MS);
    try {
      delivery = await getEbookEmailDelivery(delivery.id, profileContext);
      errors = 0;
    } catch {
      errors += 1;
      if (errors === MAX_POLL_ERRORS) return null;
    }
  }
  return delivery;
}
