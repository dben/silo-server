package ebookmail

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Silo-Server/silo-server/internal/mail"
)

// Service manages a profile's addresses and sends books to them.
type Service struct {
	store    *Store
	sender   Sender
	accounts Accounts
	settings mail.SettingReader
	slots    chan struct{}
	reads    chan struct{}

	// stop is closed when the server shuts down: a send that still waits its
	// turn then ends unsent. done is closed once every send is recorded.
	stop <-chan struct{}
	done chan struct{}

	mu       sync.Mutex
	stopping bool
	sends    sync.WaitGroup
	turns    map[int]*turn
}

// NewService returns a service that sends until ctx ends.
func NewService(ctx context.Context, store *Store, sender Sender, accounts Accounts, settings mail.SettingReader) *Service {
	s := &Service{store: store, sender: sender, accounts: accounts, settings: settings,
		slots: make(chan struct{}, sendSlots), reads: make(chan struct{}, readSlots),
		stop: ctx.Done(), done: make(chan struct{}), turns: map[int]*turn{}}
	context.AfterFunc(ctx, func() {
		s.mu.Lock()
		s.stopping = true
		s.mu.Unlock()
		s.sends.Wait()
		close(s.done)
	})
	return s
}

// Done is closed once the service was stopped and its last send is recorded.
func (s *Service) Done() <-chan struct{} { return s.done }

// Capability reports what the profile may do. The sender address is told only
// to an account that may send, which may have to approve it where it receives
// the books.
func (s *Service) Capability(ctx context.Context, owner Owner) (Capability, error) {
	from, err := s.sender.FromAddress(ctx)
	if err != nil && !errors.Is(err, mail.ErrNotConfigured) {
		return Capability{}, fmt.Errorf("read mail settings: %w", err)
	}
	c := Capability{Configured: err == nil}
	policy, err := s.accounts.EbookEmailPolicy(ctx, owner.UserID)
	if err != nil {
		return Capability{}, fmt.Errorf("ebook email permission: %w", err)
	}
	if c.Allowed = policy.Allowed; c.Allowed {
		c.FromAddress = from
	}
	book, err := s.accounts.EbookEmailAddressBook(ctx, owner)
	if err != nil {
		return Capability{}, fmt.Errorf("ebook email addresses: %w", err)
	}
	c.CanEditDestinations = !book.ReadOnly
	c.MaxAttachmentBytes, err = s.maxBytes(ctx)
	return c, err
}

// maxBytes reads the size limit.
func (s *Service) maxBytes(ctx context.Context) (int64, error) {
	raw, err := s.settings.Get(ctx, SettingMaxSizeMB)
	if err != nil {
		return 0, fmt.Errorf("read setting %s: %w", SettingMaxSizeMB, err)
	}
	size, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || size < 1 || size > MaxSizeMB {
		size = DefaultMaxSizeMB
	}
	return int64(size) << 20, nil
}

func (s *Service) requireAllowed(ctx context.Context, userID int) (Policy, error) {
	policy, err := s.accounts.EbookEmailPolicy(ctx, userID)
	if err != nil {
		return Policy{}, fmt.Errorf("ebook email permission: %w", err)
	}
	if !policy.Allowed {
		return Policy{}, ErrNotAllowed
	}
	return policy, nil
}

// editable finds the addresses the profile may change.
func (s *Service) editable(ctx context.Context, owner Owner) (Owner, error) {
	book, err := s.accounts.EbookEmailAddressBook(ctx, owner)
	if err != nil {
		return Owner{}, err
	}
	if book.ReadOnly {
		return Owner{}, ErrAddressesManaged
	}
	return book.Owner, nil
}

// Destinations lists the addresses the profile sends to. Reading and deleting
// them stays possible after the account loses the permission.
func (s *Service) Destinations(ctx context.Context, owner Owner) ([]Destination, error) {
	book, err := s.accounts.EbookEmailAddressBook(ctx, owner)
	if err != nil {
		return nil, err
	}
	return s.store.Destinations(ctx, book.Owner)
}

