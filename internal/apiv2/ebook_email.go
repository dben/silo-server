package apiv2

import (
	"context"
	"errors"
	"net/http"

	"github.com/Silo-Server/silo-server/internal/api/handlers"
	catalogpkg "github.com/Silo-Server/silo-server/internal/catalog"
	"github.com/Silo-Server/silo-server/internal/ebookmail"
)

const (
	ebookEmailPath             = Prefix + "/ebook-email"
	ebookEmailDestinationsPath = ebookEmailPath + "/destinations"
	ebookEmailDeliveriesPath   = ebookEmailPath + "/deliveries"
	// ebookEmailPollSeconds is how soon to ask again about a running delivery.
	ebookEmailPollSeconds = "2"
)

// EbookEmailService emails books to a profile's saved addresses.
type EbookEmailService interface {
	Capability(ctx context.Context, owner ebookmail.Owner) (ebookmail.Capability, error)
	Destinations(ctx context.Context, owner ebookmail.Owner) ([]ebookmail.Destination, error)
	CreateDestination(ctx context.Context, owner ebookmail.Owner, name, address string, isDefault bool) (ebookmail.Destination, error)
	UpdateDestination(ctx context.Context, owner ebookmail.Owner, id string, patch ebookmail.DestinationPatch) (ebookmail.Destination, error)
	DeleteDestination(ctx context.Context, owner ebookmail.Owner, id string) error
	Send(ctx context.Context, owner ebookmail.Owner, req ebookmail.SendRequest) (ebookmail.Delivery, error)
	Delivery(ctx context.Context, owner ebookmail.Owner, id string) (ebookmail.Delivery, error)
}

// EbookEmailFileService authorizes a book and opens it for emailing.
type EbookEmailFileService interface {
	EbookEmailFormats(ctx context.Context) []string
	EmailBook(ctx context.Context, owner ebookmail.Owner, contentID string, fileID int, filter catalogpkg.AccessFilter) (ebookmail.Book, error)
}

type EbookEmailCapability struct {
	Capability
	FromAddress        string   `json:"from_address,omitempty" doc:"The address books are sent from, for services that take mail only from approved senders. Absent when the account may not send or email is not configured." example:"silo@example.test"`
	SourceFormats      []string `json:"source_formats" doc:"File formats that can be sent. EPUB and PDF go as they are; MOBI, AZW and AZW3 are listed only while the server converts them to EPUB."`
	MaxAttachmentBytes int64    `json:"max_attachment_bytes" doc:"The largest book sent, as the administrator set it. The mail server's own limit may be lower." example:"52428800"`
	MaxDestinations    int      `json:"max_destinations" doc:"How many addresses one profile may save" example:"10"`
	// CanEditDestinations is told apart from allowed: a child may still send.
	CanEditDestinations bool `json:"can_edit_destinations" doc:"Whether the acting profile may add, change and delete addresses. False for a child profile, which sends to the addresses of the account's primary profile."`
}
type EbookEmailCapabilityOutput struct {
	Status       int
	ETag         string `header:"ETag"`
	CacheControl string `header:"Cache-Control"`
	Body         EbookEmailCapability
}

type EbookEmailDestination struct {
	ID        ID      `json:"id"`
	Name      string  `json:"name" example:"Work"`
	Address   string  `json:"address" example:"reader@example.test"`
	IsDefault bool    `json:"is_default" doc:"The address a send uses when the person picks none. One is the default while any are saved."`
	CreatedAt Instant `json:"created_at"`
}
type EbookEmailDestinationListOutput struct {
	Body Collection[EbookEmailDestination]
}
type EbookEmailDestinationCreateInput struct {
	Body struct {
		Name      string `json:"name" minLength:"1" maxLength:"60"`
		Address   string `json:"address" minLength:"3" maxLength:"254"`
		IsDefault *bool  `json:"is_default,omitempty" doc:"Make this the default. A profile's first address is its default either way."`
	}
}
type EbookEmailDestinationCreatedOutput struct {
	Location string `header:"Location"`
	Body     EbookEmailDestination
}
type EbookEmailDestinationUpdateInput struct {
	ID      ID `path:"destination_id"`
	RawBody []byte
	Body    struct {
		Name      *string `json:"name,omitempty" minLength:"1" maxLength:"60"`
		Address   *string `json:"address,omitempty" minLength:"3" maxLength:"254"`
		IsDefault *bool   `json:"is_default,omitempty" doc:"True makes this the default in place of the current one. False on the default is refused: choose another instead."`
	}
}
type EbookEmailDestinationOutput struct{ Body EbookEmailDestination }
type EbookEmailDestinationDeleteInput struct {
	ID ID `path:"destination_id"`
}

