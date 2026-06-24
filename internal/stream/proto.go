// Package stream carries rendered ASCII frames between a capturing host and one
// or more terminal viewers over plain TCP, using only the standard library.
//
// Protocol: on connect the viewer sends a fixed Handshake (magic, version, and
// its terminal size). The host then streams length-prefixed frame payloads —
// each payload is a ready-to-print ASCII frame (ANSI color included).
package stream

import (
	"encoding/binary"
	"fmt"
	"io"
)

const (
	magic      = "GV01"
	version    = 1
	maxPayload = 16 << 20 // 16 MiB sanity cap on a single frame
)

// Handshake is sent by the viewer immediately after connecting so the host can
// render frames sized to that viewer's terminal.
type Handshake struct {
	Cols uint16
	Rows uint16
}

// WriteHandshake sends h: magic[4] version[1] cols[2] rows[2].
func WriteHandshake(w io.Writer, h Handshake) error {
	var b [9]byte
	copy(b[0:4], magic)
	b[4] = version
	binary.BigEndian.PutUint16(b[5:7], h.Cols)
	binary.BigEndian.PutUint16(b[7:9], h.Rows)
	_, err := w.Write(b[:])
	return err
}

// ReadHandshake reads and validates a Handshake.
func ReadHandshake(r io.Reader) (Handshake, error) {
	var b [9]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return Handshake{}, err
	}
	if string(b[0:4]) != magic {
		return Handshake{}, fmt.Errorf("bad magic %q", b[0:4])
	}
	if b[4] != version {
		return Handshake{}, fmt.Errorf("unsupported protocol version %d", b[4])
	}
	return Handshake{
		Cols: binary.BigEndian.Uint16(b[5:7]),
		Rows: binary.BigEndian.Uint16(b[7:9]),
	}, nil
}

// WriteFrame writes a length-prefixed payload.
func WriteFrame(w io.Writer, payload []byte) error {
	var hdr [4]byte
	binary.BigEndian.PutUint32(hdr[:], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

// ReadFrame reads one length-prefixed payload, reusing buf when it is large
// enough and returning the slice that holds the data.
func ReadFrame(r io.Reader, buf []byte) ([]byte, error) {
	var hdr [4]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	n := int(binary.BigEndian.Uint32(hdr[:]))
	if n > maxPayload {
		return nil, fmt.Errorf("frame too large: %d bytes", n)
	}
	if cap(buf) < n {
		buf = make([]byte, n)
	} else {
		buf = buf[:n]
	}
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, err
	}
	return buf, nil
}