func (s *Service) CreateDestination(ctx context.Context, owner Owner, name, address string, isDefault bool) (Destination, error) {
	if _, err := s.requireAllowed(ctx, owner.UserID); err != nil {
		return Destination{}, err
	}
	owner, err := s.editable(ctx, owner)
	if err != nil {
		return Destination{}, err
	}
	if name, err = normalizeName(name); err != nil {
		return Destination{}, err
	}
	if address, err = normalizeAddress(address); err != nil {
		return Destination{}, err
	}
	return s.store.CreateDestination(ctx, owner, name, address, isDefault)
}

func (s *Service) UpdateDestination(ctx context.Context, owner Owner, id string, patch DestinationPatch) (Destination, error) {
	if _, err := s.requireAllowed(ctx, owner.UserID); err != nil {
		return Destination{}, err
	}
	owner, err := s.editable(ctx, owner)
	if err != nil {
		return Destination{}, err
	}
	if patch.Name != nil {
		name, err := normalizeName(*patch.Name)
		if err != nil {
			return Destination{}, err
		}
		patch.Name = &name
	}
	if patch.Address != nil {
		address, err := normalizeAddress(*patch.Address)
		if err != nil {
			return Destination{}, err
		}
		patch.Address = &address
	}
	return s.store.UpdateDestination(ctx, owner, id, patch)
}

func (s *Service) DeleteDestination(ctx context.Context, owner Owner, id string) error {
	owner, err := s.editable(ctx, owner)
	if err != nil {
		return err
	}
	return s.store.DeleteDestination(ctx, owner, id)
}

func (s *Service) Delivery(ctx context.Context, owner Owner, id string) (Delivery, error) {
	return s.store.Delivery(ctx, owner, id)
}

// SendRequest names a book and where to send it.
type SendRequest struct {
	DeliveryID    string
	ContentID     string
	FileID        int
	DestinationID string
	// Book finds the file and checks that the profile may read it.
	Book func(ctx context.Context) (Book, error)
}

// Send records the delivery and sends the book in the background: a large book
// takes longer than a request may. A repeated delivery id sends nothing and
// returns the delivery as it stands.
func (s *Service) Send(ctx context.Context, owner Owner, req SendRequest) (Delivery, error) {
	same := func(d Delivery) bool {
		return d.ContentID == req.ContentID && d.FileID == req.FileID && d.DestinationID == req.DestinationID
	}
	// A repeat is answered before anything that may have changed since the
	// first request. Refusing it would read as nothing having been sent.
	if stored, err := s.store.Delivery(ctx, owner, req.DeliveryID); err == nil {
		if !same(stored) {
			return Delivery{}, ErrDeliveryConflict
		}
		return stored, nil
	} else if !errors.Is(err, ErrDeliveryNotFound) {
		return Delivery{}, err
	}
	policy, err := s.requireAllowed(ctx, owner.UserID)
	if err != nil {
		return Delivery{}, err
	}
	if _, err := s.sender.FromAddress(ctx); errors.Is(err, mail.ErrNotConfigured) {
		return Delivery{}, ErrNotConfigured
	} else if err != nil {
		return Delivery{}, fmt.Errorf("read mail settings: %w", err)
	}
	book, err := req.Book(ctx)
	if err != nil {
		return Delivery{}, err
	}
	limit, err := s.maxBytes(ctx)
	if err != nil {
		return Delivery{}, err
	}
	if book.Size > limit {
		return Delivery{}, ErrTooLarge
	}
	destination, err := s.destination(ctx, owner, req.DestinationID)
	if err != nil {
		return Delivery{}, err
	}
	if !s.beginSend() {
		return Delivery{}, ErrStopping
	}
	delivery, begun, err := s.store.BeginDelivery(ctx, owner, Delivery{ID: req.DeliveryID, ContentID: req.ContentID, FileID: req.FileID,
		DestinationID: destination.ID, DestinationName: destination.Name}, policy.PerHour)
	if err != nil || !begun {
		s.sends.Done()
		if err == nil && !same(delivery) {
			err = ErrDeliveryConflict
		}
		if err != nil {
			return Delivery{}, err
		}
		return delivery, nil
	}
	go s.run(context.WithoutCancel(ctx), owner, delivery, book)
	return delivery, nil
}

