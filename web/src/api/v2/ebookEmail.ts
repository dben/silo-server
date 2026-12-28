import type { ProfileRequestContextSnapshot } from "@/api/client";
import type { components } from "./schema";
import { v2, type V2Body } from "./request";

export type EbookEmailCapability = components["schemas"]["EbookEmailCapability"];
export type EbookEmailDestination = components["schemas"]["EbookEmailDestination"];
export type EbookEmailDelivery = components["schemas"]["EbookEmailDelivery"];
export type EbookEmailDestinationPatch =
  V2Body<"PATCH /api/v2/ebook-email/destinations/{destination_id}">;
export type EbookEmailSend = V2Body<"POST /api/v2/ebook-email/deliveries">;

/** Whether the account may email ebooks and the server can send email. */
export function ebookEmailAvailable(capability: EbookEmailCapability | undefined): boolean {
  return capability?.state === "available" && capability.allowed === true;
}

export function getEbookEmailCapability() {
  return v2("GET /api/v2/capabilities/ebook-email");
}

export async function listEbookEmailDestinations(): Promise<EbookEmailDestination[]> {
  return (await v2("GET /api/v2/ebook-email/destinations")).items;
}

export function createEbookEmailDestination(
  body: V2Body<"POST /api/v2/ebook-email/destinations">,
): Promise<EbookEmailDestination> {
  return v2("POST /api/v2/ebook-email/destinations", { body });
}

export function updateEbookEmailDestination(
  id: string,
  body: EbookEmailDestinationPatch,
): Promise<EbookEmailDestination> {
  return v2("PATCH /api/v2/ebook-email/destinations/{destination_id}", {
    path: { destination_id: id },
    body,
  });
}

export function deleteEbookEmailDestination(id: string) {
  return v2("DELETE /api/v2/ebook-email/destinations/{destination_id}", {
    path: { destination_id: id },
  });
}

/** Starts one send. Repeating a `delivery_id` sends nothing and returns that delivery. */
export function sendEbookEmail(
  body: EbookEmailSend,
  profileContext: ProfileRequestContextSnapshot,
): Promise<EbookEmailDelivery> {
  return v2("POST /api/v2/ebook-email/deliveries", { body, profileContext });
}

export function getEbookEmailDelivery(
  id: string,
  profileContext: ProfileRequestContextSnapshot,
): Promise<EbookEmailDelivery> {
  return v2("GET /api/v2/ebook-email/deliveries/{delivery_id}", {
    path: { delivery_id: id },
    profileContext,
  });
}
