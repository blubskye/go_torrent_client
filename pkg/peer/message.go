// Package peer implements the BitTorrent peer wire protocol (BEP-3).
package peer

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
)

// Message IDs as defined in BEP-3.
const (
	MsgChoke         uint8 = 0
	MsgUnchoke       uint8 = 1
	MsgInterested    uint8 = 2
	MsgNotInterested uint8 = 3
	MsgHave          uint8 = 4
	MsgBitfield      uint8 = 5
	MsgRequest       uint8 = 6
	MsgPiece         uint8 = 7
	MsgCancel        uint8 = 8
	MsgPort          uint8 = 9  // DHT port (BEP-5)

	// Fast Extension (BEP-6)
	MsgSuggest     uint8 = 13
	MsgHaveAll     uint8 = 14
	MsgHaveNone    uint8 = 15
	MsgReject      uint8 = 16
	MsgAllowedFast uint8 = 17

	// Extension Protocol (BEP-10)
	MsgExtended uint8 = 20
)

// BlockSize is the typical size of a block request (16 KB).
const BlockSize = 16384

var (
	ErrMessageTooLarge = errors.New("peer: message too large")
	ErrInvalidMessage  = errors.New("peer: invalid message")
)

// Message represents a peer wire protocol message.
type Message struct {
	ID      uint8
	Payload []byte
}

// String returns a human-readable message description.
func (m *Message) String() string {
	if m == nil {
		return "KeepAlive"
	}
	names := map[uint8]string{
		MsgChoke:         "Choke",
		MsgUnchoke:       "Unchoke",
		MsgInterested:    "Interested",
		MsgNotInterested: "NotInterested",
		MsgHave:          "Have",
		MsgBitfield:      "Bitfield",
		MsgRequest:       "Request",
		MsgPiece:         "Piece",
		MsgCancel:        "Cancel",
		MsgPort:          "Port",
		MsgSuggest:       "Suggest",
		MsgHaveAll:       "HaveAll",
		MsgHaveNone:      "HaveNone",
		MsgReject:        "Reject",
		MsgAllowedFast:   "AllowedFast",
		MsgExtended:      "Extended",
	}
	if name, ok := names[m.ID]; ok {
		return fmt.Sprintf("%s[%d bytes]", name, len(m.Payload))
	}
	return fmt.Sprintf("Unknown(%d)[%d bytes]", m.ID, len(m.Payload))
}

// Serialize encodes a message for transmission.
func (m *Message) Serialize() []byte {
	if m == nil {
		// Keep-alive message: just 4 zero bytes (length = 0)
		return make([]byte, 4)
	}

	length := uint32(1 + len(m.Payload))
	buf := make([]byte, 4+length)
	binary.BigEndian.PutUint32(buf[0:4], length)
	buf[4] = m.ID
	copy(buf[5:], m.Payload)
	return buf
}

// Read reads a message from a reader.
func Read(r io.Reader) (*Message, error) {
	// Read message length (4 bytes, big-endian)
	lengthBuf := make([]byte, 4)
	if _, err := io.ReadFull(r, lengthBuf); err != nil {
		return nil, err
	}

	length := binary.BigEndian.Uint32(lengthBuf)

	// Keep-alive message
	if length == 0 {
		return nil, nil
	}

	// Sanity check: max message size is 16KB block + overhead
	if length > BlockSize+100 {
		// For piece messages, allow larger sizes
		if length > 1<<20 { // 1 MB max
			return nil, ErrMessageTooLarge
		}
	}

	// Read message body
	msgBuf := make([]byte, length)
	if _, err := io.ReadFull(r, msgBuf); err != nil {
		return nil, err
	}

	return &Message{
		ID:      msgBuf[0],
		Payload: msgBuf[1:],
	}, nil
}

// NewChoke creates a Choke message.
func NewChoke() *Message {
	return &Message{ID: MsgChoke}
}

// NewUnchoke creates an Unchoke message.
func NewUnchoke() *Message {
	return &Message{ID: MsgUnchoke}
}

// NewInterested creates an Interested message.
func NewInterested() *Message {
	return &Message{ID: MsgInterested}
}

