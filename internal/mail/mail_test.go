package mail

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"testing"
)

type settings map[string]string

func (s settings) Get(_ context.Context, key string) (string, error) { return s[key], nil }

// smtpServer takes one connection. It answers DATA's end with reply and
// returns the message, or "" when the client left before ending one.
func smtpServer(t *testing.T, sizeLimit, reply string) (*SMTPSender, <-chan string) {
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
			switch verb, _, _ := strings.Cut(strings.ToUpper(lines.Text()), " "); verb {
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

func attached(content io.ReadSeeker, size int64) Message {
	return Message{To: []string{"reader@example.test"}, Subject: "Book", TextBody: "Book",
		Attachments: []Attachment{{Filename: "Book.epub", ContentType: "application/epub+zip", Content: content, Size: size}}}
}

func TestSendAttachment(t *testing.T) {
	book := bytes.Repeat([]byte("page\x00\xff"), 5000)
	sender, received := smtpServer(t, "0", "250 2.0.0 ok")
	if err := sender.Send(t.Context(), attached(bytes.NewReader(book), int64(len(book)))); err != nil {
		t.Fatal(err)
	}
	if got := strings.ReplaceAll(<-received, "\n", ""); !strings.Contains(got, base64.StdEncoding.EncodeToString(book)) {
		t.Fatal("the message does not hold the whole attachment")
	}
}

func TestSendRefused(t *testing.T) {
	for name, tt := range map[string]struct {
		limit, reply string
		want         error
	}{
		"over the advertised size": {"1000", "250 2.0.0 ok", ErrTooLarge},
		"size refused after data":  {"0", "552 5.3.4 message too big", ErrTooLarge},
		"mailbox full":             {"0", "552 5.2.2 mailbox full", ErrRejected},
		"refused":                  {"0", "554 5.7.1 no", ErrRejected},
	} {
		t.Run(name, func(t *testing.T) {
			sender, _ := smtpServer(t, tt.limit, tt.reply)
			if err := sender.Send(t.Context(), attached(bytes.NewReader(make([]byte, 4096)), 4096)); !errors.Is(err, tt.want) {
				t.Fatalf("Send() = %v, want %v", err, tt.want)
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
	sender, received := smtpServer(t, "0", "250 2.0.0 ok")
	err := sender.Send(t.Context(), attached(failingFile{bytes.NewReader(make([]byte, 100_000))}, 200_000))
	if !errors.Is(err, ErrNotSent) {
		t.Errorf("Send() = %v, want ErrNotSent", err)
	}
	if message := <-received; message != "" {
		t.Errorf("the server was given a message of %d bytes", len(message))
	}
}
