package mailer

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"mime"
	"net/mail"
	"strings"
	"time"
)

// Message is one mail to one person.
type Message struct {
	To      string
	Subject string
	Text    string
	HTML    string
}

func (m Message) validate() error {
	if !validAddress(m.To) {
		return &SendError{Reason: ReasonRecipient, Detail: "the recipient is not a mail address"}
	}
	// A line break would start a header of the writer's choosing.
	if m.Subject == "" || hasControl(m.Subject) {
		return &SendError{Reason: ReasonRejected, Detail: "the subject is empty or has control characters"}
	}
	return nil
}

// encode writes the message as multipart/alternative. Both bodies are base64:
// they are UTF-8, and 8-bit lines are still not safe on every relay.
func (m Message) encode(from mail.Address, now time.Time) ([]byte, error) {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return nil, err
	}
	id := hex.EncodeToString(token[:])
	boundary := "part-" + id
	domain := from.Address[strings.LastIndex(from.Address, "@")+1:]

	var out bytes.Buffer
	header := func(name, value string) { fmt.Fprintf(&out, "%s: %s\r\n", name, value) }
	header("From", from.String())
	header("To", (&mail.Address{Address: m.To}).String())
	header("Subject", mime.QEncoding.Encode("utf-8", m.Subject))
	header("Date", now.Format(time.RFC1123Z))
	header("Message-ID", fmt.Sprintf("<%s@%s>", id, domain))
	header("MIME-Version", "1.0")
	// Keeps out-of-office replies away from a mailbox nobody reads.
	header("Auto-Submitted", "auto-generated")
	header("Content-Type", fmt.Sprintf("multipart/alternative; boundary=%q", boundary))
	out.WriteString("\r\n")
	part := func(contentType, body string) {
		fmt.Fprintf(&out, "--%s\r\nContent-Type: %s; charset=utf-8\r\nContent-Transfer-Encoding: base64\r\n\r\n", boundary, contentType)
		encoded := base64.StdEncoding.EncodeToString([]byte(body))
		for len(encoded) > 76 {
			out.WriteString(encoded[:76])
			out.WriteString("\r\n")
			encoded = encoded[76:]
		}
		out.WriteString(encoded)
		out.WriteString("\r\n")
	}
	part("text/plain", m.Text)
	if m.HTML != "" {
		part("text/html", m.HTML)
	}
	fmt.Fprintf(&out, "--%s--\r\n", boundary)
	return out.Bytes(), nil
}
