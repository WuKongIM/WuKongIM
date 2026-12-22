// Package wkprotoenc contains WKProto client/server payload encryption helpers.
package wkprotoenc

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/md5"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strconv"
	"sync"

	"github.com/WuKongIM/WuKongIM/pkg/protocol/frame"
	"golang.org/x/crypto/curve25519"
)

const sessionIVSize = 16
const (
	msgKeyScratchMaxRetained   = 64 * 1024
	msgKeyScratchMinCap        = 512
	msgKeyScratchFreelistSlots = 32
)

type pooledMsgKeyScratch struct {
	buf []byte
}

// msgKeyScratchFreelist retains a bounded number of short-lived scratch buffers
// across GC cycles to avoid post-GC buffer rebuilds on steady message traffic.
var msgKeyScratchFreelist struct {
	mu    sync.Mutex
	items [msgKeyScratchFreelistSlots]*pooledMsgKeyScratch
	count int
}

// msgKeyScratchPool reuses burst overflow buffers used while calculating packet
// verification keys and temporary AES-CBC encryption blocks.
var msgKeyScratchPool = sync.Pool{
	New: func() any {
		return &pooledMsgKeyScratch{buf: make([]byte, 0, msgKeyScratchMinCap)}
	},
}

var (
	// ErrInvalidPublicKey reports an invalid X25519 public key encoding.
	ErrInvalidPublicKey = errors.New("protocol/wkprotoenc: invalid public key")
	// ErrMissingSessionKey reports missing or incomplete AES session keys.
	ErrMissingSessionKey = errors.New("protocol/wkprotoenc: missing session key")
	// ErrMsgKeyMismatch reports a send packet verification key mismatch.
	ErrMsgKeyMismatch = errors.New("protocol/wkprotoenc: msg key mismatch")
)

// SessionKeys contains the negotiated AES key and IV for one WKProto session.
type SessionKeys struct {
	// AESKey is the negotiated symmetric key; the first AES block is used.
	AESKey []byte
	// AESIV is the negotiated CBC IV; the first AES block is used.
	AESIV []byte
}

// SessionCrypto caches immutable AES state for repeated packet encryption.
type SessionCrypto struct {
	block cipher.Block
	iv    [aes.BlockSize]byte
}

// GenerateKeyPair creates a new X25519 private/public key pair.
func GenerateKeyPair() (private, public [32]byte, err error) {
	if _, err = rand.Read(private[:]); err != nil {
		return private, public, err
	}
	pub, err := curve25519.X25519(private[:], curve25519.Basepoint)
	if err != nil {
		return private, public, err
	}
	copy(public[:], pub)
	return private, public, nil
}

// EncodePublicKey encodes an X25519 public key for the WKProto connect packet.
func EncodePublicKey(public [32]byte) string {
	return base64.StdEncoding.EncodeToString(public[:])
}

// DecodePublicKey decodes a WKProto base64 X25519 public key.
func DecodePublicKey(encoded string) ([32]byte, error) {
	var public [32]byte
	if len(encoded) > 0 && len(encoded) <= 64 {
		var src [64]byte
		var raw [48]byte
		copy(src[:], encoded)
		n, err := base64.StdEncoding.Decode(raw[:], src[:len(encoded)])
		if err != nil {
			return public, err
		}
		if n != len(public) {
			return public, ErrInvalidPublicKey
		}
		copy(public[:], raw[:n])
		return public, nil
	}
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return public, err
	}
	if len(decoded) != len(public) {
		return public, ErrInvalidPublicKey
	}
	copy(public[:], decoded)
	return public, nil
}

// NegotiateServerSession derives server-side session keys from a client public key.
func NegotiateServerSession(clientKey string) (SessionKeys, string, error) {
	clientPublic, err := DecodePublicKey(clientKey)
	if err != nil {
		return SessionKeys{}, "", err
	}
	curve := ecdh.X25519()
	peerKey, err := curve.NewPublicKey(clientPublic[:])
	if err != nil {
		return SessionKeys{}, "", err
	}
	serverPriv, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		return SessionKeys{}, "", err
	}
	secret, err := serverPriv.ECDH(peerKey)
	if err != nil {
		return SessionKeys{}, "", err
	}
	iv, err := randomIV()
	if err != nil {
		return SessionKeys{}, "", err
	}
	return SessionKeys{AESKey: deriveAESKey(secret), AESIV: iv}, base64.StdEncoding.EncodeToString(serverPriv.PublicKey().Bytes()), nil
}

