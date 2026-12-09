package wkprotoenc

import (
	"bytes"
	"encoding/base64"
	"testing"
)

func TestNegotiateAndDecodePublicKeyValidation(t *testing.T) {
	if _, err := DecodePublicKey("not-valid-base64!!!"); err == nil {
		t.Fatal("DecodePublicKey(invalid base64) error = nil, want error")
	}
	short := base64.StdEncoding.EncodeToString([]byte("short-key"))
	if _, err := DecodePublicKey(short); err != ErrInvalidPublicKey {
		t.Fatalf("DecodePublicKey(short) error = %v, want %v", err, ErrInvalidPublicKey)
	}
	long := base64.StdEncoding.EncodeToString(make([]byte, 40))
	if _, err := DecodePublicKey(long); err != ErrInvalidPublicKey {
		t.Fatalf("DecodePublicKey(long) error = %v, want %v", err, ErrInvalidPublicKey)
	}

	clientPriv, clientPub, err := GenerateKeyPair()
	if err != nil {
		t.Fatalf("GenerateKeyPair() error = %v", err)
	}
	clientEncoded := EncodePublicKey(clientPub)
	decodedPub, err := DecodePublicKey(clientEncoded)
	if err != nil || decodedPub != clientPub {
		t.Fatalf("DecodePublicKey(valid) = (%x, %v), want %x", decodedPub, err, clientPub)
	}

	serverKeys, serverEncoded, err := NegotiateServerSession(clientEncoded)
	if err != nil {
		t.Fatalf("NegotiateServerSession() error = %v", err)
	}
	if len(serverKeys.AESKey) != 16 || len(serverKeys.AESIV) != 16 {
		t.Fatalf("AES key/iv lens = (%d, %d), want (16, 16)", len(serverKeys.AESKey), len(serverKeys.AESIV))
	}
	for _, b := range serverKeys.AESKey {
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')) {
			t.Fatalf("AESKey contains non-lowercase-hex byte %q", b)
		}
	}
	for _, b := range serverKeys.AESIV {
		if !((b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')) {
			t.Fatalf("AESIV contains non-alphanumeric byte %q", b)
		}
	}

	clientKeys, err := DeriveClientSession(clientPriv, serverEncoded, string(serverKeys.AESIV))
	if err != nil {
		t.Fatalf("DeriveClientSession() error = %v", err)
	}
	if !bytes.Equal(clientKeys.AESKey, serverKeys.AESKey) {
		t.Fatalf("derived AESKey mismatch: client=%x server=%x", clientKeys.AESKey, serverKeys.AESKey)
	}

	plain := []byte("connect-handshake-roundtrip-payload")
	enc, err := EncryptPayload(plain, clientKeys)
	if err != nil {
		t.Fatalf("EncryptPayload() error = %v", err)
	}
	dec, err := DecryptPayload(enc, serverKeys)
	if err != nil || !bytes.Equal(dec, plain) {
		t.Fatalf("DecryptPayload() = (%q, %v), want %q", dec, err, plain)
	}
}

func BenchmarkNegotiateServerSession(b *testing.B) {
	_, clientPub, err := GenerateKeyPair()
	if err != nil {
		b.Fatal(err)
	}
	clientKey := EncodePublicKey(clientPub)

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		keys, serverKey, err := NegotiateServerSession(clientKey)
		if err != nil || len(keys.AESKey) != 16 || serverKey == "" {
			b.Fatalf("NegotiateServerSession() = (%+v, %q, %v)", keys, serverKey, err)
		}
	}
}
