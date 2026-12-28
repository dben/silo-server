package handlers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Silo-Server/silo-server/internal/access"
	"github.com/Silo-Server/silo-server/internal/catalog"
	"github.com/Silo-Server/silo-server/internal/ebookconvert"
	"github.com/Silo-Server/silo-server/internal/ebookmail"
	"github.com/Silo-Server/silo-server/internal/fspath"
	"github.com/Silo-Server/silo-server/internal/models"
	"github.com/Silo-Server/silo-server/internal/userstore"
)

// ErrEbookEmailFormat refuses a file in a format Silo does not email.
var ErrEbookEmailFormat = errors.New("this ebook format cannot be emailed")

// EbookEmailAccounts reads who may email ebooks, and to whose addresses.
type EbookEmailAccounts struct {
	Users interface {
		GetByID(ctx context.Context, id int) (*models.User, error)
	}
	Groups access.GroupPolicyProvider
	Stores userstore.UserStoreProvider
}

var _ ebookmail.Accounts = EbookEmailAccounts{}

// EbookEmailPolicy implements ebookmail.Accounts.
func (a EbookEmailAccounts) EbookEmailPolicy(ctx context.Context, userID int) (ebookmail.Policy, error) {
	user, err := a.Users.GetByID(ctx, userID)
	if err != nil {
		return ebookmail.Policy{}, err
	}
	if user == nil || !user.Enabled {
		return ebookmail.Policy{}, nil
	}
	effective, err := access.EffectivePolicyForUser(ctx, user, a.Groups)
	if err != nil {
		return ebookmail.Policy{}, err
	}
	return ebookmail.Policy{Allowed: effective.EbookEmailAllowed, PerHour: effective.EbookEmailsPerHour}, nil
}

// EbookEmailAddressBook implements ebookmail.Accounts. A primary profile
// manages the household, so it keeps its own addresses even when it is marked
// a child.
func (a EbookEmailAccounts) EbookEmailAddressBook(ctx context.Context, owner ebookmail.Owner) (ebookmail.AddressBook, error) {
	store, err := a.Stores.ForUser(ctx, owner.UserID)
	if err != nil {
		return ebookmail.AddressBook{}, fmt.Errorf("opening user store: %w", err)
	}
	profile, err := store.GetProfile(ctx, owner.ProfileID)
	if err != nil {
		return ebookmail.AddressBook{}, fmt.Errorf("reading profile: %w", err)
	}
	if profile == nil {
		return ebookmail.AddressBook{}, ebookmail.ErrDestinationNotFound
	}
	if !profile.IsChild || profile.IsPrimary {
		return ebookmail.AddressBook{Owner: owner}, nil
	}
	profiles, err := store.ListProfiles(ctx)
	if err != nil {
		return ebookmail.AddressBook{}, fmt.Errorf("listing profiles: %w", err)
	}
	// Without a primary profile the list is empty.
	book := ebookmail.AddressBook{Owner: ebookmail.Owner{UserID: owner.UserID}, ReadOnly: true}
	for _, p := range profiles {
		if p.IsPrimary {
			book.Owner.ProfileID = p.ID
			break
		}
	}
	return book, nil
}

// EbookEmailFormats lists the source formats that can be emailed now: EPUB and
// PDF as they are, and MOBI, AZW and AZW3 while the server converts them to EPUB.
func (h *EbookReaderHandler) EbookEmailFormats(ctx context.Context) []string {
	formats := []string{"epub", "pdf"}
	if h != nil && h.Conversion.active(ctx) {
		formats = append(formats, "mobi", "azw", "azw3")
	}
	return formats
}

// EmailBook prepares a book the profile may read, under filter, for emailing.
// Opening it resolves the profile's access and the file again: a send can wait
// its turn for a while.
func (h *EbookReaderHandler) EmailBook(ctx context.Context, owner ebookmail.Owner, contentID string, fileID int, filter catalog.AccessFilter) (ebookmail.Book, error) {
	file, err := h.ResolveReaderFile(ctx, contentID, fileID, filter)
	if err != nil {
		return ebookmail.Book{}, err
	}
	book := ebookmail.Book{Open: func(ctx context.Context) (*ebookmail.OpenBook, error) {
		scope, err := h.EmailScopes.Resolve(ctx, access.ResolveInput{UserID: owner.UserID, ProfileID: owner.ProfileID, SkipPINVerification: true})
		if err != nil {
			return nil, fmt.Errorf("resolving profile access: %w", err)
		}
		file, err := h.ResolveReaderFile(ctx, contentID, fileID, accessFilterFromScope(scope, owner.UserID, owner.ProfileID, ""))
		if err != nil {
			return nil, err
		}
		return h.openEmailBook(ctx, file)
	}}
	switch {
	case emailedAsIs(file):
		info, err := fspath.StatContext(ctx, file.FilePath)
		if errors.Is(err, os.ErrNotExist) {
			return ebookmail.Book{}, catalog.ErrItemNotFound
		}
		if err != nil {
			return ebookmail.Book{}, fmt.Errorf("stat ebook file: %w", err)
		}
		book.Size = info.Size()
	case !isKindleReaderFile(file) || !h.Conversion.active(ctx):
		return ebookmail.Book{}, ErrEbookEmailFormat
	}
	return book, nil
}

func emailedAsIs(file *models.MediaFile) bool {
	format := ebookReaderFormat(file.FilePath, file.Container)
	return format == "epub" || format == "pdf"
}

// openEmailBook opens the file as it is sent: a Kindle file as the EPUB made
// from it.
func (h *EbookReaderHandler) openEmailBook(ctx context.Context, file *models.MediaFile) (*ebookmail.OpenBook, error) {
	name := fspath.Display(filepath.Base(file.FilePath))
	contentType := ebookMimeType(file.FilePath, file.Container)
	var f *os.File
	var err error
	switch {
	case emailedAsIs(file):
		if f, err = fspath.Open(file.FilePath); err != nil {
			return nil, fmt.Errorf("opening ebook file: %w", err)
		}
	case isKindleReaderFile(file) && h.Conversion.active(ctx):
		key, err := ebookconvert.SourceKeyFromStat(file.ID, file.FilePath)
		if err != nil {
			return nil, fmt.Errorf("stat ebook file: %w", err)
		}
		key.Checksum = file.FileHash
		if f, err = h.Conversion.Converter.GetOrConvert(ctx, file.FilePath, key); err != nil {
			return nil, fmt.Errorf("converting ebook: %w", err)
		}
		name, contentType = strings.TrimSuffix(name, filepath.Ext(name))+".epub", ebookMimeType("book.epub", "")
	default:
		return nil, ErrEbookEmailFormat
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("stat ebook file: %w", err)
	}
	return &ebookmail.OpenBook{Name: name, ContentType: contentType, Size: info.Size(), Content: f}, nil
}
