package tlsfingerprint

import (
	"fmt"
	"net"

	utls "github.com/refraction-networking/utls"
)

// rustlsClientHelloSpec reproduces the deterministic ClientHello emitted by
// rustls 0.23 with its default aws-lc-rs crypto provider (the exact TLS stack
// pinned by xai-org/grok-build via reqwest 0.12).
//
// Key wire properties that distinguish rustls from Go crypto/tls and browsers:
//   - Exactly 9 AEAD cipher suites (3 TLS 1.3 + 6 ECDHE GCM/ChaCha20 TLS 1.2);
//     no CBC, no static RSA, and no GREASE values anywhere.
//   - Post-quantum hybrid X25519MLKEM768 offered first alongside X25519, P-256
//     and P-384, sending both X25519MLKEM768 and X25519 key shares up front.
//   - Modern signature schemes only (no SHA-1 legacy entries).
//   - No browser-only extensions (no ALPS, compress_certificate, SCT, padding).
//   - UtlsPreSharedKeyExtension placed last (RFC 8446 4.2.11) so cached TLS 1.3
//     session tickets resume transparently while unresumed handshakes emit zero
//     PSK bytes (with OmitEmptyPsk: true).
func rustlsClientHelloSpec(forceHTTP1 bool) *utls.ClientHelloSpec {
	alpn := []string{"h2", "http/1.1"}
	if forceHTTP1 {
		alpn = []string{"http/1.1"}
	}
	return &utls.ClientHelloSpec{
		TLSVersMin: utls.VersionTLS12,
		TLSVersMax: utls.VersionTLS13,
		CipherSuites: []uint16{
			utls.TLS_AES_256_GCM_SHA384,
			utls.TLS_AES_128_GCM_SHA256,
			utls.TLS_CHACHA20_POLY1305_SHA256,
			utls.TLS_ECDHE_ECDSA_WITH_AES_256_GCM_SHA384,
			utls.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
			utls.TLS_ECDHE_ECDSA_WITH_CHACHA20_POLY1305_SHA256,
			utls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
			utls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
			utls.TLS_ECDHE_RSA_WITH_CHACHA20_POLY1305_SHA256,
		},
		CompressionMethods: []uint8{0},
		Extensions: []utls.TLSExtension{
			&utls.SupportedVersionsExtension{Versions: []uint16{utls.VersionTLS13, utls.VersionTLS12}},
			&utls.SupportedCurvesExtension{Curves: []utls.CurveID{
				utls.X25519MLKEM768,
				utls.X25519,
				utls.CurveP256,
				utls.CurveP384,
			}},
			&utls.SupportedPointsExtension{SupportedPoints: []byte{0}},
			&utls.SignatureAlgorithmsExtension{SupportedSignatureAlgorithms: []utls.SignatureScheme{
				utls.ECDSAWithP384AndSHA384,
				utls.ECDSAWithP256AndSHA256,
				utls.Ed25519,
				utls.PSSWithSHA512,
				utls.PSSWithSHA384,
				utls.PSSWithSHA256,
				utls.PKCS1WithSHA512,
				utls.PKCS1WithSHA384,
				utls.PKCS1WithSHA256,
				utls.ECDSAWithP521AndSHA512,
			}},
			&utls.ExtendedMasterSecretExtension{},
			&utls.RenegotiationInfoExtension{Renegotiation: utls.RenegotiateOnceAsClient},
			&utls.SNIExtension{},
			&utls.PSKKeyExchangeModesExtension{Modes: []uint8{utls.PskModeDHE}},
			&utls.ALPNExtension{AlpnProtocols: alpn},
			&utls.SessionTicketExtension{},
			&utls.KeyShareExtension{KeyShares: []utls.KeyShare{
				{Group: utls.X25519MLKEM768},
				{Group: utls.X25519},
			}},
			// pre_shared_key MUST be the final extension (RFC 8446 4.2.11).
			&utls.UtlsPreSharedKeyExtension{},
		},
	}
}

func newRustlsFingerprintedConn(rawConn net.Conn, cfg *utls.Config, forceHTTP1 bool) (*utls.UConn, error) {
	uconn := utls.UClient(rawConn, cfg, utls.HelloCustom)
	if err := uconn.ApplyPreset(rustlsClientHelloSpec(forceHTTP1)); err != nil {
		return nil, fmt.Errorf("tlsfingerprint: apply rustls preset: %w", err)
	}
	return uconn, nil
}
