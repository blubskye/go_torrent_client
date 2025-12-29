package peer

import (
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"github.com/blubskye/gotorrentclient/pkg/bitfield"
)

var (
	ErrClosed     = errors.New("peer: connection closed")
	ErrChoked     = errors.New("peer: choked by peer")
	ErrNotFound   = errors.New("peer: piece not found")
)

// State tracks the connection state with a peer.
type State struct {
	AmChoking      bool // We are choking the peer
	AmInterested   bool // We are interested in the peer
	PeerChoking    bool // Peer is choking us
	PeerInterested bool // Peer is interested in us
}

// Conn represents a connection to a peer.
type Conn struct {
	conn     net.Conn
	infoHash [20]byte
	peerID   [20]byte
	myPeerID [20]byte

	// Peer's handshake (for extension info)
	handshake *Handshake

	// Connection state
	state State

	// Peer's bitfield
	Bitfield bitfield.Bitfield

	// Statistics
	Downloaded int64
	Uploaded   int64

	// Synchronization
	mu     sync.RWMutex
	closed bool

	// Read/write deadlines
	readTimeout  time.Duration
	writeTimeout time.Duration
}

// Dial connects to a peer and performs the handshake.
func Dial(addr string, infoHash, peerID [20]byte, timeout time.Duration) (*Conn, error) {
	conn, err := net.DialTimeout("tcp", addr, timeout)
	if err != nil {
		return nil, fmt.Errorf("failed to connect: %w", err)
	}

	pc := &Conn{
		conn:         conn,
		infoHash:     infoHash,
		myPeerID:     peerID,
		readTimeout:  30 * time.Second,
		writeTimeout: 30 * time.Second,
		state: State{
			AmChoking:   true,
			PeerChoking: true,
		},
	}

	// Perform handshake
	if err := pc.doHandshake(); err != nil {
		conn.Close()
		return nil, err
	}

	return pc, nil
}

// NewConn wraps an existing connection (for incoming connections).
func NewConn(conn net.Conn, infoHash, peerID [20]byte) *Conn {
	return &Conn{
		conn:         conn,
		infoHash:     infoHash,
		myPeerID:     peerID,
		readTimeout:  30 * time.Second,
		writeTimeout: 30 * time.Second,
		state: State{
			AmChoking:   true,
			PeerChoking: true,
		},
	}
}

// AcceptHandshake receives a handshake from an incoming connection.
func (c *Conn) AcceptHandshake() error {
	// Read peer's handshake
	c.conn.SetReadDeadline(time.Now().Add(c.readTimeout))
	peerHandshake, err := ReadHandshake(c.conn)
	if err != nil {
		return err
	}

	// Verify info hash
	if peerHandshake.InfoHash != c.infoHash {
		return ErrInfoHashMismatch
	}

	c.handshake = peerHandshake
	c.peerID = peerHandshake.PeerID

	// Send our handshake
	ourHandshake := NewHandshake(c.infoHash, c.myPeerID)
	c.conn.SetWriteDeadline(time.Now().Add(c.writeTimeout))
	if _, err := c.conn.Write(ourHandshake.Serialize()); err != nil {
		return fmt.Errorf("failed to send handshake: %w", err)
	}

	return nil
}

func (c *Conn) doHandshake() error {
	// Send our handshake
	ourHandshake := NewHandshake(c.infoHash, c.myPeerID)
	c.conn.SetWriteDeadline(time.Now().Add(c.writeTimeout))
	if _, err := c.conn.Write(ourHandshake.Serialize()); err != nil {
		return fmt.Errorf("failed to send handshake: %w", err)
	}

	// Read peer's handshake
	c.conn.SetReadDeadline(time.Now().Add(c.readTimeout))
	peerHandshake, err := ReadHandshake(c.conn)
	if err != nil {
		return err
	}

	// Verify info hash
	if peerHandshake.InfoHash != c.infoHash {
		return ErrInfoHashMismatch
	}

	c.handshake = peerHandshake
	c.peerID = peerHandshake.PeerID

	return nil
}

// Read reads the next message from the peer.
func (c *Conn) Read() (*Message, error) {
	c.mu.RLock()
	if c.closed {
		c.mu.RUnlock()
		return nil, ErrClosed
	}
	c.mu.RUnlock()

	c.conn.SetReadDeadline(time.Now().Add(c.readTimeout))
	return Read(c.conn)
}