// DeriveClientSession derives client-side session keys from a server public key and salt.
func DeriveClientSession(private [32]byte, serverKey string, iv string) (SessionKeys, error) {
	serverPublic, err := DecodePublicKey(serverKey)
	if err != nil {
		return SessionKeys{}, err
	}
	secret, err := sharedSecret(private, serverPublic)
	if err != nil {
		return SessionKeys{}, err
	}
	return SessionKeys{AESKey: deriveAESKey(secret), AESIV: []byte(iv)}, nil
}

// NewSessionCrypto builds cached AES state scoped to one negotiated session.
func NewSessionCrypto(keys SessionKeys) (*SessionCrypto, error) {
	block, iv, err := aesBlockAndIV(keys)
	if err != nil {
		return nil, err
	}
	sessionCrypto := &SessionCrypto{block: block}
	sessionCrypto.iv = iv
	return sessionCrypto, nil
}

// EncryptPayload encrypts and base64-encodes one WKProto payload.
func EncryptPayload(payload []byte, keys SessionKeys) ([]byte, error) {
	sessionCrypto, err := NewSessionCrypto(keys)
	if err != nil {
		return nil, err
	}
	return EncryptPayloadWithCrypto(payload, sessionCrypto)
}

// EncryptPayloadWithCrypto encrypts a payload using cached session AES state.
func EncryptPayloadWithCrypto(payload []byte, sessionCrypto *SessionCrypto) ([]byte, error) {
	return EncryptPayloadWithCryptoInto(nil, payload, sessionCrypto)
}

// EncryptPayloadWithCryptoInto encrypts and base64-encodes payload into dst using cached session AES state.
func EncryptPayloadWithCryptoInto(dst []byte, payload []byte, sessionCrypto *SessionCrypto) ([]byte, error) {
	if sessionCrypto == nil || sessionCrypto.block == nil {
		return nil, ErrMissingSessionKey
	}
	padding := pkcs7PaddingSize(len(payload), aes.BlockSize)
	encryptedLen := len(payload) + padding
	encEntry, encrypted := getMsgKeyScratch(encryptedLen)
	defer putMsgKeyScratch(encEntry, encryptedLen)
	copy(encrypted, payload)
	for i := len(payload); i < encryptedLen; i++ {
		encrypted[i] = byte(padding)
	}
	encryptCBCBlocks(sessionCrypto.block, sessionCrypto.iv, encrypted)

	outLen := base64.StdEncoding.EncodedLen(encryptedLen)
	if cap(dst) < outLen {
		dst = make([]byte, outLen)
	} else {
		dst = dst[:outLen]
	}
	base64.StdEncoding.Encode(dst, encrypted)
	return dst, nil
}

// DecryptPayload decrypts one base64-encoded WKProto payload.
func DecryptPayload(payload []byte, keys SessionKeys) ([]byte, error) {
	sessionCrypto, err := NewSessionCrypto(keys)
	if err != nil {
		return nil, err
	}
	return DecryptPayloadWithCrypto(payload, sessionCrypto)
}

// DecryptPayloadWithCrypto decrypts a payload using cached session AES state.
func DecryptPayloadWithCrypto(payload []byte, sessionCrypto *SessionCrypto) ([]byte, error) {
	return DecryptPayloadWithCryptoInto(nil, payload, sessionCrypto)
}

