package signup

import (
	"net/mail"
	"strings"

	"golang.org/x/net/idna"
)

// Address is an email address as typed and as compared.
type Address struct {
	// Email is the address in lower case: where mail goes, and the user name.
	Email string
	// Key is what makes two addresses the same mailbox, so that one person
	// cannot collect a welcome credit per alias.
	Key    string
	Domain string
}

// maxEmailLength is the longest address a mail server has to accept.
const maxEmailLength = 254

// ParseEmail normalizes an address, or reports that it is not one.
func ParseEmail(raw string) (Address, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxEmailLength || strings.ContainsAny(raw, " <>,;\"()\\\t\r\n") {
		return Address{}, false
	}
	parsed, err := mail.ParseAddress(raw)
	if err != nil || parsed.Address != raw {
		return Address{}, false
	}
	at := strings.LastIndex(raw, "@")
	local, domain := strings.ToLower(raw[:at]), raw[at+1:]
	// Anything outside ASCII before the @ needs a mail path that supports it end
	// to end, and lookalike letters would make two accounts read the same.
	if strings.ContainsFunc(local, func(r rune) bool { return r > 0x7e || r <= 0x20 }) {
		return Address{}, false
	}
	domain, ok := normalizeDomain(domain)
	if !ok || local == "" || len(local) > 64 {
		return Address{}, false
	}
	return Address{Email: local + "@" + domain, Key: mailboxKey(local, domain), Domain: domain}, true
}

// normalizeDomain lower-cases a domain and turns an internationalized one into
// its ASCII form. A leading "@" is how people write lists of domains.
func normalizeDomain(raw string) (string, bool) {
	raw = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(raw), "@"), ".")
	domain, err := idna.Lookup.ToASCII(raw)
	if err != nil || len(domain) > 253 || !strings.Contains(domain, ".") {
		return "", false
	}
	domain = strings.ToLower(domain)
	for _, label := range strings.Split(domain, ".") {
		if label == "" || len(label) > 63 || strings.Trim(label, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
			return "", false
		}
	}
	return domain, true
}

// mailboxKey folds the aliases of one mailbox: "+tag" everywhere it is common,
// and the dots Gmail ignores.
func mailboxKey(local, domain string) string {
	if at := strings.IndexByte(local, '+'); at > 0 {
		local = local[:at]
	}
	if domain == "googlemail.com" {
		domain = "gmail.com"
	}
	if domain == "gmail.com" {
		if plain := strings.ReplaceAll(local, ".", ""); plain != "" {
			local = plain
		}
	}
	return local + "@" + domain
}
