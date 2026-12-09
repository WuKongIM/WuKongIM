package codec

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"math"
)

type EncodeOptions struct {
	Cap int
}

func NewEncodeOptions() *EncodeOptions {
	return &EncodeOptions{
		Cap: 100,
	}
}

type EncodeOption func(*EncodeOptions)

func EcodeWithCap(cap int) EncodeOption {
	return func(o *EncodeOptions) {
		o.Cap = cap
	}
}

type Writer interface {
	io.Writer
	io.ByteWriter
	io.WriterTo
	Bytes() []byte
	Len() int
}

type stringWriter interface {
	WriteString(string) (int, error)
}

// Encoder encodes WKProto primitives directly into a []byte buffer or an
// optional Writer without escaping the Encoder itself on slice/bytes.Buffer paths.
type Encoder struct {
	w   Writer
	bb  *bytes.Buffer
	buf []byte
}

// NewEncoder creates an Encoder backed by an owned byte slice.
func NewEncoder() *Encoder {
	return &Encoder{
		buf: []byte{},
	}
}

// NewEncoderBuffer creates an Encoder that writes into w.
func NewEncoderBuffer(w Writer) *Encoder {
	e := &Encoder{w: w}
	if bb, ok := w.(*bytes.Buffer); ok {
		e.bb = bb
	}
	return e
}

// Bytes returns the encoded bytes.
func (e *Encoder) Bytes() []byte {
	if e.w != nil {
		return e.w.Bytes()
	}
	return e.buf
}

// Len returns the number of encoded bytes.
func (e *Encoder) Len() int {
	if e.w != nil {
		return e.w.Len()
	}
	return len(e.buf)
}

// WriteByte writes a single byte.
func (e *Encoder) WriteByte(b byte) error {
	if e.w == nil {
		e.buf = append(e.buf, b)
		return nil
	}
	if e.bb != nil {
		return e.bb.WriteByte(b)
	}
	return e.w.WriteByte(b)
}

// WriteInt writes the low byte of i.
func (e *Encoder) WriteInt(i int) error {
	return e.WriteByte(byte(i))
}

// WriteUint8 writes an unsigned 8-bit integer.
func (e *Encoder) WriteUint8(i uint8) {
	_ = e.WriteByte(i)
}

// WriteInt16 writes a big-endian 16-bit integer.
func (e *Encoder) WriteInt16(i int) {
	if e.w == nil {
		e.buf = binary.BigEndian.AppendUint16(e.buf, uint16(i))
		return
	}
	if e.bb != nil {
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(i))
		_, _ = e.bb.Write(b[:])
		return
	}
	var b [2]byte
	binary.BigEndian.PutUint16(b[:], uint16(i))
	_, _ = e.w.Write(b[:])
}

// WriteUint16 writes a big-endian unsigned 16-bit integer.
func (e *Encoder) WriteUint16(i uint16) {
	e.WriteInt16(int(i))
}

// WriteInt32 writes a big-endian 32-bit signed integer.
func (e *Encoder) WriteInt32(i int32) {
	e.WriteUint32(uint32(i))
}

// WriteInt64 writes a big-endian 64-bit signed integer.
func (e *Encoder) WriteInt64(i int64) {
	e.WriteUint64(uint64(i))
}

// WriteUint64 writes a big-endian 64-bit unsigned integer.
func (e *Encoder) WriteUint64(i uint64) {
	if e.w == nil {
		e.buf = binary.BigEndian.AppendUint64(e.buf, i)
		return
	}
	if e.bb != nil {
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], i)
		_, _ = e.bb.Write(b[:])
		return
	}
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], i)
	_, _ = e.w.Write(b[:])
}

// WriteUint32 writes a big-endian 32-bit unsigned integer.
func (e *Encoder) WriteUint32(i uint32) {
	if e.w == nil {
		e.buf = binary.BigEndian.AppendUint32(e.buf, i)
		return
	}
	if e.bb != nil {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], i)
		_, _ = e.bb.Write(b[:])
		return
	}
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], i)
	_, _ = e.w.Write(b[:])
}

