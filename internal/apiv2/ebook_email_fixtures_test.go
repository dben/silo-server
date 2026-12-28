package apiv2

import (
	"context"
	"net/http"
	"time"

	catalogpkg "github.com/Silo-Server/silo-server/internal/catalog"
	"github.com/Silo-Server/silo-server/internal/ebookmail"
	"github.com/Silo-Server/silo-server/internal/models"
)

type fakeEbookEmailFiles struct{}

func (fakeEbookEmailFiles) ResolveReaderFile(context.Context, string, int, catalogpkg.AccessFilter) (*models.MediaFile, error) {
	return &models.MediaFile{ID: 12}, nil
}
func (fakeEbookEmailFiles) ServeReaderFile(http.ResponseWriter, *http.Request, *models.MediaFile) error {
	return nil
}
func (fakeEbookEmailFiles) EbookEmailFormats(context.Context) []string {
	return []string{"epub", "pdf"}
}
func (fakeEbookEmailFiles) EmailBook(context.Context, *models.MediaFile) (ebookmail.Book, error) {
	return ebookmail.Book{Size: 1000}, nil
}

// fakeEbookEmail knows one saved address and refuses profile p-owner nothing.
type fakeEbookEmail struct{}

var ebookEmailFixtureTime = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func (fakeEbookEmail) Capability(context.Context, int) (ebookmail.Capability, error) {
	return ebookmail.Capability{Configured: true, Allowed: true, FromAddress: "silo@example.test"}, nil
}
func (fakeEbookEmail) Destinations(context.Context, ebookmail.Owner) ([]ebookmail.Destination, error) {
	return []ebookmail.Destination{{ID: "41", Name: "Kindle", Address: "reader@example.test", IsDefault: true, CreatedAt: ebookEmailFixtureTime}}, nil
}
func (fakeEbookEmail) CreateDestination(_ context.Context, _ ebookmail.Owner, name, address string, isDefault bool) (ebookmail.Destination, error) {
	if address == "reader@example.test" {
		return ebookmail.Destination{}, ebookmail.ErrDuplicateAddress
	}
	return ebookmail.Destination{ID: "42", Name: name, Address: address, IsDefault: isDefault, CreatedAt: ebookEmailFixtureTime}, nil
}
func (fakeEbookEmail) UpdateDestination(context.Context, ebookmail.Owner, string, ebookmail.DestinationPatch) (ebookmail.Destination, error) {
	return ebookmail.Destination{}, ebookmail.ErrDefaultRequired
}
func (fakeEbookEmail) DeleteDestination(context.Context, ebookmail.Owner, string) error { return nil }
func (fakeEbookEmail) Send(_ context.Context, _ ebookmail.Owner, req ebookmail.SendRequest) (ebookmail.Delivery, error) {
	if req.DestinationID != "41" {
		return ebookmail.Delivery{}, ebookmail.ErrDestinationNotFound
	}
	return ebookmail.Delivery{ID: req.DeliveryID, ContentID: req.ContentID, FileID: req.FileID, DestinationID: "41", DestinationName: "Kindle",
		State: ebookmail.StateRunning, CreatedAt: ebookEmailFixtureTime}, nil
}
func (fakeEbookEmail) Delivery(_ context.Context, _ ebookmail.Owner, id string) (ebookmail.Delivery, error) {
	return ebookmail.Delivery{ID: id, ContentID: "book-one", FileID: 12, DestinationID: "41", DestinationName: "Kindle",
		State: ebookmail.StateFailed, Failure: ebookmail.FailureTooLarge, CreatedAt: ebookEmailFixtureTime, FinishedAt: new(ebookEmailFixtureTime.Add(9 * time.Second))}, nil
}

func ebookEmailFixtureCases() []fixtureCase {
	viewer := with(bearer(memberToken), "X-Profile-Id", "p-owner")
	const delivery = "3fa85f64-5717-4562-b3fc-2c963f66afa6"
	send := func(destination string) string {
		return `{"delivery_id":"` + delivery + `","content_id":"book-one","file_id":"12","destination_id":"` + destination + `"}`
	}
	return []fixtureCase{
		{name: "ebook_email_capability", operationID: "getEbookEmailCapability", method: "GET", path: Prefix + "/capabilities/ebook-email", headers: viewer, status: 200, schema: "#/components/schemas/EbookEmailCapability", assertHeaders: []string{"Content-Type", "Cache-Control"}, scenario: "An account that may email ebooks reads the sender address to approve at its e-reader's service."},
		{name: "ebook_email_destinations", operationID: "listEbookEmailDestinations", method: "GET", path: ebookEmailDestinationsPath, headers: viewer, status: 200, schema: "#/components/schemas/CollectionEbookEmailDestination", assertHeaders: []string{"Content-Type"}, scenario: "The profile's saved addresses, one of them the default."},
		{name: "ebook_email_destination_created", operationID: "createEbookEmailDestination", method: "POST", path: ebookEmailDestinationsPath, headers: viewer, body: `{"name":"Kobo","address":"kobo@example.test"}`, status: 201, schema: "#/components/schemas/EbookEmailDestination", assertHeaders: []string{"Content-Type", "Location"}, scenario: "A new address answers with its resource."},
		{name: "ebook_email_destination_duplicate", operationID: "createEbookEmailDestination", method: "POST", path: ebookEmailDestinationsPath, headers: viewer, body: `{"name":"Kindle","address":"reader@example.test"}`, status: 422, schema: "#/components/schemas/Problem", assertHeaders: []string{"Content-Type"}, scenario: "An address the profile already saved is refused on its field."},
		{name: "ebook_email_sent", operationID: "sendEbookEmail", method: "POST", path: ebookEmailDeliveriesPath, headers: viewer, body: send("41"), status: 202, schema: "#/components/schemas/EbookEmailDelivery", assertHeaders: []string{"Content-Type", "Location", "Retry-After"}, scenario: "A send is accepted and polled for its outcome."},
		{name: "ebook_email_unknown_destination", operationID: "sendEbookEmail", method: "POST", path: ebookEmailDeliveriesPath, headers: viewer, body: send("99"), status: 404, schema: "#/components/schemas/Problem", assertHeaders: []string{"Content-Type"}, scenario: "An address of another profile is not found."},
		{name: "ebook_email_failed", operationID: "getEbookEmailDelivery", method: "GET", path: ebookEmailDeliveriesPath + "/" + delivery, headers: viewer, status: 200, schema: "#/components/schemas/EbookEmailDelivery", assertHeaders: []string{"Content-Type", "Cache-Control"}, scenario: "A finished delivery names why it failed."},
	}
}
