# Emailing ebooks

A profile saves email addresses and sends a book from the library to one of them. The code is
`internal/ebookmail`. The API is described in [Ebook email](../ebooks-api.md#ebook-email), and
mail goes through the shared sender in [email.md](email.md).

## Who may use it

An access group's `ebook_email_allowed` turns the feature on for its members. It is off for
every existing group and every new one, and an account in no group doesn't have it. Admin
accounts always have it. There is no per-account override. It does not depend on
`download_allowed`: a group can allow either one alone.

The group's `ebook_emails_per_hour`, 20 unless an administrator changes it, is how many books each
member account may send in an hour. All of the account's profiles count together, also ones since
deleted. Admin accounts get 20.

A send also needs what reading the book needs: a verified profile that may see the item and the
file. All of this is checked again when the send's turn comes. Losing the permission stops
sending, adding and editing. Reading and deleting saved addresses keeps working.

A child profile sends only to the primary profile's addresses, with the primary's default. It
can't add, change or delete any, and addresses it saved before it became a child profile are
ignored while it is one. A primary profile marked as a child still manages its own.

## One sender address

Every book goes out from the server's `email.from_address`. Accounts can't choose another.

- Mail providers commonly rewrite or refuse a From address the login doesn't own.
- SPF, DKIM and DMARC are set up for the operator's domain, so mail claiming another domain
  fails those checks or lands in spam.
- Some receiving services, such as Kindle's and Kobo's, accept mail only from senders their user
  approved. One fixed address needs approving once.

The capability gives this address to accounts that may send, and the settings page shows it to
copy.

## Addresses

They belong to one profile, 10 at most, and a child profile uses the primary's. The first becomes the default. Deleting the default
passes it to the oldest one left. Database indexes hold a profile to one default and to one copy
of an address.

Silo does not confirm an address by email, because an address that files its mail
automatically can't open a confirmation link. Three limits contain misuse: the group switch, the
hourly limit, and messages that carry only a library book and its title.

Profiles can live outside PostgreSQL, so the tables reference the account and hold the profile
ID without a foreign key. Deleting a profile deletes its addresses through the ebook reader's
profile purge. Its deliveries stay for the hourly limit, without the address's name.

## Sending

A large book takes longer than a request may, so a send runs in the background and the client
polls it.

1. The client makes a UUID for the send. Repeating the request with that UUID sends nothing and
   returns the delivery, also when the send would no longer be allowed. Reusing it for another
   book or address is a conflict.
2. The server checks permission, book, format, size and the hourly limit, records a `running`
   delivery and answers 202.
3. A server sends three books at a time, and one per account. The rest wait their turn.
4. The outcome is recorded with a failure code. `not_sent`, `rejected` and `too_large` mean
   nothing was delivered. `uncertain` and `interrupted` mean the email may still arrive.

A send ends within 40 minutes. One still `running` after 45 lost its server and reads as
`interrupted`. When a server shuts down, waiting sends end as `not_sent` and the ones under way
get the time other background work gets. A media mount that stops answering ends a send as
`unreadable` or `not_sent` and doesn't hold up the others. Silo never retries by itself, since a retry after `uncertain` could deliver the
book twice. Deliveries are kept for a week and left out of backups.

`succeeded` means the mail server accepted the message. The receiving service can still drop it,
for example because the sender isn't approved, and Silo doesn't learn of that.

## Formats and size

EPUB and PDF are sent as they are. MOBI, AZW and AZW3 are sent as EPUB while the server's
Kindle conversion is on, and can't be sent while it is off, because few apps and services still
take those formats. Other formats are refused.

The limit is 50 MiB unless an administrator sets `ebook_email.max_size_mb`, from 1 to 100, on the
Email settings page. Email encoding adds about a third to the size, and many mail servers
accept 25 MB or less. When the server announces its limit, a larger message
fails as `too_large` before any of the book is transmitted.

## Clients

The web app has the button on the ebook page and the settings page. The Apple, Android and Roku
apps have neither. The operations are open to any client that acts as a profile.