// destination reads one of the addresses the profile sends to.
func (s *Service) destination(ctx context.Context, owner Owner, id string) (Destination, error) {
	book, err := s.accounts.EbookEmailAddressBook(ctx, owner)
	if err != nil {
		return Destination{}, err
	}
	return s.store.Destination(ctx, book.Owner, id)
}

// beginSend counts a send that shutdown waits for, or returns false once the
// server is stopping.
func (s *Service) beginSend() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return false
	}
	s.sends.Add(1)
	return true
}

func (s *Service) run(ctx context.Context, owner Owner, delivery Delivery, book Book) {
	defer s.sends.Done()
	failure := FailureInterrupted
	defer func() {
		if r := recover(); r != nil {
			slog.ErrorContext(ctx, "ebook email panicked", "component", "ebookmail", "file_id", delivery.FileID, "panic", r)
		}
		finishCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		if err := s.store.FinishDelivery(finishCtx, owner, delivery.ID, failure); err != nil {
			slog.ErrorContext(ctx, "recording ebook email outcome failed", "component", "ebookmail", "file_id", delivery.FileID, "error", err)
		}
	}()
	sendCtx, cancel := context.WithTimeout(ctx, sendDeadline)
	defer cancel()
	var err error
	if failure, err = s.deliver(sendCtx, owner, delivery, book); err != nil {
		slog.WarnContext(ctx, "ebook email failed", "component", "ebookmail", "user_id", owner.UserID, "file_id", delivery.FileID,
			"failure", failure, "error", err)
	}
}

// deliver sends one book, returning the failure to record with its cause.
func (s *Service) deliver(ctx context.Context, owner Owner, delivery Delivery, book Book) (string, error) {
	release, err := s.waitTurn(ctx, owner.UserID)
	if err != nil {
		return FailureNotSent, err
	}
	defer release()
	// The wait may have been long, so check again what the request was allowed
	// by. Opening the book does the same for the file.
	if _, err := s.requireAllowed(ctx, owner.UserID); err != nil {
		return FailureNotSent, err
	}
	destination, err := s.destination(ctx, owner, delivery.DestinationID)
	if err != nil {
		return FailureNotSent, err
	}
	limit, err := s.maxBytes(ctx)
	if err != nil {
		return FailureNotSent, err
	}
	open, err := s.open(ctx, book)
	if err != nil {
		return FailureUnreadable, err
	}
	defer func() { _ = open.Content.Close() }()
	if open.Size > limit {
		return FailureTooLarge, ErrTooLarge
	}
	title := strings.TrimSuffix(open.Name, filepath.Ext(open.Name))
	msg := mail.Message{
		To:       []string{destination.Address},
		Subject:  title,
		TextBody: title,
		Attachments: []mail.Attachment{{
			Filename: open.Name, ContentType: open.ContentType, Content: open.Content, Size: open.Size,
		}},
	}
	// The mail package holds a send to its own time once connected, so start
	// none that could outlast this delivery.
	timeout := mail.SendTimeout(msg) + time.Minute
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < timeout {
		return FailureNotSent, context.DeadlineExceeded
	}
	// It can't end a read of the book that hangs, but closing the book does.
	stopReading := time.AfterFunc(timeout, func() { _ = open.Content.Close() })
	defer stopReading.Stop()
	err = s.sender.Send(ctx, msg)
	var failure string
	switch {
	case err == nil:
		return "", nil
	case errors.Is(err, mail.ErrTooLarge):
		failure = FailureTooLarge
	case errors.Is(err, mail.ErrRejected):
		failure = FailureRejected
	case errors.Is(err, mail.ErrNotSent), errors.Is(err, mail.ErrNotConfigured):
		failure = FailureNotSent
	default:
		failure = FailureUncertain
	}
	// The mail server's answer may quote the address.
	return failure, errors.New(strings.ReplaceAll(err.Error(), destination.Address, "<address>"))
}