type EbookEmailSendInput struct {
	Body struct {
		DeliveryID    string `json:"delivery_id" format:"uuid" minLength:"36" maxLength:"36" doc:"Client-allocated UUID naming this one send. A repeat with the same id sends nothing and returns the delivery as it stands." example:"3fa85f64-5717-4562-b3fc-2c963f66afa6"`
		ContentID     string `json:"content_id" minLength:"1"`
		FileID        ID     `json:"file_id"`
		DestinationID ID     `json:"destination_id"`
	}
}
type EbookEmailDelivery struct {
	ID              ID              `json:"id"`
	ContentID       string          `json:"content_id"`
	FileID          ID              `json:"file_id"`
	DestinationID   ID              `json:"destination_id"`
	DestinationName string          `json:"destination_name" doc:"The address's name when the book was sent"`
	State           string          `json:"state" enum:"running,succeeded,failed" doc:"succeeded means the mail server accepted the email. It may still not reach the inbox."`
	Terminal        bool            `json:"terminal"`
	Failure         string          `json:"failure,omitempty" enum:"too_large,rejected,not_sent,uncertain,unreadable,interrupted" doc:"Why a failed delivery failed. too_large: over the size limit here or at the mail server. rejected: refused by the mail server. not_sent: the mail server took no message. uncertain and interrupted: it may still arrive. unreadable: the book could not be read or converted."`
	CreatedAt       Instant         `json:"created_at"`
	FinishedAt      NullableInstant `json:"finished_at"`
}
type EbookEmailDeliveryAcceptedOutput struct {
	Location   string `header:"Location"`
	RetryAfter string `header:"Retry-After"`
	Body       EbookEmailDelivery
}
type EbookEmailDeliveryInput struct {
	ID string `path:"delivery_id" format:"uuid" minLength:"36" maxLength:"36"`
}
type EbookEmailDeliveryOutput struct {
	RetryAfter   string `header:"Retry-After"`
	CacheControl string `header:"Cache-Control"`
	Body         EbookEmailDelivery
}