// NewNotInterested creates a NotInterested message.
func NewNotInterested() *Message {
	return &Message{ID: MsgNotInterested}
}

// NewHave creates a Have message for the given piece index.
func NewHave(index int) *Message {
	payload := make([]byte, 4)
	binary.BigEndian.PutUint32(payload, uint32(index))
	return &Message{ID: MsgHave, Payload: payload}
}

// NewBitfield creates a Bitfield message.
func NewBitfield(bitfield []byte) *Message {
	return &Message{ID: MsgBitfield, Payload: bitfield}
}

// NewRequest creates a Request message for a block.
func NewRequest(index, begin, length int) *Message {
	payload := make([]byte, 12)
	binary.BigEndian.PutUint32(payload[0:4], uint32(index))
	binary.BigEndian.PutUint32(payload[4:8], uint32(begin))
	binary.BigEndian.PutUint32(payload[8:12], uint32(length))
	return &Message{ID: MsgRequest, Payload: payload}
}

// NewPiece creates a Piece message with block data.
func NewPiece(index, begin int, block []byte) *Message {
	payload := make([]byte, 8+len(block))
	binary.BigEndian.PutUint32(payload[0:4], uint32(index))
	binary.BigEndian.PutUint32(payload[4:8], uint32(begin))
	copy(payload[8:], block)
	return &Message{ID: MsgPiece, Payload: payload}
}

// NewCancel creates a Cancel message.
func NewCancel(index, begin, length int) *Message {
	payload := make([]byte, 12)
	binary.BigEndian.PutUint32(payload[0:4], uint32(index))
	binary.BigEndian.PutUint32(payload[4:8], uint32(begin))
	binary.BigEndian.PutUint32(payload[8:12], uint32(length))
	return &Message{ID: MsgCancel, Payload: payload}
}

// NewPort creates a Port message for DHT.
func NewPort(port uint16) *Message {
	payload := make([]byte, 2)
	binary.BigEndian.PutUint16(payload, port)
	return &Message{ID: MsgPort, Payload: payload}
}

// ParseHave extracts the piece index from a Have message.
func ParseHave(m *Message) (int, error) {
	if m.ID != MsgHave || len(m.Payload) != 4 {
		return 0, ErrInvalidMessage
	}
	return int(binary.BigEndian.Uint32(m.Payload)), nil
}

// ParseRequest extracts index, begin, length from a Request message.
func ParseRequest(m *Message) (index, begin, length int, err error) {
	if m.ID != MsgRequest || len(m.Payload) != 12 {
		return 0, 0, 0, ErrInvalidMessage
	}
	index = int(binary.BigEndian.Uint32(m.Payload[0:4]))
	begin = int(binary.BigEndian.Uint32(m.Payload[4:8]))
	length = int(binary.BigEndian.Uint32(m.Payload[8:12]))
	return
}

// ParsePiece extracts index, begin, and block data from a Piece message.
func ParsePiece(m *Message) (index, begin int, block []byte, err error) {
	if m.ID != MsgPiece || len(m.Payload) < 8 {
		return 0, 0, nil, ErrInvalidMessage
	}
	index = int(binary.BigEndian.Uint32(m.Payload[0:4]))
	begin = int(binary.BigEndian.Uint32(m.Payload[4:8]))
	block = m.Payload[8:]
	return
}

// ParseCancel extracts index, begin, length from a Cancel message.
func ParseCancel(m *Message) (index, begin, length int, err error) {
	if m.ID != MsgCancel || len(m.Payload) != 12 {
		return 0, 0, 0, ErrInvalidMessage
	}
	index = int(binary.BigEndian.Uint32(m.Payload[0:4]))
	begin = int(binary.BigEndian.Uint32(m.Payload[4:8]))
	length = int(binary.BigEndian.Uint32(m.Payload[8:12]))
	return
}

// ParsePort extracts the DHT port from a Port message.
func ParsePort(m *Message) (uint16, error) {
	if m.ID != MsgPort || len(m.Payload) != 2 {
		return 0, ErrInvalidMessage
	}
	return binary.BigEndian.Uint16(m.Payload), nil
}