// DecryptPayloadWithCryptoInto base64-decodes and AES-CBC decrypts payload into
// dst when cap(dst) fits base64.StdEncoding.DecodedLen(len(payload)), avoiding
// a separate allocation when callers supply a sized slab.
func DecryptPayloadWithCryptoInto(dst []byte, payload []byte, sessionCrypto *SessionCrypto) ([]byte, error) {
	if sessionCrypto == nil || sessionCrypto.block == nil {
		return nil, ErrMissingSessionKey
	}
	maxDecoded := base64.StdEncoding.DecodedLen(len(payload))
	var decoded []byte
	callerOwned := cap(dst) >= maxDecoded && maxDecoded > 0
	if callerOwned {
		decoded = dst[:maxDecoded]
	} else {
		decoded = make([]byte, maxDecoded)
	}
	n, err := base64.StdEncoding.Decode(decoded, payload)
	if err != nil {
		return nil, err
	}
	decoded = decoded[:n]
	if len(decoded) == 0 || len(decoded)%aes.BlockSize != 0 {
		return nil, ErrMissingSessionKey
	}
	decryptCBCBlocks(sessionCrypto.block, sessionCrypto.iv, decoded)
	plain, err := pkcs7UnpadView(decoded, aes.BlockSize)
	if err != nil {
		return nil, err
	}
	if len(plain) == 0 {
		return nil, nil
	}
	// When caller supplied dst, return a capacity-capped view directly inside dst.
	// Standard base64 + PKCS7 produces at most 18 trailing pad bytes beyond plain;
	// clone internal allocations only if unusual whitespace inflated decoded.
	if callerOwned || cap(decoded)-len(plain) <= 64 {
		return plain[:len(plain):len(plain)], nil
	}
	out := make([]byte, len(plain))
	copy(out, plain)
	return out, nil
}

// SendMsgKey calculates the send packet verification key.
func SendMsgKey(packet *frame.SendPacket, keys SessionKeys) (string, error) {
	sessionCrypto, err := NewSessionCrypto(keys)
	if err != nil {
		return "", err
	}
	return SendMsgKeyWithCrypto(packet, sessionCrypto)
}

// SendMsgKeyWithCrypto calculates the send packet verification key using cached session crypto.
func SendMsgKeyWithCrypto(packet *frame.SendPacket, sessionCrypto *SessionCrypto) (string, error) {
	if packet == nil {
		return "", ErrMsgKeyMismatch
	}
	signCap := len(packet.ClientMsgNo) + len(packet.ChannelID) + len(packet.Payload) + 32
	entry, scratch := getMsgKeyScratch(signCap)
	buf := scratch[:0]
	buf = strconv.AppendUint(buf, packet.ClientSeq, 10)
	buf = append(buf, packet.ClientMsgNo...)
	buf = append(buf, packet.ChannelID...)
	buf = strconv.AppendInt(buf, int64(packet.ChannelType), 10)
	buf = append(buf, packet.Payload...)
	if entry != nil {
		entry.buf = buf
	}
	key, err := msgKeyWithCrypto(buf, sessionCrypto)
	putMsgKeyScratch(entry, len(buf))
	return key, err
}

// ValidateSendPacket verifies a send packet verification key.
func ValidateSendPacket(packet *frame.SendPacket, keys SessionKeys) error {
	expected, err := SendMsgKey(packet, keys)
	if err != nil {
		return err
	}
	if packet.MsgKey != expected {
		return ErrMsgKeyMismatch
	}
	return nil
}

// ValidateSendPacketWithCrypto validates a send packet verification key using cached session crypto.
func ValidateSendPacketWithCrypto(packet *frame.SendPacket, sessionCrypto *SessionCrypto) error {
	if packet == nil {
		return ErrMsgKeyMismatch
	}
	if sessionCrypto == nil || sessionCrypto.block == nil {
		return ErrMissingSessionKey
	}
	if len(packet.MsgKey) != md5.Size*2 {
		return ErrMsgKeyMismatch
	}
	signCap := len(packet.ClientMsgNo) + len(packet.ChannelID) + len(packet.Payload) + 32
	entry, scratch := getMsgKeyScratch(signCap)
	buf := scratch[:0]
	buf = strconv.AppendUint(buf, packet.ClientSeq, 10)
	buf = append(buf, packet.ClientMsgNo...)
	buf = append(buf, packet.ChannelID...)
	buf = strconv.AppendInt(buf, int64(packet.ChannelType), 10)
	buf = append(buf, packet.Payload...)
	if entry != nil {
		entry.buf = buf
	}
	expectedHex, err := msgKeyHexWithCrypto(buf, sessionCrypto)
	putMsgKeyScratch(entry, len(buf))
	if err != nil {
		return err
	}
	if packet.MsgKey != string(expectedHex[:]) {
		return ErrMsgKeyMismatch
	}
	return nil
}

