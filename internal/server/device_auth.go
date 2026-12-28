package server

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"regexp"
	"strings"
	"unicode"
)

// Device authentication transcript. Both the Go daemon and the web client sign/verify the exact
// same NUL-delimited bytes; the prefix is BySpace's own (not the upstream project's).
const deviceAuthTranscriptPrefix = "byspace-device-auth/1"

func buildDeviceAuthTranscript(serverID, daemonPublicKeyB64, nonce string) []byte {
	return []byte(deviceAuthTranscriptPrefix + "\x00" + serverID + "\x00" + daemonPublicKeyB64 + "\x00" + nonce)
}

var canonicalBase64Pattern = regexp.MustCompile(`^[A-Za-z0-9+/]*={0,2}$`)

// decodeCanonicalBase64Strict rejects whitespace, non-canonical padding/bits, and wrong lengths.
func decodeCanonicalBase64Strict(value string, expectedLength int) ([]byte, bool) {
	if value == "" || len(value)%4 != 0 || !canonicalBase64Pattern.MatchString(value) {
		return nil, false
	}
	raw, err := base64.StdEncoding.DecodeString(value)
	if err != nil || len(raw) != expectedLength {
		return nil, false
	}
	if base64.StdEncoding.EncodeToString(raw) != value {
		return nil, false
	}
	return raw, true
}

func isValidEd25519PublicKeyB64(publicKeyB64 string) bool {
	_, ok := decodeCanonicalBase64Strict(publicKeyB64, ed25519.PublicKeySize)
	return ok
}

func verifyEd25519DeviceSignature(publicKeyB64, signatureB64 string, transcript []byte) bool {
	publicKey, ok := decodeCanonicalBase64Strict(publicKeyB64, ed25519.PublicKeySize)
	if !ok {
		return false
	}
	signature, ok := decodeCanonicalBase64Strict(signatureB64, ed25519.SignatureSize)
	if !ok {
		return false
	}
	return ed25519.Verify(ed25519.PublicKey(publicKey), transcript, signature)
}

type pendingHelloChallenge struct {
	passwordSource     string
	nonce              string
	hello              helloEnvelope
	devicePublicKeyB64 string
	deviceLabel        string
	passwordVersion    uint64
}

func sanitizeDeviceLabel(raw, fallback string) string {
	cleaned := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, raw)
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	runes := []rune(cleaned)
	if len(runes) > 128 {
		runes = runes[:128]
	}
	cleaned = strings.TrimSpace(string(runes))
	if cleaned == "" {
		fallbackRunes := []rune(strings.TrimSpace(fallback))
		if len(fallbackRunes) > 128 {
			fallbackRunes = fallbackRunes[:128]
		}
		cleaned = string(fallbackRunes)
	}
	return cleaned
}

func (s *Server) storePendingChallenge(sink frameSink, pending *pendingHelloChallenge) {
	s.mu.Lock()
	if s.pendingChallenges == nil {
		s.pendingChallenges = make(map[frameSink]*pendingHelloChallenge)
	}
	s.pendingChallenges[sink] = pending
	s.mu.Unlock()
}

func (s *Server) takePendingChallenge(sink frameSink) *pendingHelloChallenge {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pendingChallenges == nil {
		return nil
	}
	pending := s.pendingChallenges[sink]
	delete(s.pendingChallenges, sink)
	return pending
}

func (s *Server) pendingChallengeExists(sink frameSink) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.pendingChallenges[sink] != nil
}

func passwordVersionOf(s *Server) uint64 {
	if s.passwords == nil {
		return 0
	}
	_, version := s.passwords.snapshot()
	return version
}

func newDeviceChallengeNonce() (string, error) {
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(buf), nil
}
