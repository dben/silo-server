// Package mail provides Silo's shared outbound email facility. It is
// deliberately feature-agnostic: notifications, password resets, invites, and
// any future feature send through the same Sender so SMTP configuration,
// security policy, and diagnostics live in exactly one place.
//
// Configuration is read live from server settings (no restart required):
//
//	email.enabled        bool, default false
//	email.smtp_host      hostname (required to enable)
//	email.smtp_port      default 587
//	email.smtp_security  starttls (default) | tls | none
//	email.smtp_username  optional
//	email.smtp_password  optional; encrypted at rest (SensitiveSettingKeys)
//	email.from_address   required to enable
//	email.from_name      default "Silo"
package mail

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/textproto"
	"regexp"
	"strconv"
	"strings"
	"time"

	gomail "github.com/wneessen/go-mail"
	"github.com/wneessen/go-mail/smtp"
)

// Server-setting keys. email.smtp_password must stay registered in
// catalog.SensitiveSettingKeys so it is encrypted at rest and redacted from
// the admin API.
const (
	SettingEnabled      = "email.enabled"
	SettingSMTPHost     = "email.smtp_host"
	SettingSMTPPort     = "email.smtp_port"
	SettingSMTPSecurity = "email.smtp_security"
	SettingSMTPUsername = "email.smtp_username"
	SettingSMTPPassword = "email.smtp_password"
	SettingFromAddress  = "email.from_address"
	SettingFromName     = "email.from_name"
)

// sendTimeout bounds connecting and signing in, and sending a message without
// attachments.
const sendTimeout = 30 * time.Second

// quitTimeout bounds the goodbye once a message's outcome is known.
const quitTimeout = 5 * time.Second

// minAttachmentRate is the slowest upload, in bytes a second, that a message
// with attachments is given time for.
const minAttachmentRate = 100 << 10

// Security modes for email.smtp_security.
const (
	securityStartTLS = "starttls"
	securityTLS      = "tls"
	securityNone     = "none"
)

// ErrNotConfigured is returned by Send when email is disabled or incomplete.
// Callers treat email as an optional transport and degrade gracefully.
var ErrNotConfigured = errors.New("email is not configured")

// ErrNotSent marks a Send failure before the mail server had the whole
// message, so it was certainly not delivered. ErrRejected and ErrTooLarge are
// certain too. Any other Send error leaves delivery uncertain: the server may
// have accepted the message before the failure.
var ErrNotSent = errors.New("email was not sent")

// ErrRejected marks a Send failure where the mail server answered with a
// refusal, so the message was not accepted.
var ErrRejected = errors.New("the mail server refused the email")

// ErrTooLarge marks a refusal for the message's size.
var ErrTooLarge = errors.New("the email is larger than the mail server accepts")

// Message is one outbound email. At least one body variant is required; when
// both are set the message is sent as multipart/alternative.
type Message struct {
	To       []string
	Subject  string
	TextBody string
	HTMLBody string
	// ReplyTo optionally overrides the reply address.
	ReplyTo string
	// Headers sets additional top-level headers (e.g. List-Unsubscribe).
	Headers map[string]string
	// Inline holds images the HTML body references as cid:<ContentID>.
	Inline []InlineImage
	// Attachments are files sent with the message. They lengthen the time
	// Send may take: see SendTimeout.
	Attachments []Attachment
}

// Attachment is a file sent with a message. It is read and encoded as it is
// sent, so a large file is not held in memory.
type Attachment struct {
	Filename    string
	ContentType string
	Content     io.Reader
	Size        int64
}

// InlineImage is an image embedded in the message rather than linked, so it
// renders without a remote-content prompt and without the recipient reaching
// the server.
type InlineImage struct {
	ContentID   string // referenced from HTML as cid:<ContentID>
	Filename    string
	ContentType string
	Data        []byte
}

// Sender is the feature-facing abstraction. Implementations must be safe for
// concurrent use.
type Sender interface {
	// Enabled reports whether email is configured and turned on, so features
	// can skip composing messages that could never send.
	Enabled(ctx context.Context) bool
	// Send delivers one message, returning ErrNotConfigured when email is off.
	Send(ctx context.Context, msg Message) error
}

// SettingReader reads live server settings. Satisfied by
// catalog.EncryptedSettingsRepo (which transparently decrypts the password).
type SettingReader interface {
	Get(ctx context.Context, key string) (string, error)
}

// SMTPSender sends through a user-configured SMTP server. Settings are read
// on every send: email volume is low (notifications, account flows) and live
// reads mean admin changes apply without a restart.
type SMTPSender struct {
	settings SettingReader
}