func registerEbookEmail(reg *Registry) {
	op := func(method, path, id, summary string) Operation {
		return Operation{Operation: humaOp(method, path, id, "ebooks", summary), Class: ClassProfileScoped, ServiceBacked: true, Origins: grantedRefusedLeaves}
	}
	Register(reg, Operation{
		Operation: humaOp(http.MethodGet, Prefix+"/capabilities/ebook-email", "getEbookEmailCapability", "ebooks",
			"Discover whether the account may email ebooks, the address they are sent from, and the formats and sizes accepted."),
		Class: ClassProfileScoped, Origins: grantedCapability,
	}, reg.getEbookEmailCapability)
	Register(reg, op(http.MethodGet, ebookEmailDestinationsPath, "listEbookEmailDestinations",
		"List the addresses the acting profile can email ebooks to, oldest first. A child profile gets those of the account's primary profile."), reg.listEbookEmailDestinations)

	create := op(http.MethodPost, ebookEmailDestinationsPath, "createEbookEmailDestination", "Save an address the acting profile can email ebooks to.")
	create.DefaultStatus = http.StatusCreated
	create.DemoRestricted = true
	create.RetrySafety = RetrySafetyUniqueConstraint
	Register(reg, create, reg.createEbookEmailDestination)

	update := op(http.MethodPatch, ebookEmailDestinationsPath+"/{destination_id}", "updateEbookEmailDestination", "Rename an ebook email address, change it, or make it the default.")
	update.DemoRestricted = true
	update.RetrySafety = RetrySafetyNaturalIdempotent
	Register(reg, update, reg.updateEbookEmailDestination)

	remove := op(http.MethodDelete, ebookEmailDestinationsPath+"/{destination_id}", "deleteEbookEmailDestination",
		"Delete an ebook email address. When it was the default, the oldest one left becomes the default.")
	remove.DefaultStatus = http.StatusNoContent
	remove.DemoRestricted = true
	remove.RetrySafety = RetrySafetyNaturalIdempotent
	Register(reg, remove, reg.deleteEbookEmailDestination)

	send := op(http.MethodPost, ebookEmailDeliveriesPath, "sendEbookEmail", "Email one ebook file to a saved address. The send runs in the background; poll the delivery for its outcome.")
	send.DefaultStatus = http.StatusAccepted
	send.DemoRestricted = true
	send.RetrySafety = RetrySafetyDomainIdentity
	Register(reg, send, reg.sendEbookEmail)
	Register(reg, op(http.MethodGet, ebookEmailDeliveriesPath+"/{delivery_id}", "getEbookEmailDelivery",
		"Read how an ebook email is going. Deliveries are kept for a week."), reg.getEbookEmailDelivery)
}

func ebookEmailProblem(err error) error {
	if limit, ok := errors.AsType[*ebookmail.RateLimitError](err); ok {
		return NewProblem(TypeRateLimited, "Too many books emailed in the last hour. Try again later.").WithRetryAfter(int(limit.RetryAfter.Seconds()))
	}
	switch {
	case errors.Is(err, ebookmail.ErrNotAllowed):
		return NewProblem(TypePermissionDenied, "Emailing ebooks is not allowed for this account.")
	case errors.Is(err, ebookmail.ErrAddressesManaged):
		return NewProblem(TypePermissionDenied, "The primary profile manages these addresses.")
	case errors.Is(err, ebookmail.ErrStopping):
		return unavailable("ebook email")
	case errors.Is(err, ebookmail.ErrNotConfigured):
		return CapabilityProblem(StateNotConfigured, "ebook email")
	case errors.Is(err, ebookmail.ErrDestinationNotFound):
		return NewProblem(TypeNotFound, "Ebook email address not found.")
	case errors.Is(err, ebookmail.ErrDeliveryNotFound):
		return NewProblem(TypeNotFound, "Ebook email delivery not found.")
	case errors.Is(err, ebookmail.ErrDeliveryConflict):
		return NewProblem(TypeIdempotencyConflict, "This delivery_id was used for another book or address.")
	case errors.Is(err, ebookmail.ErrDestinationLimit):
		return NewProblem(TypeConflict, "This profile has as many addresses as it may save.")
	case errors.Is(err, ebookmail.ErrDuplicateAddress):
		return validationProblem("body.address", codeDuplicate, "this address is already saved")
	case errors.Is(err, ebookmail.ErrInvalidAddress):
		return validationProblem("body.address", codeInvalid, "expected one email address")
	case errors.Is(err, ebookmail.ErrInvalidName):
		return validationProblem("body.name", codeInvalid, "expected 1 to 60 characters")
	case errors.Is(err, ebookmail.ErrDefaultRequired):
		return validationProblem("body.is_default", codeInvalid, "choose another default address instead")
	case errors.Is(err, ebookmail.ErrTooLarge):
		return validationProblem("body.file_id", codeOutOfRange, "the book is larger than max_attachment_bytes")
	case errors.Is(err, handlers.ErrEbookEmailFormat):
		return validationProblem("body.file_id", codeInvalid, "this format is not in source_formats")
	}
	return serviceProblem(err)
}

