package push

import (
	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"testing"

	"github.com/ByteTrue/byspace/internal/push/pushtest"
)

// The only proof the encryption is right is a decryptor built from the subscriber's private key
// recovering the payload. A test that merely checks the bytes look plausible passes on a wrong
// key derivation too.
func TestEncryptPayloadRoundTrip(t *testing.T) {
	uaKey, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	authSecret := make([]byte, 16)
	if _, err := rand.Read(authSecret); err != nil {
		t.Fatal(err)
	}
	sub := Subscription{
		Endpoint: "https://fcm.googleapis.com/fcm/send/abc",
		P256DH:   base64.RawURLEncoding.EncodeToString(uaKey.PublicKey().Bytes()),
		Auth:     base64.RawURLEncoding.EncodeToString(authSecret),
	}

	payload := []byte(`{"title":"build finished","body":"all green"}`)
	body, err := EncryptPayload(sub, payload)
	if err != nil {
		t.Fatal(err)
	}

	got := pushtest.Receive(t, uaKey, authSecret, body)
	if !bytes.Equal(got, payload) {
		t.Fatalf("payload mismatch:\n got %q\nwant %q", got, payload)
	}
}