// ValidateRawSendWithCrypto validates a SEND packet verification key directly
// against raw wire byte slices using cached session crypto without allocating
// intermediate strings or a SendPacket struct.
func ValidateRawSendWithCrypto(clientSeq uint64, clientMsgNo, channelID []byte, channelType uint8, payload, msgKey []byte, sessionCrypto *SessionCrypto) error {
	if sessionCrypto == nil || sessionCrypto.block == nil {
		return ErrMissingSessionKey
	}
	if len(msgKey) != md5.Size*2 {
		return ErrMsgKeyMismatch
	}
	signCap := len(clientMsgNo) + len(channelID) + len(payload) + 32
	entry, scratch := getMsgKeyScratch(signCap)
	buf := scratch[:0]
	buf = strconv.AppendUint(buf, clientSeq, 10)
	buf = append(buf, clientMsgNo...)
	buf = append(buf, channelID...)
	buf = strconv.AppendInt(buf, int64(channelType), 10)
	buf = append(buf, payload...)
	if entry != nil {
		entry.buf = buf
	}
	expectedHex, err := msgKeyHexWithCrypto(buf, sessionCrypto)
	putMsgKeyScratch(entry, len(buf))
	if err != nil {
		return err
	}
	if !bytes.Equal(msgKey, expectedHex[:]) {
		return ErrMsgKeyMismatch
	}
	return nil
}

// SealRecvPacket encrypts a recv packet payload and sets the packet verification key.
func SealRecvPacket(packet *frame.RecvPacket, keys SessionKeys) (*frame.RecvPacket, error) {
	sessionCrypto, err := NewSessionCrypto(keys)
	if err != nil {
		return nil, err
	}
	return SealRecvPacketWithCrypto(packet, sessionCrypto)
}

// SealRecvPacketWithCrypto encrypts a recv packet using cached session crypto.
func SealRecvPacketWithCrypto(packet *frame.RecvPacket, sessionCrypto *SessionCrypto) (*frame.RecvPacket, error) {
	if packet == nil {
		return nil, ErrMsgKeyMismatch
	}
	var sealed frame.RecvPacket
	if _, err := SealRecvPacketWithCryptoInto(&sealed, packet, sessionCrypto, nil); err != nil {
		return nil, err
	}
	return &sealed, nil
}

// SealRecvPacketWithCryptoInto seals src into caller-owned dst using payloadDst
// to avoid allocating a temporary RecvPacket and encrypted payload slice on hot encode paths.
func SealRecvPacketWithCryptoInto(dst *frame.RecvPacket, src *frame.RecvPacket, sessionCrypto *SessionCrypto, payloadDst []byte) ([]byte, error) {
	encrypted, keyHex, err := SealRecvPacketWithCryptoHexInto(dst, src, sessionCrypto, payloadDst)
	if err != nil {
		return nil, err
	}
	dst.MsgKey = string(keyHex[:])
	return encrypted, nil
}

// SealRecvPacketWithCryptoHexInto seals src into caller-owned dst using
// payloadDst and returns the encrypted payload alongside the 32-byte ASCII hex
// MsgKey without allocating a MsgKey string. Callers that immediately encode
// dst with codec.WKProto.EncodeRecvWithMsgKeyInto eliminate the per-packet
// MsgKey string allocation.
func SealRecvPacketWithCryptoHexInto(dst *frame.RecvPacket, src *frame.RecvPacket, sessionCrypto *SessionCrypto, payloadDst []byte) ([]byte, [md5.Size * 2]byte, error) {
	if dst == nil || src == nil {
		return nil, [md5.Size * 2]byte{}, ErrMsgKeyMismatch
	}
	*dst = *src
	encrypted, err := EncryptPayloadWithCryptoInto(payloadDst, src.Payload, sessionCrypto)
	if err != nil {
		return nil, [md5.Size * 2]byte{}, err
	}
	dst.Payload = encrypted
	keyHex, err := recvMsgKeyHexWithCrypto(dst, sessionCrypto)
	if err != nil {
		return nil, [md5.Size * 2]byte{}, err
	}
	return encrypted, keyHex, nil
}

func sharedSecret(private, public [32]byte) ([]byte, error) {
	return curve25519.X25519(private[:], public[:])
}

