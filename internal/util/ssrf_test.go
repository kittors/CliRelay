package util

import (
	"errors"
	"net/netip"
	"testing"
)

func TestIsBlockedPrivateAddr(t *testing.T) {
	blocked := []string{
		"0.0.0.0",
		"0.1.2.3",
		"10.0.0.1",
		"100.64.0.1",
		"100.87.233.70",
		"127.0.0.1",
		"127.255.255.254",
		"169.254.169.254",
		"172.16.0.1",
		"172.31.255.255",
		"192.0.0.1",
		"192.0.2.1",
		"192.168.1.1",
		"198.18.0.1",
		"198.19.255.254",
		"198.51.100.1",
		"203.0.113.1",
		"224.0.0.1",
		"240.0.0.1",
		"255.255.255.255",
		"::",
		"::1",
		"64:ff9b::127.0.0.1",
		"64:ff9b:1::1",
		"::ffff:0:127.0.0.1",
		"::ffff:127.0.0.1",
		"::ffff:10.0.0.1",
		"::ffff:100.87.233.70",
		"2001:db8::1",
		"fc00::1",
		"fd12:3456::1",
		"fe80::1",
		"fe80::1%en0",
		"ff02::1",
	}
	for _, raw := range blocked {
		if !IsBlockedPrivateAddr(netip.MustParseAddr(raw)) {
			t.Errorf("IsBlockedPrivateAddr(%q) = false, want true", raw)
		}
	}
	if !IsBlockedPrivateAddr(netip.Addr{}) {
		t.Error("IsBlockedPrivateAddr(invalid) = false, want true")
	}

	allowed := []string{
		"1.1.1.1",
		"8.8.8.8",
		"93.184.216.34",
		"100.63.255.255",
		"100.128.0.1",
		"172.32.0.1",
		"2606:4700:4700::1111",
		"::ffff:8.8.8.8",
	}
	for _, raw := range allowed {
		if IsBlockedPrivateAddr(netip.MustParseAddr(raw)) {
			t.Errorf("IsBlockedPrivateAddr(%q) = true, want false", raw)
		}
	}
}

func TestIsBlockedPrivateHost(t *testing.T) {
	blocked := []string{
		"",
		"   ",
		".",
		"localhost",
		"LOCALHOST",
		"localhost.",
		"localhost..:8080",
		"sub.localhost",
		"sub.localhost.",
		"printer.local",
		"printer.local.",
		"service.internal",
		"metadata.google.internal",
		"metadata.google.internal.",
		"127.0.0.1",
		"127.0.0.1:8080",
		"127.0.0.1.",
		"0.1.2.3",
		"100.87.233.70",
		"100.87.233.70:8318",
		"169.254.169.254",
		"[::1]:8080",
		"[::ffff:127.0.0.1]:8080",
		"[fe80::1%eth0]:443",
		"127.1",
		"127.0.1",
		"2130706433",
		"0x7f000001",
		"0x7f.0.0.1",
		"0177.0.0.1",
		"0177.0.0.1:80",
	}
	for _, host := range blocked {
		if !IsBlockedPrivateHost(host) {
			t.Errorf("IsBlockedPrivateHost(%q) = false, want true", host)
		}
	}

	allowed := []string{
		"example.com",
		"example.com:443",
		"api.openai.com.",
		"123.example.com",
		"8.8.8.8",
		"8.8.8.8:443",
		"[2606:4700:4700::1111]:443",
	}
	for _, host := range allowed {
		if IsBlockedPrivateHost(host) {
			t.Errorf("IsBlockedPrivateHost(%q) = true, want false", host)
		}
	}
}

func TestIsPrivateOrLoopbackPeerFailClosed(t *testing.T) {
	trusted := []string{
		"127.0.0.1:41234",
		"[::1]:41234",
		"10.0.0.5:8080",
		"172.18.0.2:12345",
		"192.168.1.10:55555",
		"100.64.0.10:443",
		"100.87.233.70:443",
		"169.254.1.2:8080",
		"[fd00::1]:8080",
		"[fe80::1]:8080",
	}
	for _, peer := range trusted {
		if !IsPrivateOrLoopbackPeer(peer) {
			t.Errorf("IsPrivateOrLoopbackPeer(%q) = false, want true", peer)
		}
	}

	untrusted := []string{
		"",
		"   ",
		"not-an-ip",
		"localhost:8080",
		"0.0.0.0:80",
		"198.51.100.10:54321",
		"192.0.2.1:1234",
		"8.8.8.8:443",
		"203.0.113.5:80",
		"[2606:4700:4700::1111]:443",
	}
	for _, peer := range untrusted {
		if IsPrivateOrLoopbackPeer(peer) {
			t.Errorf("IsPrivateOrLoopbackPeer(%q) = true, want false", peer)
		}
	}
}

func TestPublicOnlyDialControl(t *testing.T) {
	if err := PublicOnlyDialControl("tcp", "127.0.0.1:80", nil); !errors.Is(err, ErrBlockedPrivateAddress) {
		t.Fatalf("loopback err = %v, want ErrBlockedPrivateAddress", err)
	}
	if err := PublicOnlyDialControl("tcp", "100.87.233.70:443", nil); !errors.Is(err, ErrBlockedPrivateAddress) {
		t.Fatalf("cgnat err = %v, want ErrBlockedPrivateAddress", err)
	}
	if err := PublicOnlyDialControl("tcp", "[::1]:443", nil); !errors.Is(err, ErrBlockedPrivateAddress) {
		t.Fatalf("ipv6 loopback err = %v, want ErrBlockedPrivateAddress", err)
	}
	if err := PublicOnlyDialControl("tcp", "garbage", nil); !errors.Is(err, ErrBlockedPrivateAddress) {
		t.Fatalf("garbage err = %v, want ErrBlockedPrivateAddress", err)
	}
	if err := PublicOnlyDialControl("tcp", "8.8.8.8:443", nil); err != nil {
		t.Fatalf("public err = %v, want nil", err)
	}
}