// WriteString writes a 16-bit length-prefixed string.
func (e *Encoder) WriteString(str string) {
	if len(str) == 0 {
		e.WriteInt16(0)
		return
	}
	bl := len(str)
	if bl > math.MaxInt16 {
		panic(fmt.Errorf("WriteString: len(str) > math.MaxInt16, len(str) = %d", bl))
	}
	e.WriteInt16(bl)
	if e.w == nil {
		e.buf = append(e.buf, str...)
		return
	}
	if e.bb != nil {
		_, _ = e.bb.WriteString(str)
		return
	}
	if writer, ok := e.w.(stringWriter); ok {
		_, _ = writer.WriteString(str)
		return
	}
	_, _ = e.w.Write([]byte(str))
}

// WriteStringAll writes raw string bytes without a length prefix.
func (e *Encoder) WriteStringAll(str string) {
	if e.w == nil {
		e.buf = append(e.buf, str...)
		return
	}
	if e.bb != nil {
		_, _ = e.bb.WriteString(str)
		return
	}
	if writer, ok := e.w.(stringWriter); ok {
		_, _ = writer.WriteString(str)
		return
	}
	_, _ = e.w.Write([]byte(str))
}

// WriteBinary writes a 16-bit length-prefixed byte slice.
func (e *Encoder) WriteBinary(b []byte) {
	if len(b) == 0 {
		e.WriteInt16(0)
		return
	}
	bl := len(b)
	if bl > math.MaxInt16 {
		panic(fmt.Errorf("WriteBinary: len(b) > math.MaxInt16, len(b) = %d", bl))
	}
	e.WriteInt16(bl)
	e.WriteBytes(b)
}

// WriteBytes writes raw bytes without a length prefix.
func (e *Encoder) WriteBytes(b []byte) {
	if e.w == nil {
		e.buf = append(e.buf, b...)
		return
	}
	if e.bb != nil {
		_, _ = e.bb.Write(b)
		return
	}
	_, _ = e.w.Write(b)
}

// WriteVariable writes a variable-length integer.
func (e *Encoder) WriteVariable(v int) {
	if e.w == nil {
		for v > 0 {
			digit := byte(v % 0x80)
			v /= 0x80
			if v > 0 {
				digit |= 0x80
			}
			e.buf = append(e.buf, digit)
		}
		return
	}
	if e.bb != nil {
		var b [10]byte
		n := 0
		for v > 0 {
			digit := byte(v % 0x80)
			v /= 0x80
			if v > 0 {
				digit |= 0x80
			}
			b[n] = digit
			n++
		}
		if n > 0 {
			_, _ = e.bb.Write(b[:n])
		}
		return
	}
	var b [10]byte
	n := 0
	for v > 0 {
		digit := byte(v % 0x80)
		v /= 0x80
		if v > 0 {
			digit |= 0x80
		}
		b[n] = digit
		n++
	}
	if n > 0 {
		_, _ = e.w.Write(b[:n])
	}
}

func (e *Encoder) End() {
	// bytebufferpool.Put(e.w)
}

// WriteUint32 writes a big-endian uint32 to w.
func WriteUint32(v uint32, w io.Writer) error {
	var buf [4]byte
	binary.BigEndian.PutUint32(buf[:], v)
	_, err := w.Write(buf[:])
	return err
}

// WriteBinary writes a 16-bit length-prefixed byte slice to w.
func WriteBinary(b []byte, w io.Writer) error {
	if len(b) == 0 {
		return WriteInt16(0, w)
	}
	if err := WriteInt16(len(b), w); err != nil {
		return err
	}
	_, err := w.Write(b)
	return err
}

// WriteInt16 writes a big-endian 16-bit integer to w.
func WriteInt16(i int, w io.Writer) error {
	var buf [2]byte
	binary.BigEndian.PutUint16(buf[:], uint16(i))
	_, err := w.Write(buf[:])
	return err
}
