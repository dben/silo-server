import { afterEach, beforeEach, expect, it, vi } from "vitest";

import type { ProfileRequestContextSnapshot } from "@/api/client";
import {
  getEbookEmailDelivery,
  sendEbookEmail,
  type EbookEmailDelivery,
} from "@/api/v2/ebookEmail";
import { V2ProblemError } from "@/api/v2/request";
import type { FileVersion } from "@/api/types";
import { ebookEmailVersion, emailEbook } from "./ebookEmailDelivery";

vi.mock("@/api/v2/ebookEmail", () => ({
  sendEbookEmail: vi.fn(),
  getEbookEmailDelivery: vi.fn(),
}));

const send = vi.mocked(sendEbookEmail);
const poll = vi.mocked(getEbookEmailDelivery);
const context = {} as ProfileRequestContextSnapshot;
const request = { contentId: "book", fileId: 7, destinationId: "work" };
const running = { id: "d", state: "running", terminal: false } as EbookEmailDelivery;
const sent = { ...running, state: "succeeded", terminal: true } as EbookEmailDelivery;

beforeEach(() => {
  vi.useFakeTimers();
  send.mockReset();
  poll.mockReset();
});
afterEach(() => vi.useRealTimers());

it("retries a send whose answer was lost under the same id, so the book goes out once", async () => {
  send.mockRejectedValueOnce(new TypeError("Failed to fetch")).mockResolvedValueOnce(running);
  poll.mockRejectedValueOnce(new TypeError("Failed to fetch")).mockResolvedValueOnce(sent);

  const outcome = emailEbook(request, context);
  await vi.runAllTimersAsync();

  expect(await outcome).toEqual(sent);
  expect(send).toHaveBeenCalledTimes(2);
  expect(send.mock.calls[1]![0].delivery_id).toBe(send.mock.calls[0]![0].delivery_id);
});

it("reports an unknown outcome when no answer arrives, since the book may have gone out", async () => {
  send.mockRejectedValue(new TypeError("Failed to fetch"));

  expect(await emailEbook(request, context)).toBeNull();
  expect(send).toHaveBeenCalledTimes(2);
});

const problem = (type: string, status: number) =>
  new V2ProblemError("send", { type, title: "", detail: "", instance: "", status });

it("reads the delivery when a retry is refused, since the first request may have sent the book", async () => {
  const refusal = problem("rate_limited", 429);
  send.mockRejectedValueOnce(new TypeError("Failed to fetch")).mockRejectedValueOnce(refusal);
  poll.mockResolvedValueOnce(sent);
  expect(await emailEbook(request, context)).toEqual(sent);

  send.mockRejectedValueOnce(new TypeError("Failed to fetch")).mockRejectedValueOnce(refusal);
  poll.mockRejectedValueOnce(problem("not_found", 404));
  await expect(emailEbook(request, context)).rejects.toBe(refusal);
});

it("does not repeat a send the server refused", async () => {
  const refusal = problem("rate_limited", 429);
  send.mockRejectedValue(refusal);

  await expect(emailEbook(request, context)).rejects.toBe(refusal);
  expect(send).toHaveBeenCalledTimes(1);
});

it("picks a file the server can send, EPUB first and PDF last", () => {
  const file = (file_id: number, container: string, file_size = 1) =>
    ({ file_id, container, file_size }) as FileVersion;
  const limits = { source_formats: ["epub", "pdf", "mobi"], max_attachment_bytes: 10 };
  const versions = [file(1, "pdf"), file(2, "mobi"), file(3, "epub"), file(4, "cbz")];

  expect(ebookEmailVersion(versions, limits)?.file_id).toBe(3);
  expect(ebookEmailVersion([...versions.slice(0, 2), file(3, "epub", 11)], limits)?.file_id).toBe(
    2,
  );
  expect(ebookEmailVersion([file(4, "cbz")], limits)).toBeUndefined();
});