func ebookEmailDestinationOf(d ebookmail.Destination) EbookEmailDestination {
	return EbookEmailDestination{ID: ID(d.ID), Name: d.Name, Address: d.Address, IsDefault: d.IsDefault, CreatedAt: NewInstant(d.CreatedAt)}
}

func ebookEmailDeliveryOf(d ebookmail.Delivery) EbookEmailDelivery {
	return EbookEmailDelivery{ID: ID(d.ID), ContentID: d.ContentID, FileID: IDFromInt(int64(d.FileID)),
		DestinationID: ID(d.DestinationID), DestinationName: d.DestinationName, State: d.State, Terminal: d.State != ebookmail.StateRunning,
		Failure: d.Failure, CreatedAt: NewInstant(d.CreatedAt), FinishedAt: destinationInstant(d.FinishedAt)}
}

// ebookEmail returns the service and the acting profile.
func (reg *Registry) ebookEmail(ctx context.Context) (EbookEmailService, ebookmail.Owner, error) {
	if reg.deps.EbookEmail == nil {
		return nil, ebookmail.Owner{}, unavailable("ebook email")
	}
	userID, profileID, p := viewerIdentity(ctx)
	if p != nil {
		return nil, ebookmail.Owner{}, p
	}
	return reg.deps.EbookEmail, ebookmail.Owner{UserID: userID, ProfileID: profileID}, nil
}

func (reg *Registry) getEbookEmailCapability(ctx context.Context, _ *CapabilityInput) (*EbookEmailCapabilityOutput, error) {
	out := &EbookEmailCapabilityOutput{CacheControl: cachePrivateNoCache, Body: EbookEmailCapability{
		Capability: Capability{State: StateNotConfigured, Allowed: new(false)}, SourceFormats: []string{},
		MaxAttachmentBytes: ebookmail.DefaultMaxSizeMB << 20, MaxDestinations: ebookmail.MaxDestinations,
	}}
	if reg.deps.EbookEmail == nil || reg.deps.EbookEmailFiles == nil {
		return out, nil
	}
	userID, profileID, p := viewerIdentity(ctx)
	if p != nil {
		return nil, p
	}
	view, err := reg.deps.EbookEmail.Capability(ctx, ebookmail.Owner{UserID: userID, ProfileID: profileID})
	if err != nil {
		return nil, serviceProblem(err)
	}
	out.Body.State = configuredCapabilityState(view.Configured)
	out.Body.SourceFormats = reg.deps.EbookEmailFiles.EbookEmailFormats(ctx)
	out.Body.MaxAttachmentBytes = view.MaxAttachmentBytes
	out.Body.CanEditDestinations = view.CanEditDestinations && reg.memberPermitted(ctx, "getEbookEmailCapability can_edit_destinations")
	if view.Allowed && demoAllows(ctx, reg.deps.DemoSettings) && reg.memberPermitted(ctx, "getEbookEmailCapability allowed") {
		out.Body.Allowed = new(true)
		out.Body.FromAddress = view.FromAddress
	}
	return out, nil
}

func (reg *Registry) listEbookEmailDestinations(ctx context.Context, _ *struct{}) (*EbookEmailDestinationListOutput, error) {
	svc, owner, err := reg.ebookEmail(ctx)
	if err != nil {
		return nil, err
	}
	list, err := svc.Destinations(ctx, owner)
	if err != nil {
		return nil, ebookEmailProblem(err)
	}
	items := make([]EbookEmailDestination, 0, len(list))
	for _, d := range list {
		items = append(items, ebookEmailDestinationOf(d))
	}
	return &EbookEmailDestinationListOutput{Body: NewCollection(items)}, nil
}