// Send sends a message to the peer.
func (c *Conn) Send(m *Message) error {
	c.mu.RLock()
	if c.closed {
		c.mu.RUnlock()
		return ErrClosed
	}
	c.mu.RUnlock()

	c.conn.SetWriteDeadline(time.Now().Add(c.writeTimeout))
	_, err := c.conn.Write(m.Serialize())
	return err
}

// SendInterested sends an Interested message.
func (c *Conn) SendInterested() error {
	c.mu.Lock()
	c.state.AmInterested = true
	c.mu.Unlock()
	return c.Send(NewInterested())
}

// SendNotInterested sends a NotInterested message.
func (c *Conn) SendNotInterested() error {
	c.mu.Lock()
	c.state.AmInterested = false
	c.mu.Unlock()
	return c.Send(NewNotInterested())
}

// SendChoke sends a Choke message.
func (c *Conn) SendChoke() error {
	c.mu.Lock()
	c.state.AmChoking = true
	c.mu.Unlock()
	return c.Send(NewChoke())
}

// SendUnchoke sends an Unchoke message.
func (c *Conn) SendUnchoke() error {
	c.mu.Lock()
	c.state.AmChoking = false
	c.mu.Unlock()
	return c.Send(NewUnchoke())
}

// SendHave sends a Have message for the given piece.
func (c *Conn) SendHave(index int) error {
	return c.Send(NewHave(index))
}

// SendBitfield sends a Bitfield message.
func (c *Conn) SendBitfield(bf bitfield.Bitfield) error {
	return c.Send(NewBitfield(bf.Bytes()))
}

// SendRequest sends a Request message for a block.
func (c *Conn) SendRequest(index, begin, length int) error {
	return c.Send(NewRequest(index, begin, length))
}

// SendPiece sends a Piece message with block data.
func (c *Conn) SendPiece(index, begin int, block []byte) error {
	c.mu.Lock()
	c.Uploaded += int64(len(block))
	c.mu.Unlock()
	return c.Send(NewPiece(index, begin, block))
}

// SendCancel sends a Cancel message.
func (c *Conn) SendCancel(index, begin, length int) error {
	return c.Send(NewCancel(index, begin, length))
}

// SendKeepAlive sends a keep-alive message.
func (c *Conn) SendKeepAlive() error {
	return c.Send(nil)
}

// HandleMessage processes an incoming message and updates state.
func (c *Conn) HandleMessage(m *Message) error {
	if m == nil {
		// Keep-alive
		return nil
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	switch m.ID {
	case MsgChoke:
		c.state.PeerChoking = true
	case MsgUnchoke:
		c.state.PeerChoking = false
	case MsgInterested:
		c.state.PeerInterested = true
	case MsgNotInterested:
		c.state.PeerInterested = false
	case MsgHave:
		index, err := ParseHave(m)
		if err != nil {
			return err
		}
		if c.Bitfield != nil {
			c.Bitfield.Set(index)
		}
	case MsgBitfield:
		c.Bitfield = bitfield.Bitfield(m.Payload)
	}

	return nil
}

// State returns the current connection state.
func (c *Conn) State() State {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.state
}

// IsChoked returns true if the peer is choking us.
func (c *Conn) IsChoked() bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.state.PeerChoking
}

// HasPiece returns true if the peer has the given piece.
func (c *Conn) HasPiece(index int) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.Bitfield == nil {
		return false
	}
	return c.Bitfield.Has(index)
}

// PeerID returns the peer's ID.
func (c *Conn) PeerID() [20]byte {
	return c.peerID
}

// RemoteAddr returns the peer's address.
func (c *Conn) RemoteAddr() net.Addr {
	return c.conn.RemoteAddr()
}

// Close closes the connection.
func (c *Conn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return nil
	}
	c.closed = true
	return c.conn.Close()
}

// SetReadTimeout sets the read timeout for the connection.
func (c *Conn) SetReadTimeout(d time.Duration) {
	c.readTimeout = d
}

// SetWriteTimeout sets the write timeout for the connection.
func (c *Conn) SetWriteTimeout(d time.Duration) {
	c.writeTimeout = d
}

// Stats returns download/upload statistics.
func (c *Conn) Stats() (downloaded, uploaded int64) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Downloaded, c.Uploaded
}

// AddDownloaded adds to the download counter.
func (c *Conn) AddDownloaded(n int64) {
	c.mu.Lock()
	c.Downloaded += n
	c.mu.Unlock()
}