// NewSMTPSender creates the shared SMTP sender.
func NewSMTPSender(settings SettingReader) *SMTPSender {
	return &SMTPSender{settings: settings}
}

// FromAddress is the address every message is sent from, or ErrNotConfigured
// when email is off.
func (s *SMTPSender) FromAddress(ctx context.Context) (string, error) {
	cfg, err := s.loadConfig(ctx)
	if err != nil {
		return "", err
	}
	return cfg.fromAddress, nil
}

type smtpConfig struct {
	host        string
	port        int
	security    string
	username    string
	password    string
	fromAddress string
	fromName    string
}

// SMTPSettingKeys lists every setting the sender reads to reach and sign in
// to the SMTP server, as loadConfig reads them.
func SMTPSettingKeys() []string {
	rec := &recordingReader{}
	_, _ = (&SMTPSender{settings: rec}).loadConfig(context.Background())
	return rec.keys
}

// recordingReader answers every setting as set and records which were read.
type recordingReader struct{ keys []string }

func (r *recordingReader) Get(_ context.Context, key string) (string, error) {
	r.keys = append(r.keys, key)
	return "1", nil
}

func (s *SMTPSender) loadConfig(ctx context.Context) (*smtpConfig, error) {
	if s == nil || s.settings == nil {
		return nil, ErrNotConfigured
	}
	// A settings-store failure must surface as an error, never be mistaken
	// for "email is not configured" — that would silently hide real backend
	// problems behind a graceful-degradation path.
	var readErr error
	get := func(key string) string {
		value, err := s.settings.Get(ctx, key)
		if err != nil && readErr == nil {
			readErr = fmt.Errorf("read setting %s: %w", key, err)
		}
		return strings.TrimSpace(value)
	}
	enabled := truthy(get(SettingEnabled))
	if readErr != nil {
		return nil, readErr
	}
	if !enabled {
		return nil, ErrNotConfigured
	}
	cfg := &smtpConfig{
		host:        get(SettingSMTPHost),
		port:        587,
		security:    strings.ToLower(get(SettingSMTPSecurity)),
		username:    get(SettingSMTPUsername),
		password:    get(SettingSMTPPassword),
		fromAddress: get(SettingFromAddress),
		fromName:    get(SettingFromName),
	}
	portRaw := get(SettingSMTPPort)
	if readErr != nil {
		return nil, readErr
	}
	if cfg.host == "" || cfg.fromAddress == "" {
		return nil, ErrNotConfigured
	}
	if raw := portRaw; raw != "" {
		port, err := strconv.Atoi(raw)
		if err != nil || port < 1 || port > 65535 {
			return nil, fmt.Errorf("invalid email.smtp_port %q", raw)
		}
		cfg.port = port
	}
	switch cfg.security {
	case "":
		cfg.security = securityStartTLS
	case securityStartTLS, securityTLS, securityNone:
	default:
		return nil, fmt.Errorf("invalid email.smtp_security %q", cfg.security)
	}
	if cfg.fromName == "" {
		cfg.fromName = "Silo"
	}
	return cfg, nil
}

// Enabled reports whether email can send right now.
func (s *SMTPSender) Enabled(ctx context.Context) bool {
	_, err := s.loadConfig(ctx)
	return err == nil
}

// encodedSize is about what a file takes in a message: base64 with line breaks.
func encodedSize(size int64) int64 { return size/3*4 + size/3*4/38 + 1024 }

func attachmentBytes(msg Message) int64 {
	var total int64
	for _, a := range msg.Attachments {
		total += encodedSize(a.Size)
	}
	return total
}

// SendTimeout is how long the message may take to send once connected.
func SendTimeout(msg Message) time.Duration {
	return sendTimeout + time.Duration(attachmentBytes(msg)/minAttachmentRate)*time.Second
}