func deriveAESKey(secret []byte) []byte {
	const digits = "0123456789abcdef"
	var sum [md5.Size]byte
	if encodedLen := base64.StdEncoding.EncodedLen(len(secret)); encodedLen <= 64 {
		var encoded [64]byte
		base64.StdEncoding.Encode(encoded[:encodedLen], secret)
		sum = md5.Sum(encoded[:encodedLen])
	} else {
		encoded := make([]byte, encodedLen)
		base64.StdEncoding.Encode(encoded, secret)
		sum = md5.Sum(encoded)
	}
	out := make([]byte, aes.BlockSize)
	for i := 0; i < aes.BlockSize/2; i++ {
		b := sum[i]
		out[i*2] = digits[b>>4]
		out[i*2+1] = digits[b&0x0f]
	}
	return out
}

func randomIV() ([]byte, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	buf := make([]byte, sessionIVSize)
	if _, err := rand.Read(buf); err != nil {
		return nil, err
	}
	for i, b := range buf {
		buf[i] = alphabet[int(b)%len(alphabet)]
	}
	return buf, nil
}

func aesBlockAndIV(keys SessionKeys) (cipher.Block, [aes.BlockSize]byte, error) {
	if len(keys.AESKey) < aes.BlockSize || len(keys.AESIV) < aes.BlockSize {
		return nil, [aes.BlockSize]byte{}, ErrMissingSessionKey
	}
	var key [aes.BlockSize]byte
	var iv [aes.BlockSize]byte
	copy(key[:], keys.AESKey[:aes.BlockSize])
	copy(iv[:], keys.AESIV[:aes.BlockSize])
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return nil, [aes.BlockSize]byte{}, err
	}
	return block, iv, nil
}

func msgKeyWithCrypto(sign []byte, sessionCrypto *SessionCrypto) (string, error) {
	hex, err := msgKeyHexWithCrypto(sign, sessionCrypto)
	if err != nil {
		return "", err
	}
	return string(hex[:]), nil
}

func msgKeyHexWithCrypto(sign []byte, sessionCrypto *SessionCrypto) ([md5.Size * 2]byte, error) {
	if sessionCrypto == nil || sessionCrypto.block == nil {
		return [md5.Size * 2]byte{}, ErrMissingSessionKey
	}
	padding := pkcs7PaddingSize(len(sign), aes.BlockSize)
	encryptedLen := len(sign) + padding
	encEntry, encrypted := getMsgKeyScratch(encryptedLen)
	defer putMsgKeyScratch(encEntry, encryptedLen)
	copy(encrypted, sign)
	for i := len(sign); i < encryptedLen; i++ {
		encrypted[i] = byte(padding)
	}
	encryptCBCBlocks(sessionCrypto.block, sessionCrypto.iv, encrypted)

	encodedLen := base64.StdEncoding.EncodedLen(encryptedLen)
	b64Entry, encoded := getMsgKeyScratch(encodedLen)
	defer putMsgKeyScratch(b64Entry, encodedLen)
	base64.StdEncoding.Encode(encoded, encrypted)

	return hexMD5Bytes(md5.Sum(encoded)), nil
}

func recvMsgKeyWithCrypto(packet *frame.RecvPacket, sessionCrypto *SessionCrypto) (string, error) {
	hex, err := recvMsgKeyHexWithCrypto(packet, sessionCrypto)
	if err != nil {
		return "", err
	}
	return string(hex[:]), nil
}

func recvMsgKeyHexWithCrypto(packet *frame.RecvPacket, sessionCrypto *SessionCrypto) ([md5.Size * 2]byte, error) {
	if packet == nil {
		return [md5.Size * 2]byte{}, ErrMsgKeyMismatch
	}
	signCap := len(packet.ClientMsgNo) + len(packet.FromUID) + len(packet.ChannelID) + len(packet.Payload) + 64
	entry, scratch := getMsgKeyScratch(signCap)
	buf := packet.AppendVerityBytes(scratch[:0])
	if entry != nil {
		entry.buf = buf
	}
	keyHex, err := msgKeyHexWithCrypto(buf, sessionCrypto)
	putMsgKeyScratch(entry, len(buf))
	return keyHex, err
}

