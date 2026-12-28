package ebookmail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Silo-Server/silo-server/internal/mail"
)

// fakeSender passes each message on, then fails with err.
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

// fakeAccounts lets one account send, and gives the profile "child" the
// addresses of the profile "reader".
type fakeAccounts struct{ policy func() Policy }

func (f fakeAccounts) EbookEmailPolicy(context.Context, int) (Policy, error) { return f.policy(), nil }
func (fakeAccounts) EbookEmailAddressBook(_ context.Context, owner Owner) (AddressBook, error) {
	if owner.ProfileID == "child" {
		return AddressBook{Owner: Owner{UserID: owner.UserID, ProfileID: "reader"}, ReadOnly: true}, nil
	}
	return AddressBook{Owner: owner}, nil
}

type noSettings struct{}

func (noSettings) Get(context.Context, string) (string, error) { return "", nil }

func allow() Policy { return Policy{Allowed: true, PerHour: 5} }

func testService(t *testing.T, sender *fakeSender, policy func() Policy) (*Service, *pgxpool.Pool, Owner) {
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
	svc := NewService(t.Context(), NewStore(pool), sender, fakeAccounts{policy}, noSettings{})
	return svc, pool, Owner{UserID: userID, ProfileID: "reader"}
}

func addAddress(t *testing.T, svc *Service, owner Owner, name, address string, isDefault bool) Destination {
	t.Helper()
	d, err := svc.CreateDestination(t.Context(), owner, name, address, isDefault)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func sendRequest(d Destination) SendRequest {
	return SendRequest{DeliveryID: uuid.NewString(), ContentID: "book", FileID: 7, DestinationID: d.ID, Book: func(context.Context) (Book, error) {
		return Book{Open: func(context.Context) (*OpenBook, error) {
			return &OpenBook{Name: "Dune.epub", ContentType: "application/epub+zip", Size: 4, Content: io.NopCloser(bytes.NewReader([]byte("book")))}, nil
		}}, nil
	}}
}

// outcome waits for a delivery to end.
func outcome(t *testing.T, svc *Service, owner Owner, id string) Delivery {
	t.Helper()
	for {
		got, err := svc.Delivery(t.Context(), owner, id)
		if err != nil {
			t.Fatal(err)
		}
		if got.State != StateRunning {
			return got
		}
		time.Sleep(5 * time.Millisecond) //nolint:forbidigo // the background send signals nothing but its stored outcome
	}
}

// One address is the default while any exist, through every change.
func TestDestinationDefaultDB(t *testing.T) {
	svc, _, owner := testService(t, &fakeSender{}, allow)
	ctx := t.Context()
	expect := func(step, want string) {
		t.Helper()
		list, err := svc.Destinations(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, d := range list {
			if d.IsDefault {
				got = append(got, d.Name)
			}
		}
		if !slices.Equal(got, []string{want}) {
			t.Errorf("%s: default = %v, want %s", step, got, want)
		}
	}
	work := addAddress(t, svc, owner, "Work", "a@example.test", false)
	expect("first address", "Work")
	home := addAddress(t, svc, owner, "Home", "b@example.test", true)
	expect("new default", "Home")
	if _, err := svc.UpdateDestination(ctx, owner, home.ID, DestinationPatch{IsDefault: new(false)}); !errors.Is(err, ErrDefaultRequired) {
		t.Errorf("clearing the default = %v, want ErrDefaultRequired", err)
	}
	if _, err := svc.UpdateDestination(ctx, owner, work.ID, DestinationPatch{IsDefault: new(true)}); err != nil {
		t.Fatal(err)
	}
	expect("moved default", "Work")
	if err := svc.DeleteDestination(ctx, owner, work.ID); err != nil {
		t.Fatal(err)
	}
	expect("deleted default", "Home")
	if _, err := svc.CreateDestination(ctx, owner, "Again", "B@example.test", false); !errors.Is(err, ErrDuplicateAddress) {
		t.Errorf("saving an address twice = %v, want ErrDuplicateAddress", err)
	}
}

func TestSendDB(t *testing.T) {
	sender := &fakeSender{sent: make(chan mail.Message, 10)}
	policy := allow()
	svc, pool, owner := testService(t, sender, func() Policy { return policy })
	ctx := t.Context()
	d := addAddress(t, svc, owner, "Work", "reader@example.test", false)

	req := sendRequest(d)
	if _, err := svc.Send(ctx, owner, req); err != nil {
		t.Fatal(err)
	}
	if msg := <-sender.sent; !slices.Equal(msg.To, []string{"reader@example.test"}) || msg.TextBody != "book" || msg.Attachments[0].Filename != "Dune.epub" {
		t.Errorf("sent %+v", msg)
	}
	if got := outcome(t, svc, owner, req.DeliveryID); got.State != StateSucceeded {
		t.Errorf("delivery = %+v, want succeeded", got)
	}
	other := req
	other.FileID = 8
	if _, err := svc.Send(ctx, owner, other); !errors.Is(err, ErrDeliveryConflict) {
		t.Errorf("reused id = %v, want ErrDeliveryConflict", err)
	}

	// Another profile of the account cannot use or read the address.
	sibling := Owner{UserID: owner.UserID, ProfileID: "sibling"}
	if _, err := svc.Send(ctx, sibling, sendRequest(d)); !errors.Is(err, ErrDestinationNotFound) {
		t.Errorf("sibling's send = %v, want ErrDestinationNotFound", err)
	}
	if _, err := svc.Delivery(ctx, sibling, req.DeliveryID); !errors.Is(err, ErrDeliveryNotFound) {
		t.Errorf("sibling's read = %v, want ErrDeliveryNotFound", err)
	}

	sender.err = mail.ErrTooLarge
	failed := sendRequest(d)
	if _, err := svc.Send(ctx, owner, failed); err != nil {
		t.Fatal(err)
	}
	if got := outcome(t, svc, owner, failed.DeliveryID); got.State != StateFailed || got.Failure != FailureTooLarge {
		t.Errorf("refused delivery = %+v, want too_large", got)
	}
	<-sender.sent

	// A send whose server died is reported failed rather than running forever.
	if _, err := pool.Exec(ctx, `UPDATE ebook_email_deliveries SET state = 'running', created_at = now() - interval '46 minutes' WHERE user_id = $1 AND id = $2`,
		owner.UserID, failed.DeliveryID); err != nil {
		t.Fatal(err)
	}
	if got := outcome(t, svc, owner, failed.DeliveryID); got.Failure != FailureInterrupted {
		t.Errorf("abandoned delivery = %+v, want interrupted", got)
	}

	// The hourly limit counts every profile of the account.
	if _, err := pool.Exec(ctx, `INSERT INTO ebook_email_deliveries (user_id, profile_id, id, content_id, file_id, destination_id, destination_name)
		SELECT $1, 'sibling', gen_random_uuid(), 'book', 7, 'x', 'x' FROM generate_series(1, 3)`, owner.UserID); err != nil {
		t.Fatal(err)
	}
	limited, isLimited := errors.AsType[*RateLimitError](func() error { _, err := svc.Send(ctx, owner, sendRequest(d)); return err }())
	if !isLimited || limited.RetryAfter <= 0 || limited.RetryAfter > time.Hour {
		t.Errorf("send over the limit = %+v, want a wait of up to an hour", limited)
	}

	// Without the permission nothing more is sent, but a repeat of an earlier
	// request, whose answer the client may have lost, still says it was.
	policy = Policy{}
	if _, err := svc.Send(ctx, owner, sendRequest(d)); !errors.Is(err, ErrNotAllowed) {
		t.Errorf("send without permission = %v, want ErrNotAllowed", err)
	}
	if got, err := svc.Send(ctx, owner, req); err != nil || got.State != StateSucceeded {
		t.Errorf("repeated send = %+v, %v", got, err)
	}
	if n := len(sender.sent); n != 0 {
		t.Errorf("%d more books sent", n)
	}
}

// A child profile sends to the primary profile's addresses and changes none.
func TestChildProfileDB(t *testing.T) {
	sender := &fakeSender{sent: make(chan mail.Message, 1)}
	svc, _, owner := testService(t, sender, allow)
	ctx := t.Context()
	d := addAddress(t, svc, owner, "Work", "reader@example.test", false)
	child := Owner{UserID: owner.UserID, ProfileID: "child"}
	if list, err := svc.Destinations(ctx, child); err != nil || len(list) != 1 || list[0].ID != d.ID {
		t.Errorf("child's addresses = %+v, %v, want the primary profile's", list, err)
	}
	if _, err := svc.CreateDestination(ctx, child, "Mine", "child@example.test", true); !errors.Is(err, ErrAddressesManaged) {
		t.Errorf("child's new address = %v, want ErrAddressesManaged", err)
	}
	if _, err := svc.UpdateDestination(ctx, child, d.ID, DestinationPatch{Address: new("child@example.test")}); !errors.Is(err, ErrAddressesManaged) {
		t.Errorf("child's change = %v, want ErrAddressesManaged", err)
	}
	if err := svc.DeleteDestination(ctx, child, d.ID); !errors.Is(err, ErrAddressesManaged) {
		t.Errorf("child's delete = %v, want ErrAddressesManaged", err)
	}
	req := sendRequest(d)
	if _, err := svc.Send(ctx, child, req); err != nil {
		t.Fatal(err)
	}
	if msg := <-sender.sent; !slices.Equal(msg.To, []string{"reader@example.test"}) {
		t.Errorf("child's book went to %v", msg.To)
	}
	if got := outcome(t, svc, child, req.DeliveryID); got.State != StateSucceeded {
		t.Errorf("child's delivery = %+v, want succeeded", got)
	}
}

// A send can wait its turn for many minutes. What changed meanwhile counts.
func TestQueuedSendDB(t *testing.T) {
	for name, tt := range map[string]struct {
		change  func(*testing.T, *Service, Owner, Destination, *atomic.Pointer[Policy])
		sentTo  string
		failure string
	}{
		"permission lost": {failure: FailureNotSent, change: func(_ *testing.T, _ *Service, _ Owner, _ Destination, p *atomic.Pointer[Policy]) {
			p.Store(new(Policy{}))
		}},
		"address deleted": {failure: FailureNotSent, change: func(t *testing.T, svc *Service, owner Owner, d Destination, _ *atomic.Pointer[Policy]) {
			if err := svc.DeleteDestination(t.Context(), owner, d.ID); err != nil {
				t.Fatal(err)
			}
		}},
		"address corrected": {sentTo: "new@example.test", change: func(t *testing.T, svc *Service, owner Owner, d Destination, _ *atomic.Pointer[Policy]) {
			if _, err := svc.UpdateDestination(t.Context(), owner, d.ID, DestinationPatch{Address: new("new@example.test")}); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			sender := &fakeSender{sent: make(chan mail.Message)}
			var policy atomic.Pointer[Policy]
			policy.Store(new(allow()))
			svc, _, owner := testService(t, sender, func() Policy { return *policy.Load() })
			d := addAddress(t, svc, owner, "Work", "reader@example.test", false)

			// Another of the account's books has its turn.
			release, err := svc.waitTurn(t.Context(), owner.UserID)
			if err != nil {
				t.Fatal(err)
			}
			req := sendRequest(d)
			if _, err := svc.Send(t.Context(), owner, req); err != nil {
				t.Fatal(err)
			}
			tt.change(t, svc, owner, d, &policy)
			release()
			if tt.sentTo != "" {
				if msg := <-sender.sent; !slices.Equal(msg.To, []string{tt.sentTo}) {
					t.Errorf("sent to %v, want %s", msg.To, tt.sentTo)
				}
			}
			if got := outcome(t, svc, owner, req.DeliveryID); got.Failure != tt.failure {
				t.Errorf("delivery = %+v, want failure %q", got, tt.failure)
			}
		})
	}
}

// Shutdown ends what still waits its turn as unsent, and lasts until the
// outcome is stored.
func TestShutdownDB(t *testing.T) {
	first, pool, owner := testService(t, &fakeSender{}, allow)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	svc := NewService(ctx, NewStore(pool), &fakeSender{}, fakeAccounts{allow}, noSettings{})
	d := addAddress(t, first, owner, "Work", "reader@example.test", false)
	if _, err := svc.waitTurn(t.Context(), owner.UserID); err != nil {
		t.Fatal(err)
	}
	req := sendRequest(d)
	if _, err := svc.Send(t.Context(), owner, req); err != nil {
		t.Fatal(err)
	}
	stop()
	<-svc.Done()
	if got, err := svc.Delivery(t.Context(), owner, req.DeliveryID); err != nil || got.Failure != FailureNotSent {
		t.Errorf("waiting delivery = %+v, %v, want not_sent", got, err)
	}
	if _, err := svc.Send(t.Context(), owner, sendRequest(d)); !errors.Is(err, ErrStopping) {
		t.Errorf("send while stopping = %v, want ErrStopping", err)
	}
}
