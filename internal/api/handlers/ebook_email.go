package handlers

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Silo-Server/silo-server/internal/catalog"
	"github.com/Silo-Server/silo-server/internal/ebookconvert"
	"github.com/Silo-Server/silo-server/internal/ebookmail"
	"github.com/Silo-Server/silo-server/internal/fspath"
	"github.com/Silo-Server/silo-server/internal/models"
)

// ErrEbookEmailFormat refuses a file in a format Silo does not email.
var ErrEbookEmailFormat = errors.New("this ebook format cannot be emailed")

// EbookEmailFormats lists the source formats that can be emailed now: EPUB and
// PDF as they are, and MOBI, AZW and AZW3 while the server converts them to EPUB.
func (h *EbookReaderHandler) EbookEmailFormats(ctx context.Context) []string {
	formats := []string{"epub", "pdf"}
	if h != nil && h.Conversion.active(ctx) {
		formats = append(formats, "mobi", "azw", "azw3")
	}
	return formats
}

// EmailBook prepares a file that ResolveReaderFile authorized for emailing.
func (h *EbookReaderHandler) EmailBook(ctx context.Context, file *models.MediaFile) (ebookmail.Book, error) {
	name := fspath.Display(filepath.Base(file.FilePath))
	switch ebookReaderFormat(file.FilePath, file.Container) {
	case "epub", "pdf":
		info, err := fspath.StatContext(ctx, file.FilePath)
		if errors.Is(err, os.ErrNotExist) {
			return ebookmail.Book{}, catalog.ErrItemNotFound
		}
		if err != nil {
			return ebookmail.Book{}, fmt.Errorf("stat ebook file: %w", err)
		}
		return ebookmail.Book{Size: info.Size(), Open: func(context.Context) (*ebookmail.OpenBook, error) {
			f, err := fspath.Open(file.FilePath)
			if err != nil {
				return nil, fmt.Errorf("opening ebook file: %w", err)
			}
			return openEmailBook(f, name, ebookMimeType(file.FilePath, file.Container))
		}}, nil
	}
	if !isKindleReaderFile(file) || !h.Conversion.active(ctx) {
		return ebookmail.Book{}, ErrEbookEmailFormat
	}
	return ebookmail.Book{Open: func(ctx context.Context) (*ebookmail.OpenBook, error) {
		key, err := ebookconvert.SourceKeyFromStat(file.ID, file.FilePath)
		if err != nil {
			return nil, fmt.Errorf("stat ebook file: %w", err)
		}
		key.Checksum = file.FileHash
		epub, err := h.Conversion.Converter.GetOrConvert(ctx, file.FilePath, key)
		if err != nil {
			return nil, fmt.Errorf("converting ebook: %w", err)
		}
		return openEmailBook(epub, strings.TrimSuffix(name, filepath.Ext(name))+".epub", ebookMimeType("book.epub", ""))
	}}, nil
}

func openEmailBook(f *os.File, name, contentType string) (*ebookmail.OpenBook, error) {
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, fmt.Errorf("stat ebook file: %w", err)
	}
	return &ebookmail.OpenBook{Name: name, ContentType: contentType, Size: info.Size(), Content: f}, nil
}