func (reg *Registry) createEbookEmailDestination(ctx context.Context, in *EbookEmailDestinationCreateInput) (*EbookEmailDestinationCreatedOutput, error) {
	svc, owner, err := reg.ebookEmail(ctx)
	if err != nil {
		return nil, err
	}
	d, err := svc.CreateDestination(ctx, owner, in.Body.Name, in.Body.Address, in.Body.IsDefault != nil && *in.Body.IsDefault)
	if err != nil {
		return nil, ebookEmailProblem(err)
	}
	return &EbookEmailDestinationCreatedOutput{Location: ebookEmailDestinationsPath + "/" + d.ID, Body: ebookEmailDestinationOf(d)}, nil
}

func (reg *Registry) updateEbookEmailDestination(ctx context.Context, in *EbookEmailDestinationUpdateInput) (*EbookEmailDestinationOutput, error) {
	if p := rejectNonNullableNulls(in.RawBody, nil); p != nil {
		return nil, p
	}
	svc, owner, err := reg.ebookEmail(ctx)
	if err != nil {
		return nil, err
	}
	d, err := svc.UpdateDestination(ctx, owner, string(in.ID), ebookmail.DestinationPatch{Name: in.Body.Name, Address: in.Body.Address, IsDefault: in.Body.IsDefault})
	if err != nil {
		return nil, ebookEmailProblem(err)
	}
	return &EbookEmailDestinationOutput{Body: ebookEmailDestinationOf(d)}, nil
}

func (reg *Registry) deleteEbookEmailDestination(ctx context.Context, in *EbookEmailDestinationDeleteInput) (*struct{}, error) {
	svc, owner, err := reg.ebookEmail(ctx)
	if err != nil {
		return nil, err
	}
	if err := svc.DeleteDestination(ctx, owner, string(in.ID)); err != nil {
		return nil, ebookEmailProblem(err)
	}
	return &struct{}{}, nil
}

func (reg *Registry) sendEbookEmail(ctx context.Context, in *EbookEmailSendInput) (*EbookEmailDeliveryAcceptedOutput, error) {
	svc, owner, err := reg.ebookEmail(ctx)
	if err != nil {
		return nil, err
	}
	if reg.deps.EbookEmailFiles == nil {
		return nil, unavailable("ebook email")
	}
	fileID, err := intOfID(in.Body.FileID)
	if err != nil || fileID <= 0 {
		return nil, validationProblem("body.file_id", codeInvalid, "expected a file id")
	}
	book := func(ctx context.Context) (ebookmail.Book, error) {
		book, err := reg.deps.EbookEmailFiles.EmailBook(ctx, owner, in.Body.ContentID, fileID, handlers.AccessFilterFromContext(ctx, ""))
		if err != nil && !errors.Is(err, handlers.ErrEbookEmailFormat) {
			return ebookmail.Book{}, ebookProblem(err)
		}
		return book, err
	}
	d, err := svc.Send(ctx, owner, ebookmail.SendRequest{DeliveryID: in.Body.DeliveryID, ContentID: in.Body.ContentID, FileID: fileID,
		DestinationID: string(in.Body.DestinationID), Book: book})
	if err != nil {
		return nil, ebookEmailProblem(err)
	}
	return &EbookEmailDeliveryAcceptedOutput{Location: ebookEmailDeliveriesPath + "/" + d.ID, RetryAfter: ebookEmailPollSeconds, Body: ebookEmailDeliveryOf(d)}, nil
}

func (reg *Registry) getEbookEmailDelivery(ctx context.Context, in *EbookEmailDeliveryInput) (*EbookEmailDeliveryOutput, error) {
	svc, owner, err := reg.ebookEmail(ctx)
	if err != nil {
		return nil, err
	}
	d, err := svc.Delivery(ctx, owner, in.ID)
	if err != nil {
		return nil, ebookEmailProblem(err)
	}
	out := &EbookEmailDeliveryOutput{CacheControl: "private, no-store", Body: ebookEmailDeliveryOf(d)}
	if !out.Body.Terminal {
		out.RetryAfter = ebookEmailPollSeconds
	}
	return out, nil
}
