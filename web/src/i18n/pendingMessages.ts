import type { MessageFormatElement } from "react-intl";

import type { MessageKey as CatalogKey } from "@/locales/keys";

/**
 * TEMPORARY. English for messages that are waiting for their
 * `Silo-Server/silo-translations` pull request, so this file is the one place
 * outside `src/locales` that holds interface English.
 *
 * Once a synced catalog has these keys, delete this file and import
 * `MessageKey` from `@/locales/keys` again in catalog.ts, format.ts, hooks.ts
 * and index.ts. No caller changes: the keys are the ones the catalog will use.
 * A catalog that already has a key wins over the text here.
 *
 * Only plain text and `{name}` placeholders work here.
 */
const PENDING_ENGLISH = {
  "web.detail.ebookEmail.emailTo": "Email to {name}",
  "web.detail.ebookEmail.emailToEreader": "Email to e-reader",
  "web.detail.ebookEmail.chooseAddress": "Choose address",
  "web.detail.ebookEmail.manageAddresses": "Manage addresses",
  "web.detail.ebookEmail.sending": "Sending to {name}…",
  "web.detail.ebookEmail.sent": "Sent to {name}",
  "web.detail.ebookEmail.sendFailed": "Couldn’t send the book. Try again.",
  "web.detail.ebookEmail.statusUnknown":
    "Couldn’t check the delivery. Look on your e-reader before sending again.",
  "web.detail.ebookEmail.failure.tooLarge": "This book is too large to email.",
  "web.detail.ebookEmail.failure.rejected": "The mail server refused the email to {name}.",
  "web.detail.ebookEmail.failure.notSent": "Couldn’t reach the mail server. Nothing was sent.",
  "web.detail.ebookEmail.failure.uncertain":
    "The connection dropped while sending. Look on your e-reader before sending again.",
  "web.detail.ebookEmail.failure.unreadable": "Silo couldn’t read this book file.",
  "web.settings.nav.ebookEmail.description": "Addresses you email ebooks to",
  "web.settings.ebookEmail.title": "E-reader email",
  "web.settings.ebookEmail.subtitle": "Email ebooks to your Kindle, Kobo or any other address.",
  "web.settings.ebookEmail.unavailable": "Emailing ebooks isn’t available on your account.",
  "web.settings.ebookEmail.loadFailed": "Couldn’t load your addresses. Try again.",
  "web.settings.ebookEmail.saveFailed": "Couldn’t save the address. Try again.",
  "web.settings.ebookEmail.deleteFailed": "Couldn’t delete the address. Try again.",
  "web.settings.ebookEmail.sender.title": "Sender",
  "web.settings.ebookEmail.sender.description": "Approve this address with your e-reader service.",
  "web.settings.ebookEmail.sender.kindle":
    "Kindle: add it under Approved Personal Document E-mail List.",
  "web.settings.ebookEmail.sender.kobo": "Kobo: set it as your allowed sender.",
  "web.settings.ebookEmail.list.title": "Addresses",
  "web.settings.ebookEmail.list.empty": "No addresses yet",
  "web.settings.ebookEmail.list.limitReached": "{max} addresses is the limit.",
  "web.settings.ebookEmail.list.makeDefault": "Make default",
  "web.settings.ebookEmail.list.makeDefaultNamed": "Make {name} the default",
  "web.settings.ebookEmail.list.editNamed": "Edit {name}",
  "web.settings.ebookEmail.list.deleteNamed": "Delete {name}",
  "web.settings.ebookEmail.delete.title": "Delete {name}?",
  "web.settings.ebookEmail.form.editTitle": "Edit address",
  "web.settings.ebookEmail.form.address": "Email address",
  "web.settings.ebookEmail.form.makeDefault": "Use as default",
  "web.admin.access.groups.ebooks.allowEmail": "Email ebooks",
  "web.admin.access.groups.ebooks.allowEmailDescription":
    "Members can email ebooks to addresses they save. Uses the server’s email settings.",
  "web.admin.access.groups.changes.ebookEmail": "Ebook email",
} as const;

type PendingKey = keyof typeof PENDING_ENGLISH;

/** A catalog key, or one waiting to join the catalog. */
export type MessageKey = CatalogKey | PendingKey;

// The two ICU element types these messages use, as the catalog build emits them.
const LITERAL = 0;
const ARGUMENT = 1;

function parse(text: string): MessageFormatElement[] {
  return text
    .split(/(\{\w+\})/)
    .filter((part) => part !== "")
    .map((part) =>
      part.startsWith("{")
        ? { type: ARGUMENT, value: part.slice(1, -1) }
        : { type: LITERAL, value: part },
    ) as MessageFormatElement[];
}

const pending = new Map(
  Object.entries(PENDING_ENGLISH).map(([id, text]) => [id, parse(text)] as const),
);

/** The English of a message that isn't in the catalog yet. */
export function pendingMessage(id: string): MessageFormatElement[] | undefined {
  return pending.get(id);
}
