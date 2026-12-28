package mail

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net"
	netmail "net/mail"
	"strconv"
	"strings"
	"testing"
)

type settings map[string]string

func (s settings) Get(_ context.Context, key string) (string, error) { return s[key], nil }

// smtpServer takes one connection. It answers DATA's end with reply, or hangs
// up there when reply is empty, and returns the message, or "" when the client
// left before ending one. It hangs up on the command dropOn.
func smtpServer(t *testing.T, sizeLimit, reply, dropOn string) (*SMTPSender, <-chan string) {
	t.Helper()
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	received := make(chan string, 1)
	go func() {
		var message string
		defer func() { received <- message }()
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		say := func(line string) { _, _ = io.WriteString(conn, line+"\r\n") }
		say("220 test")
		lines := bufio.NewScanner(conn)
		for lines.Scan() {
			verb, _, _ := strings.Cut(strings.ToUpper(lines.Text()), " ")
			if verb == dropOn {
				return
			}
			switch verb {
			case "EHLO":
				say("250-test")
				say("250-ENHANCEDSTATUSCODES")
				say("250 SIZE " + sizeLimit)
			case "DATA":
				say("354 go")
				var body strings.Builder
				for lines.Scan() && lines.Text() != "." {
					body.WriteString(lines.Text() + "\n")
				}
				if lines.Text() == "." {
					message = body.String()
					if reply == "" {
						return
					}
					say(reply)
				}
			case "QUIT":
				say("221 bye")
				return
			default:
				say("250 ok")
			}
		}
	}()
	return NewSMTPSender(settings{
		SettingEnabled: "true", SettingSMTPHost: "127.0.0.1", SettingSMTPSecurity: "none", SettingFromAddress: "silo@example.test",
		SettingSMTPPort: strconv.Itoa(listener.Addr().(*net.TCPAddr).Port),
	}), received
}

func attached(content io.Reader, size int64) Message {
	return Message{To: []string{"reader@example.test"}, Subject: "Book", TextBody: "Book",
		Attachments: []Attachment{{Filename: "Book.epub", ContentType: "application/epub+zip", Content: content, Size: size}}}
}

func TestSendAttachment(t *testing.T) {
	book := bytes.Repeat([]byte("page\x00\xff"), 5000)
	sender, received := smtpServer(t, "0", "250 2.0.0 ok", "")
	if err := sender.Send(t.Context(), attached(bytes.NewReader(book), int64(len(book)))); err != nil {
		t.Fatal(err)
	}
	message, err := netmail.ReadMessage(strings.NewReader(<-received))
	if err != nil {
		t.Fatal(err)
	}
	_, params, err := mime.ParseMediaType(message.Header.Get("Content-Type"))
	if err != nil {
		t.Fatal(err)
	}
	parts := multipart.NewReader(message.Body, params["boundary"])
	for {
		part, err := parts.NextPart()
		if err != nil {
			t.Fatalf("no attachment in the message: %v", err)
		}
		if part.FileName() != "Book.epub" {
			continue
		}
		got, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, part))
		if err != nil || !bytes.Equal(got, book) {
			t.Fatalf("attachment of %d bytes, %v; want the book's %d", len(got), err, len(book))
		}
		return
	}
}

// zeros counts how far into the message its content was read.
type zeros struct{ read *int64 }

func (z zeros) Read(p []byte) (int, error) {
	clear(p)
	*z.read += int64(len(p))
	return len(p), nil
}

// A book is encoded as it is sent, so large ones are not held in memory: a
// server that stops reading stops the book from being read.
func TestWriteAttachmentStreams(t *testing.T) {
	message, err := buildMessage(&smtpConfig{fromName: "Silo", fromAddress: "silo@example.test"}, attached(nil, 0))
	if err != nil {
		t.Fatal(err)
	}
	var read int64
	message.files[0].content = zeros{&read}
	if err := message.write(&fullAfter{left: 1 << 20}); err == nil {
		t.Fatal("write() succeeded past the server's room")
	}
	if read > 2<<20 {
		t.Errorf("read %d bytes of the book for 1 MiB sent", read)
	}
}

type fullAfter struct{ left int }

func (f *fullAfter) Write(p []byte) (int, error) {
	if f.left -= len(p); f.left < 0 {
		return 0, io.ErrShortWrite
	}
	return len(p), nil
}

func TestSendOutcome(t *testing.T) {
	for name, tt := range map[string]struct {
		limit, reply, dropOn string
		want                 []error
		uncertain            bool
	}{
		"over the advertised size":        {limit: "1000", reply: "250 2.0.0 ok", want: []error{ErrTooLarge, ErrNotSent}},
		"size refused after data":         {limit: "0", reply: "552 5.3.4 message too big", want: []error{ErrTooLarge}},
		"size refused, no enhanced code":  {limit: "0", reply: "552 message size exceeds fixed limit", want: []error{ErrTooLarge}},
		"mailbox full":                    {limit: "0", reply: "552 5.2.2 mailbox full", want: []error{ErrRejected}},
		"mailbox full, no enhanced code":  {limit: "0", reply: "552 mailbox size limit exceeded", want: []error{ErrRejected}},
		"refused":                         {limit: "0", reply: "554 5.7.1 no", want: []error{ErrRejected}},
		"connection lost before the book": {limit: "0", dropOn: "RCPT", want: []error{ErrNotSent}},
		"connection lost after the book":  {limit: "0", uncertain: true},
	} {
		t.Run(name, func(t *testing.T) {
			sender, _ := smtpServer(t, tt.limit, tt.reply, tt.dropOn)
			err := sender.Send(t.Context(), attached(bytes.NewReader(make([]byte, 4096)), 4096))
			for _, want := range tt.want {
				if !errors.Is(err, want) {
					t.Errorf("Send() = %v, want %v", err, want)
				}
			}
			if certain := errors.Is(err, ErrNotSent) || errors.Is(err, ErrRejected) || errors.Is(err, ErrTooLarge); err == nil || certain == tt.uncertain {
				t.Errorf("Send() = %v, uncertain should be %v", err, tt.uncertain)
			}
		})
	}
}

type failingFile struct{ io.ReadSeeker }

func (f failingFile) Read(p []byte) (int, error) {
	n, err := f.ReadSeeker.Read(p)
	if errors.Is(err, io.EOF) {
		err = errors.New("media share went away")
	}
	return n, err
}

// A book whose file fails part way is not delivered cut short.
func TestSendAttachmentReadFailure(t *testing.T) {
	sender, received := smtpServer(t, "0", "250 2.0.0 ok", "")
	err := sender.Send(t.Context(), attached(failingFile{bytes.NewReader(make([]byte, 100_000))}, 200_000))
	if !errors.Is(err, ErrNotSent) {
		t.Errorf("Send() = %v, want ErrNotSent", err)
	}
	if message := <-received; message != "" {
		t.Errorf("the server was given a message of %d bytes", len(message))
	}
}
