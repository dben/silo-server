package ebookmail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Silo-Server/silo-server/internal/mail"
)

type fakeSender struct {
	sent chan mail.Message
	err  error
}

func (*fakeSender) FromAddress(context.Context) (string, error) { return "silo@example.test", nil }
func (f *fakeSender) Send(_ context.Context, msg mail.Message) error {
	content, err := io.ReadAll(msg.Attachments[0].Content)
	if err != nil {
		return err
	}
	msg.TextBody = string(content)
	f.sent <- msg
	return f.err
}

type nopCloser struct{ *bytes.Reader }

func (nopCloser) Close() error { return nil }

func testService(t *testing.T, sender *fakeSender, allowed *bool) (*Service, *pgxpool.Pool, Owner) {
	t.Helper()
	dsn := os.Getenv("SILO_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("SILO_TEST_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	var userID int
	if err := pool.QueryRow(t.Context(), `INSERT INTO users (username, role) VALUES ($1, 'user') RETURNING id`,
		fmt.Sprintf("ebook-email-%d", time.Now().UnixNano())).Scan(&userID); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), `DELETE FROM users WHERE id = $1`, userID) })
	svc := NewService(NewStore(pool), sender, func(context.Context, int) (bool, error) { return *allowed, nil })
	return svc, pool, Owner{UserID: userID, ProfileID: "reader"}
}

func defaults(t *testing.T, svc *Service, owner Owner) []string {
	t.Helper()
	list, err := svc.Destinations(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, d := range list {
		if d.IsDefault {
			names = append(names, d.Name)
		}
	}
	return names
}

// One address is the default while any exist, through every change.
func TestDestinationDefaultDB(t *testing.T) {
	svc, _, owner := testService(t, &fakeSender{}, new(true))
	ctx := t.Context()
	add := func(name, address string, isDefault bool) Destination {
		t.Helper()
		d, err := svc.CreateDestination(ctx, owner, name, address, isDefault)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	expect := func(step string, want ...string) {
		t.Helper()
		if got := defaults(t, svc, owner); !slices.Equal(got, want) {
			t.Errorf("%s: default = %v, want %v", step, got, want)
		}
	}
	kindle := add("Kindle", "a@example.test", false)
	expect("first address", "Kindle")
	kobo := add("Kobo", "b@example.test", true)
	expect("new default", "Kobo")
	if _, err := svc.UpdateDestination(ctx, owner, kobo.ID, DestinationPatch{IsDefault: new(false)}); !errors.Is(err, ErrDefaultRequired) {
		t.Errorf("clearing the default = %v, want ErrDefaultRequired", err)
	}
	if _, err := svc.UpdateDestination(ctx, owner, kindle.ID, DestinationPatch{IsDefault: new(true)}); err != nil {
		t.Fatal(err)
	}
	expect("moved default", "Kindle")
	if err := svc.DeleteDestination(ctx, owner, kindle.ID); err != nil {
		t.Fatal(err)
	}
	expect("deleted default", "Kobo")
	if _, err := svc.CreateDestination(ctx, owner, "Again", "B@example.test", false); !errors.Is(err, ErrDuplicateAddress) {
		t.Errorf("saving an address twice = %v, want ErrDuplicateAddress", err)
	}
}

func TestSendDB(t *testing.T) {
	sender := &fakeSender{sent: make(chan mail.Message, 10)}
	allowed := true
	svc, pool, owner := testService(t, sender, &allowed)
	ctx := t.Context()
	d, err := svc.CreateDestination(ctx, owner, "Kindle", "reader@example.test", false)
	if err != nil {
		t.Fatal(err)
	}
	book := Book{Open: func(context.Context) (*OpenBook, error) {
		return &OpenBook{Name: "Dune.epub", ContentType: "application/epub+zip", Size: 4, Content: nopCloser{bytes.NewReader([]byte("book"))}}, nil
	}}
	request := func() SendRequest {
		return SendRequest{DeliveryID: uuid.NewString(), ContentID: "book", FileID: 7, DestinationID: d.ID, Book: book}
	}
	outcome := func(id string) Delivery {
		t.Helper()
		for {
			got, err := svc.Delivery(ctx, owner, id)
			if err != nil {
				t.Fatal(err)
			}
			if got.State != StateRunning {
				return got
			}
			time.Sleep(5 * time.Millisecond) //nolint:forbidigo // the background send signals nothing but its stored outcome
		}
	}

	req := request()
	if _, err := svc.Send(ctx, owner, req); err != nil {
		t.Fatal(err)
	}
	if msg := <-sender.sent; !slices.Equal(msg.To, []string{"reader@example.test"}) || msg.TextBody != "book" || msg.Attachments[0].Filename != "Dune.epub" {
		t.Errorf("sent %+v", msg)
	}
	if got := outcome(req.DeliveryID); got.State != StateSucceeded {
		t.Errorf("delivery = %+v, want succeeded", got)
	}

	// A repeat sends nothing, and the same id for another book is refused.
	if got, err := svc.Send(ctx, owner, req); err != nil || got.State != StateSucceeded {
		t.Errorf("repeated send = %+v, %v", got, err)
	}
	other := req
	other.FileID = 8
	if _, err := svc.Send(ctx, owner, other); !errors.Is(err, ErrDeliveryConflict) {
		t.Errorf("reused id = %v, want ErrDeliveryConflict", err)
	}
	if n := len(sender.sent); n != 0 {
		t.Errorf("%d more books sent", n)
	}

	// Another profile of the account cannot use or read the address.
	sibling := Owner{UserID: owner.UserID, ProfileID: "sibling"}
	if _, err := svc.Send(ctx, sibling, request()); !errors.Is(err, ErrDestinationNotFound) {
		t.Errorf("sibling's send = %v, want ErrDestinationNotFound", err)
	}
	if _, err := svc.Delivery(ctx, sibling, req.DeliveryID); !errors.Is(err, ErrDeliveryNotFound) {
		t.Errorf("sibling's read = %v, want ErrDeliveryNotFound", err)
	}

	sender.err = mail.ErrTooLarge
	failed := request()
	if _, err := svc.Send(ctx, owner, failed); err != nil {
		t.Fatal(err)
	}
	if got := outcome(failed.DeliveryID); got.State != StateFailed || got.Failure != FailureTooLarge {
		t.Errorf("refused delivery = %+v, want too_large", got)
	}

	// A send whose server died is reported failed rather than running forever.
	if _, err := pool.Exec(ctx, `UPDATE ebook_email_deliveries SET state = 'running', created_at = now() - interval '31 minutes' WHERE user_id = $1 AND id = $2`,
		owner.UserID, failed.DeliveryID); err != nil {
		t.Fatal(err)
	}
	if got := outcome(failed.DeliveryID); got.Failure != FailureInterrupted {
		t.Errorf("abandoned delivery = %+v, want interrupted", got)
	}

	// The hourly limit counts every profile of the account.
	if _, err := pool.Exec(ctx, `INSERT INTO ebook_email_deliveries (user_id, profile_id, id, content_id, file_id, destination_id, destination_name)
		SELECT $1, 'sibling', gen_random_uuid(), 'book', 7, 'x', 'x' FROM generate_series(1, $2)`, owner.UserID, MaxSendsPerHour); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Send(ctx, owner, request()); func() bool { _, ok := errors.AsType[*RateLimitError](err); return !ok }() {
		t.Errorf("send over the limit = %v, want RateLimitError", err)
	}

	allowed = false
	if _, err := svc.Send(ctx, owner, request()); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("send without permission = %v, want ErrNotAllowed", err)
	}
}