// Send delivers one message over SMTP.
func (s *SMTPSender) Send(ctx context.Context, msg Message) error {
	cfg, err := s.loadConfig(ctx)
	if errors.Is(err, ErrNotConfigured) {
		return err
	}
	if err != nil {
		return errors.Join(ErrNotSent, err)
	}
	if len(msg.To) == 0 {
		return errors.Join(ErrNotSent, errors.New("email message has no recipients"))
	}
	if msg.TextBody == "" && msg.HTMLBody == "" {
		return errors.Join(ErrNotSent, errors.New("email message has no body"))
	}

	message, err := buildMessage(cfg, msg)
	if err != nil {
		return errors.Join(ErrNotSent, err)
	}
	client, err := newClient(cfg)
	if err != nil {
		return errors.Join(ErrNotSent, fmt.Errorf("smtp client: %w", err))
	}

	dialCtx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	conn, err := client.DialToSMTPClientWithContext(dialCtx)
	if err != nil {
		return errors.Join(ErrNotSent, fmt.Errorf("smtp dial: %w", err))
	}
	if size := attachmentBytes(msg); size > 0 {
		// The server's own limit spares an upload it would only refuse.
		if ok, param := conn.Extension("SIZE"); ok {
			if limit, parseErr := strconv.ParseInt(param, 10, 64); parseErr == nil && limit > 0 && size > limit {
				hangUp(conn, nil)
				return errors.Join(ErrNotSent, ErrTooLarge)
			}
		}
	}
	// The connection's deadline counts again from the start of the send.
	if err := conn.UpdateDeadline(SendTimeout(msg)); err != nil {
		_ = conn.Close()
		return errors.Join(ErrNotSent, fmt.Errorf("smtp timeout: %w", err))
	}
	if err := message.transmit(conn); err != nil {
		return fmt.Errorf("smtp send: %w", err)
	}
	return nil
}

// transmit hands the message to the mail server and ends the connection.
func (m *outgoing) transmit(conn *smtp.Client) error {
	// Until the end of the message is sent the server has nothing to deliver,
	// so an earlier failure is certain not to have sent it.
	refused := func(command string, err error) error {
		hangUp(conn, err)
		return errors.Join(ErrNotSent, classifyRefusal(fmt.Errorf("%s: %w", command, err)))
	}
	if err := conn.Mail(m.from); err != nil {
		return refused("MAIL FROM", err)
	}
	for _, to := range m.to {
		if err := conn.Rcpt(to); err != nil {
			return refused("RCPT TO", err)
		}
	}
	data, err := conn.Data()
	if err != nil {
		return refused("DATA", err)
	}
	if err := m.write(data); err != nil {
		// QUIT would first end the half-written message, and the server would
		// deliver what it has.
		_ = conn.Close()
		return errors.Join(ErrNotSent, fmt.Errorf("message: %w", err))
	}
	if err := data.Close(); err != nil {
		hangUp(conn, err)
		return classifyRefusal(fmt.Errorf("end of message: %w", err))
	}
	// The server has the message, whatever it answers now.
	hangUp(conn, nil)
	return nil
}

// hangUp ends the connection, politely while the server still answers. err is
// what the last command failed with.
func hangUp(conn *smtp.Client, err error) {
	if _, answered := errors.AsType[*textproto.Error](err); err != nil && !answered {
		_ = conn.Close()
		return
	}
	_ = conn.UpdateDeadline(quitTimeout)
	_ = conn.Quit()
}

var (
	enhancedStatus = regexp.MustCompile(`^\d\.\d{1,3}\.\d{1,3}\b`)
	sizeRefusal    = regexp.MustCompile(`(?i)message size|size limit|too (large|big)`)
	fullMailbox    = regexp.MustCompile(`(?i)mailbox|quota`)
)

// classifyRefusal adds ErrTooLarge or ErrRejected to a failure the mail server
// answered with.
func classifyRefusal(err error) error {
	reply, ok := errors.AsType[*textproto.Error](err)
	if !ok {
		return err
	}
	switch enhancedStatus.FindString(reply.Msg) {
	case "5.3.4", "5.2.3":
		return errors.Join(ErrTooLarge, err)
	case "":
		// Without an enhanced code, 552 is a message over the limit or a full
		// mailbox, and only the text tells.
		if reply.Code == 552 && sizeRefusal.MatchString(reply.Msg) && !fullMailbox.MatchString(reply.Msg) {
			return errors.Join(ErrTooLarge, err)
		}
	}
	return errors.Join(ErrRejected, err)
}

// outgoing is a message rendered but for its attachments. go-mail holds each
// attachment it encodes in memory, so it renders a token in the place of each
// file's content, and write swaps the file in.
type outgoing struct {
	from     string
	to       []string
	rendered []byte
	files    []outgoingFile
}

type outgoingFile struct {
	token   []byte
	content io.Reader
}

func (m *outgoing) write(w io.Writer) error {
	rest := m.rendered
	for _, file := range m.files {
		before, after, found := bytes.Cut(rest, file.token)
		if !found {
			return errors.New("the attachment's place in the message is missing")
		}
		if _, err := w.Write(before); err != nil {
			return err
		}
		if err := writeBase64(w, file.content); err != nil {
			return err
		}
		rest = after
	}
	_, err := w.Write(rest)
	return err
}

