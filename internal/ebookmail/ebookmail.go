// Package ebookmail emails ebooks to the addresses a profile saved
// (docs/architecture/ebook-email.md).
package ebookmail

import (
	"context"
	"errors"
	"io"
	netmail "net/mail"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Silo-Server/silo-server/internal/mail"
)

const (
	// SettingMaxSizeMB is the server setting for the largest book sent, in MiB.
	SettingMaxSizeMB = "ebook_email.max_size_mb"
	// DefaultMaxSizeMB applies while the setting is unset. Few mail servers
	// take more.
	DefaultMaxSizeMB = 50
	// MaxSizeMB is the most the setting may be. A larger book could outlast
	// sendDeadline at the slowest upload the mail package waits for.
	MaxSizeMB = 100
	// MaxDestinations is how many addresses one profile may save.
	MaxDestinations = 10

	maxNameLength    = 60
	maxAddressLength = 254

	// sendDeadline is the longest a send runs, counted from its request. One
	// still unfinished at staleAfter lost its server.
	sendDeadline = 40 * time.Minute
	staleAfter   = 45 * time.Minute
	retention    = 7 * 24 * time.Hour
	// openTimeout bounds opening a book, which may convert it first.
	openTimeout = 5 * time.Minute
	// sendSlots is how many books one server sends at a time.
	sendSlots = 3
	// readSlots is how many books one server has open for sending. Sends use
	// at most sendSlots; the rest are room for reads left behind on a media
	// mount that stopped answering.
	readSlots = 8
)

var (
	ErrNotAllowed          = errors.New("emailing ebooks is not allowed for this account")
	ErrNotConfigured       = errors.New("the server cannot send email")
	ErrDestinationNotFound = errors.New("ebook email destination not found")
	ErrDeliveryNotFound    = errors.New("ebook email delivery not found")
	ErrDuplicateAddress    = errors.New("this address is already saved")
	ErrDestinationLimit    = errors.New("the profile has as many addresses as it may save")
	ErrInvalidName         = errors.New("name must be 1 to 60 characters")
	ErrInvalidAddress      = errors.New("address must be one email address")
	ErrDefaultRequired     = errors.New("choose another default address instead")
	ErrDeliveryConflict    = errors.New("the delivery id was used for another book or address")
	ErrTooLarge            = errors.New("the book is too large to email")
	// ErrAddressesManaged refuses a child profile's change to the addresses.
	ErrAddressesManaged = errors.New("the primary profile manages these addresses")
	// ErrStopping refuses a send while the server shuts down.
	ErrStopping = errors.New("the server is shutting down")
)

// RateLimitError reports the account's hourly limit and when it next frees.
type RateLimitError struct{ RetryAfter time.Duration }

func (*RateLimitError) Error() string { return "too many books emailed in the last hour" }

// Destination is one saved address.
type Destination struct {
	ID        string
	Name      string
	Address   string
	IsDefault bool
	CreatedAt time.Time
}

// DestinationPatch changes the fields that are set.
type DestinationPatch struct {
	Name      *string
	Address   *string
	IsDefault *bool
}

// State of a delivery.
const (
	StateRunning   = "running"
	StateSucceeded = "succeeded"
	StateFailed    = "failed"
)

// Failure says why a delivery failed.
const (
	// FailureTooLarge: over the size limit once converted, or refused by
	// the mail server for its size.
	FailureTooLarge = "too_large"
	// FailureRejected: refused by the mail server for another reason.
	FailureRejected = "rejected"
	// FailureNotSent: the mail server was not reached or took no message, or
	// the account lost the permission or the address while the send waited.
	FailureNotSent = "not_sent"
	// FailureUncertain: the connection failed after the message was sent, so
	// it may still arrive.
	FailureUncertain = "uncertain"
	// FailureUnreadable: the book could not be read or converted.
	FailureUnreadable = "unreadable"
	// FailureInterrupted: the server stopped during the send.
	FailureInterrupted = "interrupted"
)

// Delivery is one request to email a book.
type Delivery struct {
	ID              string
	ContentID       string
	FileID          int
	DestinationID   string
	DestinationName string
	State           string
	Failure         string
	CreatedAt       time.Time
	FinishedAt      *time.Time
}

// Book is a file ready to email. Open is called when the send starts, which
// may be well after the request that allowed it, so it checks again that the
// profile may read the book.
type Book struct {
	// Size is the attachment's size, or 0 when only Open can tell, as for a
	// file that is converted first.
	Size int64
	Open func(ctx context.Context) (*OpenBook, error)
}

// OpenBook is a book's content under the name and type it is sent as.
type OpenBook struct {
	Name        string
	ContentType string
	Size        int64
	Content     io.ReadCloser
}

// Sender is the mail facility a book is sent through.
type Sender interface {
	FromAddress(ctx context.Context) (string, error)
	Send(ctx context.Context, msg mail.Message) error
}

// Policy is what an account's access group lets it do.
type Policy struct {
	Allowed bool
	// PerHour is how many books the account may send in an hour.
	PerHour int
}

// AddressBook is the saved addresses a profile sends to.
type AddressBook struct {
	Owner    Owner
	ReadOnly bool
}

// Accounts answers for the accounts and profiles that send.
type Accounts interface {
	// EbookEmailPolicy reads the account's policy; a disabled account may not
	// send.
	EbookEmailPolicy(ctx context.Context, userID int) (Policy, error)
	// EbookEmailAddressBook finds the addresses of a profile. A child profile
	// uses those of its account's primary profile and can't change them. It
	// returns ErrDestinationNotFound for a profile that no longer exists.
	EbookEmailAddressBook(ctx context.Context, profile Owner) (AddressBook, error)
}

// Capability is what a profile may do and with which limits.
type Capability struct {
	Configured  bool
	Allowed     bool
	FromAddress string
	// CanEditDestinations is false for a child profile.
	CanEditDestinations bool
	MaxAttachmentBytes  int64
}

// validID reports whether id could name a destination: a decimal number, as
// idgen makes them.
func validID(id string) bool {
	return id != "" && len(id) <= 20 && !strings.ContainsFunc(id, func(r rune) bool { return r < '0' || r > '9' })
}

func normalizeName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if n := utf8.RuneCountInString(name); n < 1 || n > maxNameLength || strings.ContainsFunc(name, unicode.IsControl) {
		return "", ErrInvalidName
	}
	return name, nil
}

func normalizeAddress(raw string) (string, error) {
	address := strings.TrimSpace(raw)
	parsed, err := netmail.ParseAddress(address)
	// A display name would parse too, so the whole input must be the address.
	if err != nil || parsed.Address != address || len(address) > maxAddressLength {
		return "", ErrInvalidAddress
	}
	return address, nil
}
