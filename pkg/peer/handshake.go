package peer

import (
	"errors"
	"fmt"
	"io"
)

const (
	// ProtocolString is the BitTorrent protocol identifier.
	ProtocolString = "BitTorrent protocol"

	// HandshakeLength is the total length of a handshake message.
	// 1 (pstrlen) + 19 (pstr) + 8 (reserved) + 20 (info_hash) + 20 (peer_id) = 68
	HandshakeLength = 68
)

// Reserved byte flags
const (
	// ExtensionBitDHT indicates support for DHT (BEP-5)
	ExtensionBitDHT = 0x01

	// ExtensionBitExtended indicates support for extension protocol (BEP-10)
	ExtensionBitExtended = 0x10

	// ExtensionBitFast indicates support for Fast Extension (BEP-6)
	ExtensionBitFast = 0x04
)

var (
	ErrInvalidHandshake = errors.New("peer: invalid handshake")
	ErrInfoHashMismatch = errors.New("peer: info hash mismatch")
)

// Handshake represents a BitTorrent handshake message.
type Handshake struct {
	Pstr     string   // Protocol identifier (usually "BitTorrent protocol")
	Reserved [8]byte  // Reserved bytes for extensions
	InfoHash [20]byte // SHA1 hash of the info dictionary
	PeerID   [20]byte // Peer's unique identifier
}

// NewHandshake creates a new handshake with the given info hash and peer ID.
func NewHandshake(infoHash, peerID [20]byte) *Handshake {
	h := &Handshake{
		Pstr:     ProtocolString,
		InfoHash: infoHash,
		PeerID:   peerID,
	}

	// Enable extensions by default
	h.Reserved[5] |= ExtensionBitExtended // BEP-10 Extension Protocol
	h.Reserved[7] |= ExtensionBitDHT      // BEP-5 DHT

	return h
}

// Serialize encodes the handshake for transmission.
func (h *Handshake) Serialize() []byte {
	buf := make([]byte, HandshakeLength)

	// Protocol string length
	buf[0] = byte(len(h.Pstr))

	// Protocol string
	copy(buf[1:20], h.Pstr)

	// Reserved bytes
	copy(buf[20:28], h.Reserved[:])

	// Info hash
	copy(buf[28:48], h.InfoHash[:])

	// Peer ID
	copy(buf[48:68], h.PeerID[:])

	return buf
}

// ReadHandshake reads and parses a handshake from a reader.
func ReadHandshake(r io.Reader) (*Handshake, error) {
	buf := make([]byte, HandshakeLength)
	if _, err := io.ReadFull(r, buf); err != nil {
		return nil, fmt.Errorf("failed to read handshake: %w", err)
	}

	return ParseHandshake(buf)
}

// ParseHandshake parses a handshake from raw bytes.
func ParseHandshake(buf []byte) (*Handshake, error) {
	if len(buf) < HandshakeLength {
		return nil, ErrInvalidHandshake
	}

	pstrLen := int(buf[0])
	if pstrLen != len(ProtocolString) {
		return nil, fmt.Errorf("%w: invalid protocol string length %d", ErrInvalidHandshake, pstrLen)
	}

	pstr := string(buf[1 : 1+pstrLen])
	if pstr != ProtocolString {
		return nil, fmt.Errorf("%w: unknown protocol %q", ErrInvalidHandshake, pstr)
	}

	h := &Handshake{
		Pstr: pstr,
	}
	copy(h.Reserved[:], buf[20:28])
	copy(h.InfoHash[:], buf[28:48])
	copy(h.PeerID[:], buf[48:68])

	return h, nil
}

// SupportsDHT returns true if the peer supports DHT (BEP-5).
func (h *Handshake) SupportsDHT() bool {
	return h.Reserved[7]&ExtensionBitDHT != 0
}

// SupportsExtended returns true if the peer supports the extension protocol (BEP-10).
func (h *Handshake) SupportsExtended() bool {
	return h.Reserved[5]&ExtensionBitExtended != 0
}

// SupportsFast returns true if the peer supports Fast Extension (BEP-6).
func (h *Handshake) SupportsFast() bool {
	return h.Reserved[7]&ExtensionBitFast != 0
}

// String returns a human-readable representation of the handshake.
func (h *Handshake) String() string {
	return fmt.Sprintf("Handshake{info_hash=%x, peer_id=%s, dht=%v, ext=%v, fast=%v}",
		h.InfoHash[:8], string(h.PeerID[:8]),
		h.SupportsDHT(), h.SupportsExtended(), h.SupportsFast())
}