// writeBase64 encodes content in lines of 76 characters.
func writeBase64(w io.Writer, content io.Reader) error {
	const lineBytes = 57
	in := bufio.NewReaderSize(content, 64<<10)
	out := bufio.NewWriterSize(w, 64<<10)
	raw := make([]byte, lineBytes)
	line := make([]byte, base64.StdEncoding.EncodedLen(lineBytes), base64.StdEncoding.EncodedLen(lineBytes)+2)
	for first := true; ; first = false {
		n, err := io.ReadFull(in, raw)
		if n > 0 {
			if !first {
				_, _ = out.WriteString("\r\n")
			}
			encoded := line[:base64.StdEncoding.EncodedLen(n)]
			base64.StdEncoding.Encode(encoded, raw[:n])
			if _, err := out.Write(encoded); err != nil {
				return err
			}
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return out.Flush()
		}
		if err != nil {
			return err
		}
	}
}

func buildMessage(cfg *smtpConfig, msg Message) (*outgoing, error) {
	message := gomail.NewMsg()
	if err := message.FromFormat(cfg.fromName, cfg.fromAddress); err != nil {
		return nil, fmt.Errorf("invalid from address: %w", err)
	}
	if err := message.To(msg.To...); err != nil {
		return nil, fmt.Errorf("invalid recipient: %w", err)
	}
	if msg.ReplyTo != "" {
		if err := message.ReplyTo(msg.ReplyTo); err != nil {
			return nil, fmt.Errorf("invalid reply-to address: %w", err)
		}
	}
	message.Subject(msg.Subject)
	for key, value := range msg.Headers {
		message.SetGenHeader(gomail.Header(key), value)
	}
	switch {
	case msg.HTMLBody != "" && msg.TextBody != "":
		message.SetBodyString(gomail.TypeTextPlain, msg.TextBody)
		message.AddAlternativeString(gomail.TypeTextHTML, msg.HTMLBody)
	case msg.HTMLBody != "":
		message.SetBodyString(gomail.TypeTextHTML, msg.HTMLBody)
	default:
		message.SetBodyString(gomail.TypeTextPlain, msg.TextBody)
	}
	for _, image := range msg.Inline {
		if err := message.EmbedReader(image.Filename, bytes.NewReader(image.Data),
			gomail.WithFileContentID("<"+image.ContentID+">"),
			gomail.WithFileContentType(gomail.ContentType(image.ContentType)),
		); err != nil {
			return nil, fmt.Errorf("embed %s: %w", image.Filename, err)
		}
	}
	built := &outgoing{}
	for _, a := range msg.Attachments {
		placeholder := make([]byte, 24)
		_, _ = rand.Read(placeholder)
		if err := message.AttachReader(a.Filename, bytes.NewReader(placeholder), gomail.WithFileContentType(gomail.ContentType(a.ContentType))); err != nil {
			return nil, fmt.Errorf("attach %s: %w", a.Filename, err)
		}
		built.files = append(built.files, outgoingFile{token: []byte(base64.StdEncoding.EncodeToString(placeholder)), content: a.Content})
	}
	var err error
	if built.from, err = message.GetSender(false); err != nil {
		return nil, fmt.Errorf("invalid from address: %w", err)
	}
	if built.to, err = message.GetRecipients(); err != nil {
		return nil, fmt.Errorf("invalid recipient: %w", err)
	}
	var rendered bytes.Buffer
	if _, err := message.WriteTo(&rendered); err != nil {
		return nil, fmt.Errorf("render message: %w", err)
	}
	built.rendered = rendered.Bytes()
	return built, nil
}

func newClient(cfg *smtpConfig) (*gomail.Client, error) {
	options := []gomail.Option{
		gomail.WithPort(cfg.port),
		gomail.WithTimeout(sendTimeout),
	}
	switch cfg.security {
	case securityTLS: // implicit TLS (typically port 465)
		options = append(options, gomail.WithSSL())
	case securityNone:
		options = append(options, gomail.WithTLSPolicy(gomail.NoTLS))
	default: // starttls
		options = append(options, gomail.WithTLSPolicy(gomail.TLSMandatory))
	}
	if cfg.username != "" {
		options = append(options,
			gomail.WithSMTPAuth(gomail.SMTPAuthAutoDiscover),
			gomail.WithUsername(cfg.username),
			gomail.WithPassword(cfg.password),
		)
	}
	return gomail.NewClient(cfg.host, options...)
}

func truthy(value string) bool {
	switch strings.ToLower(value) {
	case "true", "1", "yes", "on":
		return true
	default:
		return false
	}
}
