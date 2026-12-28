package ebookmail

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/Silo-Server/silo-server/internal/mail"
)

// Service manages a profile's addresses and sends books to them.
type Service struct {
	store  *Store
	sender Sender
	// allowed reports whether the account's access group lets it email books.
	allowed func(ctx context.Context, userID int) (bool, error)
	slots   chan struct{}
}

func NewService(store *Store, sender Sender, allowed func(context.Context, int) (bool, error)) *Service {
	return &Service{store: store, sender: sender, allowed: allowed, slots: make(chan struct{}, sendSlots)}
}

// Capability reports what the account may do. The sender address is told only
// to an account that may send, which may have to approve it where it receives
// the books.
func (s *Service) Capability(ctx context.Context, userID int) (Capability, error) {
	from, err := s.sender.FromAddress(ctx)
	if err != nil && !errors.Is(err, mail.ErrNotConfigured) {
		return Capability{}, fmt.Errorf("read mail settings: %w", err)
	}
	c := Capability{Configured: err == nil}
	if c.Allowed, err = s.allowed(ctx, userID); err != nil {
		return Capability{}, fmt.Errorf("ebook email permission: %w", err)
	}
	if c.Allowed {
		c.FromAddress = from
	}
	return c, nil
}

func (s *Service) requireAllowed(ctx context.Context, userID int) error {
	allowed, err := s.allowed(ctx, userID)
	if err != nil {
		return fmt.Errorf("ebook email permission: %w", err)
	}
	if !allowed {
		return ErrNotAllowed
	}
	return nil
}

// Destinations lists the profile's addresses. Reading and deleting them stays
// possible after the account loses the permission.
func (s *Service) Destinations(ctx context.Context, owner Owner) ([]Destination, error) {
	return s.store.Destinations(ctx, owner)
}

func (s *Service) CreateDestination(ctx context.Context, owner Owner, name, address string, isDefault bool) (Destination, error) {
	if err := s.requireAllowed(ctx, owner.UserID); err != nil {
		return Destination{}, err
	}
	name, err := normalizeName(name)
	if err != nil {
		return Destination{}, err
	}
	if address, err = normalizeAddress(address); err != nil {
		return Destination{}, err
	}
	return s.store.CreateDestination(ctx, owner, name, address, isDefault)
}

func (s *Service) UpdateDestination(ctx context.Context, owner Owner, id string, patch DestinationPatch) (Destination, error) {
	if err := s.requireAllowed(ctx, owner.UserID); err != nil {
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
	return s.store.DeleteDestination(ctx, owner, id)
}

func (s *Service) Delivery(ctx context.Context, owner Owner, id string) (Delivery, error) {
	return s.store.Delivery(ctx, owner, id)
}

// SendRequest names a book the caller may already read, and where to send it.
type SendRequest struct {
	DeliveryID    string
	ContentID     string
	FileID        int
	DestinationID string
	Book          Book
}

// Send records the delivery and sends the book in the background: a large book
// takes longer than a request may. A repeated delivery id sends nothing and
// returns the delivery as it stands.
func (s *Service) Send(ctx context.Context, owner Owner, req SendRequest) (Delivery, error) {
	if err := s.requireAllowed(ctx, owner.UserID); err != nil {
		return Delivery{}, err
	}
	same := func(d Delivery) bool {
		return d.ContentID == req.ContentID && d.FileID == req.FileID && d.DestinationID == req.DestinationID
	}
	// A repeat is answered before anything that may have changed since.
	if stored, err := s.store.Delivery(ctx, owner, req.DeliveryID); err == nil {
		if !same(stored) {
			return Delivery{}, ErrDeliveryConflict
		}
		return stored, nil
	} else if !errors.Is(err, ErrDeliveryNotFound) {
		return Delivery{}, err
	}
	if _, err := s.sender.FromAddress(ctx); errors.Is(err, mail.ErrNotConfigured) {
		return Delivery{}, ErrNotConfigured
	} else if err != nil {
		return Delivery{}, fmt.Errorf("read mail settings: %w", err)
	}
	if req.Book.Size > MaxAttachmentBytes {
		return Delivery{}, ErrTooLarge
	}
	destination, err := s.store.Destination(ctx, owner, req.DestinationID)
	if err != nil {
		return Delivery{}, err
	}
	delivery, begun, err := s.store.BeginDelivery(ctx, owner, Delivery{ID: req.DeliveryID, ContentID: req.ContentID, FileID: req.FileID,
		DestinationID: destination.ID, DestinationName: destination.Name})
	if err != nil {
		return Delivery{}, err
	}
	if !begun {
		if !same(delivery) {
			return Delivery{}, ErrDeliveryConflict
		}
		return delivery, nil
	}
	go s.run(context.WithoutCancel(ctx), owner, delivery, destination.Address, req.Book)
	return delivery, nil
}

func (s *Service) run(ctx context.Context, owner Owner, delivery Delivery, address string, book Book) {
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
	if failure, err = s.deliver(sendCtx, address, book); err != nil {
		// The mail server's answer may quote the address.
		slog.WarnContext(ctx, "ebook email failed", "component", "ebookmail", "user_id", owner.UserID, "file_id", delivery.FileID,
			"failure", failure, "error", strings.ReplaceAll(err.Error(), address, "<address>"))
	}
}

// deliver sends one book, returning the failure to record with its cause.
func (s *Service) deliver(ctx context.Context, address string, book Book) (string, error) {
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	case <-ctx.Done():
		return FailureNotSent, ctx.Err()
	}
	open, err := book.Open(ctx)
	if err != nil {
		return FailureUnreadable, err
	}
	defer func() { _ = open.Content.Close() }()
	if open.Size > MaxAttachmentBytes {
		return FailureTooLarge, ErrTooLarge
	}
	title := strings.TrimSuffix(open.Name, filepath.Ext(open.Name))
	msg := mail.Message{
		To:       []string{address},
		Subject:  title,
		TextBody: title,
		Attachments: []mail.Attachment{{
			Filename: open.Name, ContentType: open.ContentType, Content: open.Content, Size: open.Size,
		}},
	}
	// The mail package holds a send to its own time once connected, so start
	// none that could outlast this delivery.
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < mail.SendTimeout(msg)+time.Minute {
		return FailureNotSent, context.DeadlineExceeded
	}
	err = s.sender.Send(ctx, msg)
	switch {
	case err == nil:
		return "", nil
	case errors.Is(err, mail.ErrTooLarge):
		return FailureTooLarge, err
	case errors.Is(err, mail.ErrRejected):
		return FailureRejected, err
	case errors.Is(err, mail.ErrNotSent), errors.Is(err, mail.ErrNotConfigured):
		return FailureNotSent, err
	default:
		return FailureUncertain, err
	}
}