func encryptCBCBlocks(block cipher.Block, iv [aes.BlockSize]byte, data []byte) {
	previous := iv
	for offset := 0; offset < len(data); offset += aes.BlockSize {
		chunk := data[offset : offset+aes.BlockSize]
		xorBlock(chunk, previous[:])
		block.Encrypt(chunk, chunk)
		copy(previous[:], chunk)
	}
}

func decryptCBCBlocks(block cipher.Block, iv [aes.BlockSize]byte, data []byte) {
	previous := iv
	var ciphertext [aes.BlockSize]byte
	for offset := 0; offset < len(data); offset += aes.BlockSize {
		chunk := data[offset : offset+aes.BlockSize]
		copy(ciphertext[:], chunk)
		block.Decrypt(chunk, chunk)
		xorBlock(chunk, previous[:])
		previous = ciphertext
	}
}

func xorBlock(dst []byte, mask []byte) {
	for i := 0; i < aes.BlockSize; i++ {
		dst[i] ^= mask[i]
	}
}

func pkcs7PaddingSize(payloadLen int, blockSize int) int {
	padding := blockSize - payloadLen%blockSize
	if padding == 0 {
		padding = blockSize
	}
	return padding
}

func pkcs7UnpadView(payload []byte, blockSize int) ([]byte, error) {
	if len(payload) == 0 || len(payload)%blockSize != 0 {
		return nil, ErrMissingSessionKey
	}
	padding := int(payload[len(payload)-1])
	if padding == 0 || padding > blockSize || padding > len(payload) {
		return nil, ErrMissingSessionKey
	}
	for i := len(payload) - padding; i < len(payload); i++ {
		if int(payload[i]) != padding {
			return nil, ErrMissingSessionKey
		}
	}
	return payload[:len(payload)-padding], nil
}

func msgKeyScratchAllocCap(size int) int {
	c := msgKeyScratchMinCap
	for c < size && c < msgKeyScratchMaxRetained {
		c <<= 1
	}
	if c > msgKeyScratchMaxRetained {
		c = msgKeyScratchMaxRetained
	}
	return c
}

func getMsgKeyScratch(size int) (*pooledMsgKeyScratch, []byte) {
	if size > msgKeyScratchMaxRetained {
		return nil, make([]byte, size)
	}
	var entry *pooledMsgKeyScratch
	msgKeyScratchFreelist.mu.Lock()
	if msgKeyScratchFreelist.count > 0 {
		msgKeyScratchFreelist.count--
		entry = msgKeyScratchFreelist.items[msgKeyScratchFreelist.count]
		msgKeyScratchFreelist.items[msgKeyScratchFreelist.count] = nil
	}
	msgKeyScratchFreelist.mu.Unlock()
	if entry == nil {
		entry = msgKeyScratchPool.Get().(*pooledMsgKeyScratch)
	}
	if cap(entry.buf) >= size {
		return entry, entry.buf[:size]
	}
	entry.buf = make([]byte, size, msgKeyScratchAllocCap(size))
	return entry, entry.buf
}

func putMsgKeyScratch(entry *pooledMsgKeyScratch, used int) {
	if entry == nil {
		return
	}
	if cap(entry.buf) == 0 || cap(entry.buf) > msgKeyScratchMaxRetained {
		return
	}
	if used > cap(entry.buf) {
		used = cap(entry.buf)
	}
	if used > 0 {
		clear(entry.buf[:used])
	}
	entry.buf = entry.buf[:0]
	msgKeyScratchFreelist.mu.Lock()
	if msgKeyScratchFreelist.count < msgKeyScratchFreelistSlots {
		msgKeyScratchFreelist.items[msgKeyScratchFreelist.count] = entry
		msgKeyScratchFreelist.count++
		msgKeyScratchFreelist.mu.Unlock()
		return
	}
	msgKeyScratchFreelist.mu.Unlock()
	msgKeyScratchPool.Put(entry)
}

func hexMD5Bytes(sum [md5.Size]byte) [md5.Size * 2]byte {
	const digits = "0123456789abcdef"
	var out [md5.Size * 2]byte
	for i, b := range sum {
		out[i*2] = digits[b>>4]
		out[i*2+1] = digits[b&0x0f]
	}
	return out
}
