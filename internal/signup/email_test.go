package signup

import "testing"

func TestParseEmail(t *testing.T) {
	for raw, want := range map[string]Address{
		" Alice@Example.COM ":      {Email: "alice@example.com", Key: "alice@example.com", Domain: "example.com"},
		"a.li.ce+tag@gmail.com":    {Email: "a.li.ce+tag@gmail.com", Key: "alice@gmail.com", Domain: "gmail.com"},
		"alice@googlemail.com":     {Email: "alice@googlemail.com", Key: "alice@gmail.com", Domain: "googlemail.com"},
		"a.lice+x@example.com":     {Email: "a.lice+x@example.com", Key: "a.lice@example.com", Domain: "example.com"},
		"info@b\u00fccher.example": {Email: "info@xn--bcher-kva.example", Key: "info@xn--bcher-kva.example", Domain: "xn--bcher-kva.example"},
	} {
		if got, ok := ParseEmail(raw); !ok || got != want {
			t.Errorf("ParseEmail(%q) = %+v, %v, want %+v", raw, got, ok, want)
		}
	}
	for _, raw := range []string{"", "alice", "alice@", "@example.com", "alice@localhost", "Alice <alice@example.com>", "a b@example.com",
		"alice@example.com\r\nBcc: bob@example.com", "alice@exa_mple.com", "alice@-.com ,bob@example.com", "\u0430lice@example.com"} {
		if got, ok := ParseEmail(raw); ok {
			t.Errorf("ParseEmail(%q) = %+v, want it refused", raw, got)
		}
	}
}

func TestDomainRules(t *testing.T) {
	deny, err := Defaults().Apply(Change{DomainMode: ptr(DomainsDeny), Domains: ptr([]string{"Mailinator.com", "@mailinator.com", " "})})
	if err != nil || len(deny.Domains) != 1 {
		t.Fatalf("Apply = %+v, %v", deny, err)
	}
	if deny.DomainAllowed("mailinator.com") || deny.DomainAllowed("eu.mailinator.com") || !deny.DomainAllowed("notmailinator.com") {
		t.Fatal("deny list does not cover the domain and its subdomains only")
	}
	if _, err := Defaults().Apply(Change{DomainMode: ptr(DomainsAllow)}); err == nil {
		t.Fatal("an empty allow list would turn everybody away")
	}
	if _, err := Defaults().Apply(Change{Domains: ptr([]string{"not a domain"})}); err == nil {
		t.Fatal("a malformed domain was accepted")
	}
}
